package store

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

// one makes a git store with one ticket and a remote, and collects what it repairs.
func one(t *testing.T) (*Store, *ticket.Ticket, *[]string) {
	t.Helper()
	isolateGit(t)
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	run(t, base, "git", "init", "-q", "--bare", remote)
	s := clone(t, remote, "a")
	now := time.Now().UTC().Truncate(time.Second)
	tk := &ticket.Ticket{ID: "rp-1", Title: "one", Status: ticket.Open, Type: "task", Created: now, Updated: now}
	put(t, s, tk, ticket.Entry{TS: now, Ticket: "rp-1", Actor: "a", Kind: ticket.KindCreate})
	var notes []string
	prev := SetNotify(func(m string) { notes = append(notes, m) })
	t.Cleanup(func() { SetNotify(prev) })
	return s, tk, &notes
}

func out(t *testing.T, dir string, args ...string) string {
	t.Helper()
	b, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

// crashed leaves the marker of an gtix that died while changing git state.
func crashed(t *testing.T, s *Store) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.adminDir(), busyFile), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// conflictingRebase leaves a rebase stopped on a conflict in the store worktree.
func conflictingRebase(t *testing.T, s *Store) {
	t.Helper()
	run(t, s.Root, "git", "switch", "-q", "-c", "side")
	run(t, s.Root, "sh", "-c", "echo side >> tickets/rp-1.md && git commit -qam side")
	run(t, s.Root, "git", "switch", "-q", DefaultBranch)
	run(t, s.Root, "sh", "-c", "echo main >> tickets/rp-1.md && git commit -qam main")
	exec.Command("git", "-C", s.Root, "rebase", "-q", "side").Run()
	if !s.rebasing() {
		t.Fatal("setup: no rebase in progress")
	}
}

func TestInterruptedRebaseIsAbortedBeforeTheNextChange(t *testing.T) {
	s, tk, notes := one(t)
	conflictingRebase(t, s) // a sync killed in the middle of a conflicting rebase
	crashed(t, s)
	tk.Title = "after the crash"
	put(t, s, tk, ticket.Entry{TS: time.Now().UTC(), Ticket: "rp-1", Actor: "a", Kind: "progress", Msg: "x"})
	if s.rebasing() || out(t, s.Root, "symbolic-ref", "--short", "HEAD") != DefaultBranch {
		t.Fatal("the change was made inside the interrupted rebase")
	}
	if got, err := s.Get("rp-1"); err != nil || got.Title != "after the crash" || out(t, s.Root, "status", "--porcelain") != "" {
		t.Fatalf("change not committed on %s: %v %v", DefaultBranch, got, err)
	}
	if len(*notes) == 0 || !strings.Contains((*notes)[0], "interrupted") {
		t.Errorf("recovery not reported: %v", *notes)
	}
}

func TestStaleGitLockIsRemovedButALiveOneIsNot(t *testing.T) {
	s, tk, notes := one(t)
	lock := out(t, s.Root, "rev-parse", "--path-format=absolute", "--git-path", "index.lock")
	os.WriteFile(lock, nil, 0o644)
	crashed(t, s)
	// a fresh lock may belong to a running git: leave it, the change fails
	if err := s.Mutate("fresh lock", func() error { return s.Put(tk) }); err == nil {
		t.Fatal("a fresh index.lock must not be removed")
	}
	old := time.Now().Add(-2 * time.Minute)
	os.Chtimes(lock, old, old)
	tk.Title = "despite the lock"
	put(t, s, tk, ticket.Entry{TS: time.Now().UTC(), Ticket: "rp-1", Actor: "a", Kind: "progress"})
	if _, err := os.Stat(lock); err == nil || out(t, s.Root, "status", "--porcelain") != "" {
		t.Fatal("stale lock not removed or change not committed")
	}
	if len(*notes) != 1 || !strings.Contains((*notes)[0], "stale git lock") {
		t.Errorf("notes %v", *notes)
	}
}

func TestCutOffLogLineIsReportedAndDoesNotSwallowTheNextEntry(t *testing.T) {
	s, _, _ := one(t)
	f, _ := os.OpenFile(s.path("rp-1", ".jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"ts":"2026-01-01T00:00:00Z","ticket":"rp-1","ki`) // a write cut short
	f.Close()
	if err := s.Mutate("log", func() error {
		return s.Append(ticket.Entry{TS: time.Now().UTC(), Ticket: "rp-1", Actor: "a", Kind: "progress", Msg: "after"})
	}); err != nil {
		t.Fatal(err)
	}
	log, _ := s.Log("rp-1")
	if len(log) != 2 || log[1].Msg != "after" {
		t.Fatalf("the entry after a cut-off line must survive: %+v", log)
	}
	sn, err := (&Loader{S: s}).Load()
	if err != nil || len(sn.Errors) != 1 || !strings.Contains(sn.Errors[0], "rp-1.jsonl: 1 unreadable log line(s) skipped") {
		t.Fatalf("errors %v %v", sn.Errors, err)
	}
}

func TestGarbageTicketIsReportedNotFatal(t *testing.T) {
	s, _, _ := one(t)
	os.WriteFile(s.path("rp-bad", ".md"), []byte("<<<<<<< HEAD\nnot a ticket\n"), 0o644)
	sn, err := (&Loader{S: s}).Load()
	if err != nil || len(sn.Tickets) != 1 || len(sn.Errors) != 1 || !strings.HasPrefix(sn.Errors[0], "rp-bad.md:") {
		t.Fatalf("tickets %d errors %v err %v", len(sn.Tickets), sn.Errors, err)
	}
}

func TestLeftoverChangesAreCommittedByTheNextChange(t *testing.T) {
	s, tk, _ := one(t)
	// a crash between writing the file and committing it
	tk.Title = "written, never committed"
	if err := s.Put(tk); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	put(t, s, &ticket.Ticket{ID: "rp-2", Title: "next", Status: ticket.Open, Type: "task", Created: now, Updated: now},
		ticket.Entry{TS: now, Ticket: "rp-2", Actor: "a", Kind: ticket.KindCreate})
	if st := out(t, s.Root, "status", "--porcelain"); st != "" || !strings.Contains(out(t, s.Root, "show", "HEAD:tickets/rp-1.md"), "never committed") {
		t.Fatalf("leftover not committed: %q", st)
	}
}

func TestDeletedStoreWorktreeIsCheckedOutAgain(t *testing.T) {
	s, _, notes := one(t)
	if err := os.RemoveAll(s.Root); err != nil {
		t.Fatal(err)
	}
	s2, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s2.Get("rp-1"); err != nil || got.Title != "one" {
		t.Fatalf("tickets not restored: %v %v", got, err)
	}
	if len(*notes) != 1 || !strings.Contains((*notes)[0], "missing") {
		t.Errorf("notes %v", *notes)
	}
}

func TestRebaseAndStaleLockTogetherLoseNothing(t *testing.T) {
	s, tk, _ := one(t)
	conflictingRebase(t, s)
	crashed(t, s)
	lock := out(t, s.Root, "rev-parse", "--path-format=absolute", "--git-path", "index.lock")
	os.WriteFile(lock, nil, 0o644)
	old := time.Now().Add(-2 * time.Minute)
	os.Chtimes(lock, old, old)
	tk.Title = "first"
	put(t, s, tk, ticket.Entry{TS: time.Now().UTC(), Ticket: "rp-1", Actor: "a", Kind: "progress"})
	tk.Title = "second"
	put(t, s, tk, ticket.Entry{TS: time.Now().UTC(), Ticket: "rp-1", Actor: "a", Kind: "progress"})
	if out(t, s.Root, "symbolic-ref", "--short", "HEAD") != DefaultBranch {
		t.Fatal("not back on the branch")
	}
	log := out(t, s.Root, "log", "-p", "--format=", "-2", "--", "tickets/rp-1.md")
	if !strings.Contains(log, "+title: first") || !strings.Contains(log, "+title: second") {
		t.Fatalf("a change was lost:\n%s", log)
	}
}

func TestSomebodysOwnRebaseAndLockAreLeftAlone(t *testing.T) {
	s, tk, notes := one(t)
	conflictingRebase(t, s) // no marker: a person is rebasing by hand
	tk.Title = "while a person rebases"
	err := s.Mutate("x", func() error { return s.Put(tk) })
	if err == nil || !strings.Contains(err.Error(), "rebase is in progress") || !s.rebasing() {
		t.Fatalf("must refuse and keep the rebase: %v", err)
	}
	run(t, s.Root, "git", "rebase", "--abort")
	lock := out(t, s.Root, "rev-parse", "--path-format=absolute", "--git-path", "index.lock")
	os.WriteFile(lock, nil, 0o644) // "git commit" with its editor open for long
	old := time.Now().Add(-10 * time.Minute)
	os.Chtimes(lock, old, old)
	if err := s.Mutate("x", func() error { return s.Put(tk) }); err == nil {
		t.Fatal("must fail on the lock")
	}
	if _, err := os.Stat(lock); err != nil || len(*notes) != 0 {
		t.Fatalf("a lock gtix did not leave was removed: %v %v", err, *notes)
	}
}

func TestCopiedRepositoryGetsItsOwnStore(t *testing.T) {
	s, tk, _ := one(t)
	orig := filepath.Dir(filepath.Dir(s.Root)) // the clone around the store (.git/gtix)
	cp := orig + "-copy"
	run(t, filepath.Dir(orig), "cp", "-a", orig, cp)
	t.Chdir(cp)
	c, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	tk.Title = "in the copy"
	put(t, c, tk, ticket.Entry{TS: time.Now().UTC(), Ticket: "rp-1", Actor: "a", Kind: "progress"})
	if got := out(t, orig, "show", DefaultBranch+":tickets/rp-1.md"); strings.Contains(got, "in the copy") {
		t.Fatal("the copy wrote into the original's branch")
	}
	if !strings.Contains(out(t, cp, "show", DefaultBranch+":tickets/rp-1.md"), "in the copy") {
		t.Fatal("the copy's branch did not get the change")
	}
	t.Chdir(orig)
	o, err := Open()
	if err != nil || out(t, o.Root, "status", "--porcelain") != "" {
		t.Fatalf("the original's store is disturbed: %v", err)
	}
	if strings.Contains(out(t, orig, "show", DefaultBranch+":tickets/rp-1.md"), "in the copy") {
		t.Fatal("original changed")
	}
}

func TestRestoringTheStoreKeepsOtherMissingWorktrees(t *testing.T) {
	s, _, _ := one(t)
	repo := filepath.Dir(filepath.Dir(s.Root))
	away := filepath.Join(t.TempDir(), "wt")
	run(t, repo, "git", "worktree", "add", "-q", "-b", "work", away)
	os.Rename(away, away+".unmounted") // e.g. on a drive that is not mounted now
	os.RemoveAll(s.Root)
	if _, err := Open(); err != nil {
		t.Fatal(err)
	}
	os.Rename(away+".unmounted", away)
	if b := out(t, away, "branch", "--show-current"); b != "work" {
		t.Fatalf("the other worktree was pruned: %q", b)
	}
}

func TestLockOfAGitThatDiedUnderARunningGtixIsCleanedUpLater(t *testing.T) {
	s, tk, _ := one(t)
	lock := out(t, s.Root, "rev-parse", "--path-format=absolute", "--git-path", "index.lock")
	tk.Title = "kept"
	err := s.Mutate("x", func() error {
		if err := s.Put(tk); err != nil {
			return err
		}
		return os.WriteFile(lock, nil, 0o644) // git died during this change, gtix did not
	})
	if err == nil {
		t.Fatal("the commit must fail on the lock")
	}
	old := time.Now().Add(-2 * time.Minute)
	os.Chtimes(lock, old, old)
	put(t, s, tk, ticket.Entry{TS: time.Now().UTC(), Ticket: "rp-1", Actor: "a", Kind: "progress"})
	if !strings.Contains(out(t, s.Root, "show", "HEAD:tickets/rp-1.md"), "title: kept") {
		t.Fatal("the change was not committed after the lock was cleaned up")
	}
}

func TestGtixDirStoreIsNotChangedDuringARebase(t *testing.T) {
	s, tk, _ := one(t)
	conflictingRebase(t, s)
	crashed(t, s)
	d := &Store{Root: s.Root, Git: true} // the same worktree opened as GTIX_DIR
	if err := d.Mutate("x", func() error { return d.Put(tk) }); err == nil || !d.rebasing() {
		t.Fatalf("must refuse and leave the rebase alone: %v", err)
	}
}

// A commit that cannot be signed leaves the change saved but uncommitted: the error says so
// and how to unlock the key, the tickets show the change, and the next change commits it.
func TestUnsignedCommitIsSavedAndCommittedLater(t *testing.T) {
	s, tk, _ := one(t)
	run(t, s.Root, "git", "config", "commit.gpgsign", "true")
	run(t, s.Root, "git", "config", "gpg.format", "ssh")
	run(t, s.Root, "git", "config", "user.signingkey", "/nonexistent/key.pub")
	tk.Title = "renamed"
	err := s.Mutate("test rename", func() error { return s.Put(tk) })
	var unc *UncommittedError
	if !errors.As(err, &unc) || !strings.HasPrefix(err.Error(), Saved) || !strings.Contains(err.Error(), "ssh-add /nonexistent/key") {
		t.Fatalf("want an UncommittedError with the ssh-add hint, got %v", err)
	}
	if got, err := s.Get(tk.ID); err != nil || got.Title != "renamed" {
		t.Fatalf("the change is not saved: %v %v", got, err)
	}
	run(t, s.Root, "git", "config", "commit.gpgsign", "false")
	if err := s.Mutate("test next", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if st := out(t, s.Root, "status", "--porcelain"); st != "" {
		t.Fatalf("the saved change was not committed by the next one:\n%s", st)
	}
}
