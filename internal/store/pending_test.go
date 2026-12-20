package store

import (
	"strconv"
	"strings"
	"testing"
)

func commitCount(t *testing.T, s *Store) int {
	t.Helper()
	n, err := strconv.Atoi(out(t, s.Root, "rev-list", "--count", s.Branch))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// With DeferEnv the changes are written at once and listed as pending; the next commit takes
// them all up in one commit that names each, and the list is cleared.
func TestDeferredChangesCommitInOneBatch(t *testing.T) {
	s, tk, _ := one(t)
	before := commitCount(t, s)
	t.Setenv(DeferEnv, "1")
	for _, title := range []string{"first", "second"} {
		tk.Title = title
		if err := s.Mutate("gtix: rename to "+title, func() error { return s.Put(tk) }); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Pending(); len(got) != 2 || got[0] != "gtix: rename to first" {
		t.Fatalf("pending %q", got)
	}
	if st := s.Status(); !st.Dirty || st.Pending != 2 {
		t.Fatalf("status %+v", st)
	}
	if got, _ := s.Get(tk.ID); got.Title != "second" {
		t.Fatalf("the change is not written: %q", got.Title)
	}
	if n := commitCount(t, s); n != before {
		t.Fatalf("deferred changes made %d commits", n-before)
	}
	n, err := s.Commit()
	if err != nil || n != 2 {
		t.Fatalf("Commit: %d %v", n, err)
	}
	if c := commitCount(t, s); c != before+1 {
		t.Fatalf("%d commits, want 1", c-before)
	}
	msg := out(t, s.Root, "log", "-1", "--format=%B")
	if !strings.HasPrefix(msg, "gtix: 2 changes\n\ngtix: rename to first\ngtix: rename to second") {
		t.Fatalf("message:\n%s", msg)
	}
	if st := s.Status(); st.Dirty || st.Pending != 0 || len(s.Pending()) != 0 {
		t.Fatalf("after the commit: %+v %q", st, s.Pending())
	}
}

// One pending change commits under its own message; a change made without DeferEnv takes
// the pending ones up with it; a sync commits them before it pushes.
func TestPendingChangesJoinTheNextCommit(t *testing.T) {
	s, tk, _ := one(t)
	t.Setenv(DeferEnv, "1")
	tk.Title = "deferred"
	if err := s.Mutate("gtix: deferred", func() error { return s.Put(tk) }); err != nil {
		t.Fatal(err)
	}
	t.Setenv(DeferEnv, "")
	tk.Title = "direct"
	if err := s.Mutate("gtix: direct", func() error { return s.Put(tk) }); err != nil {
		t.Fatal(err)
	}
	if msg := out(t, s.Root, "log", "-1", "--format=%B"); !strings.HasPrefix(msg, "gtix: 2 changes\n\ngtix: deferred\ngtix: direct") {
		t.Fatalf("message:\n%s", msg)
	}

	t.Setenv(DeferEnv, "1")
	tk.Title = "synced"
	if err := s.Mutate("gtix: synced", func() error { return s.Put(tk) }); err != nil {
		t.Fatal(err)
	}
	t.Setenv(DeferEnv, "")
	if _, err := s.Sync(); err != nil {
		t.Fatal(err)
	}
	if msg := out(t, s.Root, "log", "-1", "--format=%s"); msg != "gtix: synced" {
		t.Fatalf("one pending change committed as %q", msg)
	}
	if st := s.Status(); st.Dirty || st.Pending != 0 || st.Ahead != 0 {
		t.Fatalf("after sync: %+v", st)
	}
}

// A pending list whose changes somebody else already committed is cleared, not kept forever.
func TestPendingListClearedWhenNothingIsLeft(t *testing.T) {
	s, _, _ := one(t)
	if err := s.addPending("gtix: already committed"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Commit(); err != nil || n != 1 {
		t.Fatalf("Commit: %d %v", n, err)
	}
	if got := s.Pending(); len(got) != 0 {
		t.Fatalf("pending %q", got)
	}
}
