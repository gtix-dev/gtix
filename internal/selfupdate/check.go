package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Interval is how often the proxy is asked at most.
const Interval = 24 * time.Hour

// Checker asks the Go module proxy for the latest gtix release and keeps the answer in a
// small cache file, so commands only read it and the asking happens at most once a day, in
// the background (gtix runs itself for it: see internal/cli).
type Checker struct {
	Proxy     string // the module proxy, https://proxy.golang.org
	Module    string // gtix.dev
	CacheFile string // ~/.cache/gtix/update.json
	Client    *http.Client
	Now       func() time.Time
}

// NewChecker is the Checker gtix uses: the public proxy, the user's cache directory (none
// known: no cache, so no check).
func NewChecker() *Checker {
	c := &Checker{Proxy: "https://proxy.golang.org", Module: "gtix.dev", Client: &http.Client{Timeout: 10 * time.Second}, Now: time.Now}
	if dir, err := os.UserCacheDir(); err == nil {
		c.CacheFile = filepath.Join(dir, "gtix", "update.json")
	}
	return c
}

// State is the cache: when the proxy was last asked (or about to be), the latest release it
// named ("" for none yet), and whether the check was switched off then (git config, read once
// a day so that commands need not).
type State struct {
	Checked time.Time `json:"checked"`
	Latest  string    `json:"latest,omitempty"`
	Off     bool      `json:"off,omitempty"`
	Taken   time.Time `json:"taken,omitzero"` // when the background check took the day's claim
}

// Load reads the cache; a missing or unreadable one is an empty State, and a latest that is
// not a release version is dropped.
func (c *Checker) Load() State {
	var s State
	if c.CacheFile == "" {
		return s
	}
	if b, err := os.ReadFile(c.CacheFile); err == nil && json.Unmarshal(b, &s) == nil {
		if !Valid(s.Latest) {
			s.Latest = ""
		}
		return s
	}
	return State{}
}

// Due says the proxy should be asked: never yet, a day ago or longer, or more than a day in
// the future (a clock that was set back; a smaller difference, as between machines sharing a
// cache, waits for the day to pass).
func (c *Checker) Due(s State) bool {
	now := c.Now()
	return s.Checked.IsZero() || now.Sub(s.Checked) >= Interval || s.Checked.After(now.Add(Interval))
}

// Claim takes today's check when it is due: under a lock, so that of the commands running at
// the same time only one does, it stamps the cache with the time before anything is asked (a
// network that does not answer does not start another check today) and with off(), which
// says whether the check is switched off. It returns the cache as it is now and whether this
// call claimed the check; without a cache it claims nothing.
func (c *Checker) Claim(off func() bool) (State, bool) {
	unlock, ok := c.lock()
	if !ok { // another command is at it, or no cache: what is there
		return c.Load(), false
	}
	defer unlock()
	s := c.Load()
	if !c.Due(s) {
		return s, false
	}
	s.Checked, s.Taken = c.Now().UTC(), time.Time{} // a new claim, for the background check to take
	if c.save(s) != nil {                           // not stamped (an unwritable cache): nothing more, not even git config
		return c.Load(), false
	}
	if s.Off = off(); c.save(s) != nil {
		return c.Load(), true
	}
	return s, true
}

// Take is the background check taking the claim a command just made: true once per claim,
// within a few minutes of it, so that running the check again (by hand, from a script) asks
// the proxy no more than once a day.
func (c *Checker) Take(ctx context.Context) bool {
	unlock, ok := c.lockWait(ctx)
	if !ok {
		return false
	}
	defer unlock()
	s, now := c.Load(), c.Now().UTC()
	if s.Off || s.Checked.IsZero() || !s.Taken.IsZero() || now.Sub(s.Checked) > 5*time.Minute {
		return false
	}
	s.Taken = now
	return c.save(s) == nil
}

// lockWait takes the cache's lock, waiting for it until ctx is done.
func (c *Checker) lockWait(ctx context.Context) (func(), bool) {
	for {
		if c.CacheFile == "" {
			return nil, false
		}
		if unlock, ok := c.lock(); ok {
			return unlock, true
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// lock takes the cache's lock without waiting.
func (c *Checker) lock() (func(), bool) {
	if c.CacheFile == "" || os.MkdirAll(filepath.Dir(c.CacheFile), 0o700) != nil {
		return nil, false
	}
	f, err := os.OpenFile(c.CacheFile+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, false
	}
	return func() { f.Close() }, true // closing releases the lock
}

// Latest asks the proxy for the latest release of the module.
func (c *Checker) Latest(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Proxy+"/"+c.Module+"/@latest", nil)
	if err != nil {
		return "", err
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("module proxy: %s", resp.Status)
	}
	var info struct{ Version string }
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&info); err != nil {
		return "", fmt.Errorf("module proxy: %w", err)
	}
	if !Valid(info.Version) {
		return "", errors.New("module proxy: no release version")
	}
	return info.Version, nil
}

// Refresh asks the proxy and caches its answer, keeping the time and switch the claim
// stamped; on failure the cache keeps what it had. The lock is taken only to write, not while
// the proxy is asked.
func (c *Checker) Refresh(ctx context.Context) error {
	if c.CacheFile == "" {
		return errors.New("no cache directory")
	}
	v, err := c.Latest(ctx)
	if err != nil {
		return err
	}
	unlock, ok := c.lockWait(ctx) // a command claiming at this moment holds it briefly
	if !ok {
		return errors.New("update cache: locked")
	}
	defer unlock()
	s := c.Load()
	if s.Checked.IsZero() {
		s.Checked = c.Now().UTC()
	}
	s.Latest = v
	return c.save(s)
}

// Remember caches latest, asked for outside the daily check, when the cache can take it now;
// the daily check's state (when it ran, whether it is switched off) is left as it is.
func (c *Checker) Remember(latest string) {
	if !Valid(latest) {
		return
	}
	if unlock, ok := c.lock(); ok {
		defer unlock()
		s := c.Load()
		s.Latest = latest
		_ = c.save(s)
	}
}

// SetOff records in the cache that the check is switched off (or on) now, as the next day's
// claim would: the notice follows at once.
func (c *Checker) SetOff(off bool) {
	if unlock, ok := c.lock(); ok {
		defer unlock()
		s := c.Load()
		s.Off = off
		_ = c.save(s)
	}
}

// Available is the cached latest release when it is newer than current and the check is not
// switched off, else "".
func (c *Checker) Available(current string) string {
	if s := c.Load(); !s.Off && Newer(s.Latest, current) {
		return s.Latest
	}
	return ""
}

func (c *Checker) save(s State) error {
	if c.CacheFile == "" {
		return errors.New("no cache directory")
	}
	if err := os.MkdirAll(filepath.Dir(c.CacheFile), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.CacheFile), ".update-*.json")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), c.CacheFile); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}
