package selfupdate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVersions(t *testing.T) {
	for v, ok := range map[string]bool{
		"v0.2.0": true, "v1.10.3": true, "v0.0.0": true,
		"0.2.0": false, "v0.2": false, "v0.2.0-rc1": false, "v0.2.1-0.20261222174941-9b63029cc1c8": false,
		"v0.2.0+dirty": false, "dev": false, "": false, "v01.2.3": false, "v1.2.3\n": false, "v1.2.3 ": false,
		"v1234567890.0.0": false, "v0.2.0/../x": false,
	} {
		if Valid(v) != ok {
			t.Errorf("Valid(%q) = %v", v, !ok)
		}
	}
	for _, c := range []struct {
		a, b  string
		newer bool
	}{
		{"v0.3.0", "v0.2.0", true}, {"v0.10.0", "v0.9.9", true}, {"v1.0.0", "v0.99.99", true},
		{"v0.2.0", "v0.2.0", false}, {"v0.2.0", "v0.3.0", false}, {"v0.3.0", "dev", false}, {"x", "v0.1.0", false},
	} {
		if Newer(c.a, c.b) != c.newer {
			t.Errorf("Newer(%s, %s) = %v", c.a, c.b, !c.newer)
		}
	}
}

func TestChecker(t *testing.T) {
	answer, status, asked := `{"Version":"v0.3.0","Time":"2026-12-22T00:00:00Z"}`, http.StatusOK, 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.URL.Path != "/gtix.dev/@latest" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer proxy.Close()
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	c := &Checker{Proxy: proxy.URL, Module: "gtix.dev", CacheFile: filepath.Join(t.TempDir(), "gtix", "update.json"),
		Client: proxy.Client(), Now: func() time.Time { return now }}

	if s := c.Load(); !c.Due(s) || c.Available("v0.2.0") != "" {
		t.Fatalf("no cache yet: due %v, available %q", c.Due(s), c.Available("v0.2.0"))
	}
	offAsked := 0
	off := func() bool { offAsked++; return false }
	if _, claimed := c.Claim(off); !claimed || c.Due(c.Load()) || offAsked != 1 {
		t.Fatalf("claimed %v, due %v, off asked %d", claimed, c.Due(c.Load()), offAsked)
	}
	if _, claimed := c.Claim(off); claimed || offAsked != 1 { // the same day: nothing, nor git config
		t.Fatalf("claimed again the same day (off asked %d)", offAsked)
	}
	if err := c.Refresh(context.Background()); err != nil || c.Available("v0.2.0") != "v0.3.0" || c.Available("v0.3.0") != "" {
		t.Fatalf("refresh: err %v, available %q", err, c.Available("v0.2.0"))
	}
	now = now.Add(Interval - time.Second)
	if c.Due(c.Load()) {
		t.Fatal("due again within a day")
	}
	now = now.Add(time.Second)
	if !c.Due(c.Load()) {
		t.Fatal("not due after a day")
	}
	if !c.Due(State{Checked: now.Add(Interval + time.Hour)}) || c.Due(State{Checked: now.Add(time.Hour)}) {
		t.Fatal("a check more than a day ahead (a clock set back) is not due, or one an hour ahead (another machine's clock) is")
	}

	// answers that are not a release version, or no answer: the cache keeps what it had
	for _, bad := range []struct {
		answer string
		status int
	}{
		{`{"Version":"v0.4.0-rc1"}`, 200}, {`{"Version":"v0.4.0\u001b[31m"}`, 200}, {`not json`, 200}, {`{"Version":"v0.4.0"}`, 500},
	} {
		answer, status = bad.answer, bad.status
		if err := c.Refresh(context.Background()); err == nil {
			t.Errorf("%d %q was taken", bad.status, bad.answer)
		}
		if c.Available("v0.2.0") != "v0.3.0" {
			t.Fatalf("after %q the cache says %q", bad.answer, c.Available("v0.2.0"))
		}
	}

	// a cache someone changed by hand: a latest that is not a release is ignored
	if err := os.WriteFile(c.CacheFile, []byte(`{"checked":"2026-12-22T10:00:00Z","latest":"v9.9.9; rm -rf /"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := c.Load(); s.Latest != "" || c.Available("v0.2.0") != "" {
		t.Fatalf("a bad cached version was taken: %+v", s)
	}
	if err := os.WriteFile(c.CacheFile, []byte(`garbage`), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := c.Load(); !s.Checked.IsZero() || !c.Due(s) {
		t.Fatal("an unreadable cache is not an empty one")
	}
	if asked == 0 {
		t.Fatal("the fake proxy was never asked")
	}

	// a claim while another holds the lock gets nothing; the switch read on a claim is kept
	if err := os.Remove(c.CacheFile); err != nil {
		t.Fatal(err)
	}
	unlock, ok := c.lock()
	if !ok {
		t.Fatal("no lock")
	}
	if _, claimed := c.Claim(off); claimed {
		t.Fatal("claimed while another command holds the lock")
	}
	unlock()
	if s, claimed := c.Claim(func() bool { return true }); !claimed || !s.Off || !c.Load().Off {
		t.Fatalf("switched off: claimed %v, state %+v", claimed, s)
	}
	answer, status = `{"Version":"v0.3.0"}`, 200
	if err := c.Refresh(context.Background()); err != nil || !c.Load().Off || c.Available("v0.2.0") != "" {
		t.Fatalf("refresh dropped the switch, or a switched-off check offers %q", c.Available("v0.2.0"))
	}

	// the background check takes a claim once, right after it, and not when switched off
	ctx := context.Background()
	now = now.Add(Interval)
	if c.Take(ctx) {
		t.Fatal("taken while switched off")
	}
	if s, claimed := c.Claim(off); !claimed || s.Off {
		t.Fatal("no claim when switched on again")
	}
	if !c.Take(ctx) {
		t.Fatal("a fresh claim was not taken")
	}
	// a claim taken with a clock far ahead, then corrected: the next day's claim is taken all the same
	s := c.Load()
	s.Taken = now.Add(100 * Interval)
	if err := c.save(s); err != nil {
		t.Fatal(err)
	}
	now = now.Add(Interval)
	if _, claimed := c.Claim(off); !claimed || !c.Take(ctx) {
		t.Fatal("a Taken in the future blocks the next claim's check")
	}
	now = now.Add(Interval)
	if _, claimed := c.Claim(off); !claimed || !c.Take(ctx) || c.Take(ctx) {
		t.Fatal("a claim is not taken exactly once")
	}
	now = now.Add(Interval)
	if _, claimed := c.Claim(off); !claimed {
		t.Fatal("no claim a day later")
	}
	now = now.Add(6 * time.Minute)
	if c.Take(ctx) {
		t.Fatal("a claim taken long after it was made")
	}

	// a cache that cannot be written: no claim, and git config is not read for it
	if os.Getuid() != 0 { // root writes anyway
		now = now.Add(Interval)
		dir := filepath.Dir(c.CacheFile)
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		before := offAsked
		if _, claimed := c.Claim(off); claimed || offAsked != before {
			t.Errorf("unwritable cache: claimed %v, git config read %d times", claimed, offAsked-before)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// no cache directory: no claim, no check
	none := &Checker{Proxy: proxy.URL, Module: "gtix.dev", Client: proxy.Client(), Now: c.Now}
	if _, claimed := none.Claim(off); claimed || none.Refresh(context.Background()) == nil {
		t.Fatal("a checker without a cache claimed or cached")
	}
}

// Switched off or on from the monitor's Settings: the cache says so at once, keeping the rest.
func TestSetOff(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	c := &Checker{CacheFile: filepath.Join(t.TempDir(), "update.json"), Now: func() time.Time { return now }}
	c.Remember("v0.9.0")
	c.SetOff(true)
	if s := c.Load(); !s.Off || s.Latest != "v0.9.0" || c.Available("v0.1.0") != "" {
		t.Fatalf("off: %+v", s)
	}
	c.SetOff(false)
	if c.Available("v0.1.0") != "v0.9.0" {
		t.Fatal("on again: nothing available")
	}
}
