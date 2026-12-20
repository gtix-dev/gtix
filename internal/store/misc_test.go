package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

// The one-line sync summary names what was resolved and renamed only when there was any.
func TestSyncResultString(t *testing.T) {
	cases := map[string]SyncResult{
		"pulled 0, pushed 0 commit(s)":                                    {},
		"pulled 2, pushed 1 commit(s); auto-resolved rp-1.md, rp-1.jsonl": {Pulled: 2, Pushed: 1, Resolved: []string{"rp-1.md", "rp-1.jsonl"}},
		"pulled 1, pushed 3 commit(s); auto-resolved rp-1.md; renamed gt-a → gt-b (the id was taken upstream)": {
			Pulled: 1, Pushed: 3, Resolved: []string{"rp-1.md"}, Renamed: []string{"gt-a → gt-b"}},
		"pulled 0, pushed 1 commit(s); renamed gt-a → gt-b, gt-c → gt-d (the id was taken upstream)": {
			Pushed: 1, Renamed: []string{"gt-a → gt-b", "gt-c → gt-d"}},
	}
	for want, r := range cases {
		if got := r.String(); got != want {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
}

// writeNew replaces a symbolic link at the path instead of writing through it, replaces a
// regular file, and fails rather than clobber what it cannot remove.
func TestWriteNew(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	os.WriteFile(victim, []byte("keep\n"), 0o644)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	if err := writeNew(link, []byte("new\n")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(victim); string(data) != "keep\n" {
		t.Fatalf("written through the link: %q", data)
	}
	if info, err := os.Lstat(link); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("the link must be replaced by a file: %v %v", info, err)
	}

	plain := filepath.Join(dir, "plain")
	os.WriteFile(plain, []byte("old and longer\n"), 0o600)
	if err := writeNew(plain, []byte("new\n")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(plain); string(data) != "new\n" {
		t.Fatalf("not replaced: %q", data)
	}

	full := filepath.Join(dir, "full")
	os.MkdirAll(filepath.Join(full, "child"), 0o755)
	if err := writeNew(full, []byte("x")); err == nil {
		t.Fatal("a non-empty directory at the path must be an error")
	}
	if err := writeNew(filepath.Join(dir, "missing", "f"), []byte("x")); err == nil {
		t.Fatal("a missing directory must be an error")
	}
}

// Both store errors unwrap: an id collision is ErrIDCollision, an uncommitted change keeps
// git's error.
func TestStoreErrorsUnwrap(t *testing.T) {
	var err error = &IDCollision{ID: "gt-1", Upstream: "up", Local: "local"}
	if !errors.Is(err, ErrIDCollision) || !strings.Contains(err.Error(), `gt-1 was created independently in two clones ("up" and "local")`) {
		t.Fatalf("collision: %v", err)
	}
	gitErr := errors.New("git commit: exit status 1")
	err = &UncommittedError{Err: gitErr, Hint: "load the key"}
	if !errors.Is(err, gitErr) || !strings.HasPrefix(err.Error(), Saved) || !strings.HasSuffix(err.Error(), "\nload the key") {
		t.Fatalf("uncommitted: %v", err)
	}
}

// Actor is $GTIX_ACTOR, else git's user.name, else $USER, else "unknown".
func TestActor(t *testing.T) {
	isolateGit(t) // user.name = tester
	t.Chdir(t.TempDir())
	t.Setenv("USER", "login")
	t.Setenv("GTIX_ACTOR", "agent-7")
	if got := Actor(); got != "agent-7" {
		t.Fatalf("GTIX_ACTOR: %q", got)
	}
	t.Setenv("GTIX_ACTOR", "")
	if got := Actor(); got != "tester" {
		t.Fatalf("git user.name: %q", got)
	}
	empty := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(empty, nil, 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	if got := Actor(); got != "login" {
		t.Fatalf("USER: %q", got)
	}
	t.Setenv("USER", "")
	if got := Actor(); got != "unknown" {
		t.Fatalf("fallback: %q", got)
	}
}

// When the new id for a colliding local ticket cannot be used (here a GTIX_PREFIX that makes
// no valid id), the sync fails without losing the local ticket, and the next sync with a
// usable prefix settles the collision.
func TestIDCollisionWhoseRenameFailsLosesNothing(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	now := time.Now().UTC().Truncate(time.Second)
	mk := func(title string, at time.Time) (*ticket.Ticket, ticket.Entry) {
		return &ticket.Ticket{ID: "rp-2", Title: title, Status: ticket.Open, Type: "task", Created: at, Updated: at},
			ticket.Entry{TS: at, Ticket: "rp-2", Actor: title, Kind: ticket.KindCreate}
	}
	t.Chdir(dirA)
	tk, e := mk("from a", now)
	put(t, a, tk, e)
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	tk, e = mk("from b", now.Add(time.Minute))
	put(t, b, tk, e)
	t.Setenv("GTIX_PREFIX", "-bad")
	if _, err := b.Sync(); err == nil || !errors.Is(err, ErrIDCollision) || !strings.Contains(err.Error(), "settling it failed") {
		t.Fatalf("want the collision and the failed settling, got %v", err)
	}
	if got, err := b.Get("rp-2"); err != nil || got.Title != "from b" {
		t.Fatalf("the local ticket must survive the failed rename: %+v %v", got, err)
	}
	if b.rebasing() {
		t.Fatal("a rebase was left stopped")
	}
	t.Setenv("GTIX_PREFIX", "")
	res, err := b.Sync()
	if err != nil || len(res.Renamed) != 1 {
		t.Fatalf("the next sync must settle it: %v %+v", err, res)
	}
	newID := strings.TrimPrefix(res.Renamed[0], "rp-2 → ")
	if got, _ := b.Get(newID); got == nil || got.Title != "from b" {
		t.Fatalf("the local ticket must be %s now: %+v", newID, got)
	}
	if got, _ := b.Get("rp-2"); got == nil || got.Title != "from a" {
		t.Fatalf("rp-2 must be upstream's: %+v", got)
	}
	inStep(t, b, remoteOf(dirA))
}
