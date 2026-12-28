package store

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

// git killed in a rebase may leave one that `git rebase --abort` refuses (files written but not
// in its index yet, a state directory with nothing in it), or files the abort leaves: none of
// them gets into the store.
func TestRebaseGitWasKilledInIsUndone(t *testing.T) {
	for _, state := range []string{"files in the way", "empty state", "files left"} {
		t.Run(state, func(t *testing.T) {
			s, tk, _ := one(t)
			other := *tk
			other.ID = "rp-2"
			put(t, s, &other, ticket.Entry{TS: time.Now().UTC(), Ticket: "rp-2", Actor: "a", Kind: "create"})
			switch state {
			case "empty state":
				if err := os.Mkdir(filepath.Join(s.adminDir(), "rebase-merge"), 0o755); err != nil {
					t.Fatal(err)
				}
			case "files in the way":
				conflictingRebase(t, s)
				out(t, s.Root, "reset", "-q", "--hard")
				out(t, s.Root, "rm", "-q", "--cached", "--ignore-unmatch", "tickets/rp-2.md")
				os.WriteFile(s.path("rp-2", ".md"), []byte("half written"), 0o644)
			case "files left": // killed while it checked out upstream: HEAD has not moved yet
				conflictingRebase(t, s)
				out(t, s.Root, "reset", "-q", "--hard", DefaultBranch)
				out(t, s.Root, "symbolic-ref", "HEAD", "refs/heads/"+DefaultBranch)
			}
			os.WriteFile(s.path("rp-3", ".md"), nil, 0o644)
			head := out(t, s.Root, "rev-parse", DefaultBranch)
			crashed(t, s)
			if err := s.Mutate("next", func() error {
				return s.Append(ticket.Entry{TS: time.Now().UTC(), Ticket: "rp-2", Actor: "a", Kind: "progress", Msg: "after"})
			}); err != nil {
				t.Fatal(err)
			}
			if s.rebasing() || out(t, s.Root, "symbolic-ref", "--short", "HEAD") != DefaultBranch || out(t, s.Root, "rev-parse", "HEAD^") != head {
				t.Fatal("not back on the branch as it was")
			}
			if got, err := s.Get("rp-2"); err != nil || got.Title != tk.Title || s.Exists("rp-3") || out(t, s.Root, "status", "--porcelain") != "" {
				t.Fatalf("rp-2 %v %v, rp-3 there %v, status %q", got, err, s.Exists("rp-3"), out(t, s.Root, "status", "--porcelain"))
			}
		})
	}
}

// Files of a fast-forward gtix died in are not taken for changes made here.
func TestFastForwardGtixDiedInIsUndone(t *testing.T) {
	a, b, inA, inB := three(t)
	inA()
	note(t, a, "rp-1", "from a")
	mustSync(t, a)
	inB()
	head := revParse(b.Root, "rev-parse", "HEAD")
	beforeFastForward = func() {
		os.WriteFile(b.path("rp-7", ".md"), nil, 0o644) // half checked out
		os.WriteFile(b.path("rp-2", ".md"), nil, 0o644)
		panic("killed")
	}
	func() {
		defer func() { beforeFastForward = func() {}; _ = recover() }()
		_, _ = b.Sync()
	}()
	crashed(t, b)
	mustSync(t, b)
	sameTree(t, a, b)
	if b.Exists("rp-7") || born(t, b, "rp-2").Title == "" || revParse(b.Root, "rev-parse", "HEAD") == head {
		t.Fatal("the half checked out files stayed, or nothing was pulled")
	}
}

// The store says which branch it is of also while a rebase is stopped in it: recovery puts that
// one back, whatever its name.
func TestInterruptedRebaseOfAnotherBranchNameIsUndone(t *testing.T) {
	s, tk, _ := one(t)
	conflictingRebase(t, s)
	name := filepath.Join(s.adminDir(), "rebase-merge", "head-name")
	if err := os.WriteFile(name, []byte("refs/heads/tickets\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out(t, s.Root, "branch", "-m", DefaultBranch, "tickets")
	crashed(t, s)
	opened := openAt(s.Root, s.Repo)
	if opened.Branch != "tickets" {
		t.Fatalf("opened as %q", opened.Branch)
	}
	tk.Title = "after"
	put(t, opened, tk, ticket.Entry{TS: time.Now().UTC(), Ticket: "rp-1", Actor: "a", Kind: "progress"})
	if s.rebasing() || out(t, s.Root, "symbolic-ref", "--short", "HEAD") != "tickets" || out(t, s.Root, "status", "--porcelain") != "" {
		t.Fatal("not back on its branch")
	}
}

// A ticket branch named as the directory in it is pushed like any other.
func TestSyncOfABranchNamedTickets(t *testing.T) {
	s, _, _ := one(t)
	out(t, s.Root, "branch", "-m", DefaultBranch, "tickets")
	s = openAt(s.Root, s.Repo)
	mustSync(t, s)
	if x := out(t, s.Root, "ls-remote", "origin", "refs/heads/tickets"); !strings.HasPrefix(x, out(t, s.Root, "rev-parse", "HEAD")) {
		t.Fatalf("on origin: %q", x)
	}
}

// A change that fails and cannot be put back either is put back by the next one, not committed.
func TestWhatCouldNotBePutBackIsPutBackLater(t *testing.T) {
	lock := func(s *Store) string { return filepath.Join(s.adminDir(), "index.lock") }
	after := func(t *testing.T, s *Store, head string) {
		t.Helper()
		if err := s.Mutate("too early", func() error { return nil }); err == nil {
			t.Fatal("changed while git may still run")
		}
		old := time.Now().Add(-2 * time.Minute)
		os.Chtimes(lock(s), old, old)
		if err := s.Mutate("next", func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		if now := revParse(s.Root, "rev-parse", "HEAD"); now != head || out(t, s.Root, "status", "--porcelain") != "" {
			t.Fatalf("HEAD %s, was %s; status %q", now, head, out(t, s.Root, "status", "--porcelain"))
		}
	}
	t.Run("ids short", func(t *testing.T) {
		s, _, _ := one(t)
		addTicket(t, s, "gt-aaaa111111", "a")
		head := revParse(s.Root, "rev-parse", "HEAD")
		prev := beforeShortCommit
		t.Cleanup(func() { beforeShortCommit = prev })
		beforeShortCommit = func() error { return errors.Join(errors.New("boom"), os.WriteFile(lock(s), nil, 0o644)) }
		if _, err := s.ShortenIDs("x", func(o, n string) ticket.Entry {
			return ticket.Entry{Ticket: n, Kind: ticket.KindUpdate, Msg: "renamed from " + o}
		}); err == nil {
			t.Fatal("no error")
		}
		beforeShortCommit = prev
		after(t, s, head)
	})
	t.Run("fast-forward", func(t *testing.T) {
		a, b, inA, inB := three(t)
		inA()
		note(t, a, "rp-1", "from a")
		mustSync(t, a)
		inB()
		head := revParse(b.Root, "rev-parse", "HEAD")
		beforeFastForward = func() { // fails with files half checked out
			os.WriteFile(b.path("rp-7", ".md"), nil, 0o644)
			os.WriteFile(lock(b), nil, 0o644)
		}
		_, err := b.Sync()
		beforeFastForward = func() {}
		if err == nil {
			t.Fatal("no error")
		}
		after(t, b, head)
		mustSync(t, b)
		sameTree(t, a, b)
	})
	t.Run("merge of renames", func(t *testing.T) {
		a, b, inA, inB := three(t)
		inA()
		renameIn(t, a, "rp-1", "q")
		mustSync(t, a)
		inB()
		note(t, b, "rp-1", "mine")
		head := revParse(b.Root, "rev-parse", "HEAD")
		beforeMergeCommit = func() error { return errors.Join(errors.New("boom"), os.WriteFile(lock(b), nil, 0o644)) }
		_, err := b.Sync()
		beforeMergeCommit = func() error { return nil }
		if err == nil {
			t.Fatal("no error")
		}
		after(t, b, head)
	})
}

// gtix dying while it gives a local ticket a new id leaves the store as it was.
func TestCollisionGtixDiedInIsUndone(t *testing.T) {
	a, b, inA, inB := three(t)
	now := time.Now().UTC().Truncate(time.Second)
	add := func(s *Store, title string, at time.Time) {
		put(t, s, &ticket.Ticket{ID: "rp-9", Title: title, Status: ticket.Open, Type: "task", Created: at, Updated: at}, ticket.Entry{TS: at, Ticket: "rp-9", Actor: "x", Kind: ticket.KindCreate, Msg: title})
	}
	inA()
	add(a, "of a", now)
	mustSync(t, a)
	inB()
	add(b, "of b", now.Add(time.Second))
	var marker []byte
	beforeSettleCommit = func() { marker, _ = os.ReadFile(b.foldPath()); panic("killed") }
	func() {
		defer func() { beforeSettleCommit = func() {}; _ = recover() }()
		_, _ = b.Sync()
	}()
	if len(marker) == 0 {
		t.Fatal("no marker")
	}
	os.WriteFile(b.foldPath(), marker, 0o644) // the panic took it away; a kill does not
	crashed(t, b)
	if err := b.Mutate("next", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if ids, _ := b.IDs(); !slices.Equal(ids, []string{"rp-1", "rp-2", "rp-3", "rp-9"}) {
		t.Fatalf("tickets %v", ids)
	}
	mustSync(t, b)
	if ids, _ := b.IDs(); len(ids) != 5 {
		t.Fatalf("tickets %v", ids)
	}
}
