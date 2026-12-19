package store

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func freshStore(t *testing.T) (*Store, string) {
	t.Helper()
	isolateGit(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	run(t, filepath.Dir(remote), "git", "init", "-q", "--bare", remote)
	s := clone(t, remote, "a")
	return s, filepath.Join(filepath.Dir(remote), "a")
}

func newTicket(id, title string) (*ticket.Ticket, ticket.Entry) {
	now := time.Now().UTC().Truncate(time.Second)
	return &ticket.Ticket{ID: id, Title: title, Status: ticket.Open, Type: "task", Created: now, Updated: now},
		ticket.Entry{TS: now, Ticket: id, Actor: "a", Kind: ticket.KindCreate}
}

// A git hook or alias exports GIT_DIR and GIT_INDEX_FILE of the code repository; gtix run
// from it must still write to the store only.
func TestGitHookEnvironmentDoesNotLeakIntoTheStore(t *testing.T) {
	s, dir := freshStore(t)
	run(t, dir, "git", "worktree", "add", "-q", "-b", "feat", filepath.Join(dir, "..", "wt"))
	wt := filepath.Join(dir, "..", "wt")
	codeHead := gitOut(t, wt, "rev-parse", "HEAD")
	codeTree := gitOut(t, wt, "ls-tree", "-r", "--name-only", "HEAD")
	t.Chdir(wt)
	t.Setenv("GIT_DIR", filepath.Join(dir, ".git", "worktrees", "wt"))
	t.Setenv("GIT_INDEX_FILE", filepath.Join(dir, ".git", "worktrees", "wt", "index"))
	t.Setenv("GIT_WORK_TREE", wt)
	t.Setenv("GIT_PREFIX", "")
	opened, err := Open()
	if err != nil || opened.Root != s.Root {
		t.Fatalf("open from a hook: %v %+v", err, opened)
	}
	tk, e := newTicket("gt-hook", "from a hook")
	put(t, opened, tk, e)
	for _, k := range []string{"GIT_DIR", "GIT_INDEX_FILE", "GIT_WORK_TREE", "GIT_PREFIX"} {
		os.Unsetenv(k)
	}
	if h := gitOut(t, wt, "rev-parse", "HEAD"); h != codeHead {
		t.Fatalf("the code branch got a commit: %s", gitOut(t, wt, "log", "--oneline", "-3"))
	}
	if tree := gitOut(t, wt, "ls-tree", "-r", "--name-only", "HEAD"); tree != codeTree {
		t.Fatalf("the code tree changed: %s", tree)
	}
	if st := gitOut(t, wt, "status", "--porcelain"); st != "" {
		t.Fatalf("the code index or work tree changed: %s", st)
	}
	if !strings.Contains(gitOut(t, s.Root, "log", "--oneline", "-1"), "gt-hook") {
		t.Fatal("the ticket was not committed to the store")
	}
}

// A commit that fails during a sync's rebase (a signer that is not there) must abort the
// rebase and keep the local commit, not skip it as if it had become empty.
func TestSyncKeepsALocalCommitWhenARebaseCommitFails(t *testing.T) {
	a, b, dirA, dirB, tk := twoClones(t)
	t.Chdir(dirA)
	edit(t, a, tk, func(x *ticket.Ticket) { x.Title = "A title" })
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	edit(t, b, tk, func(x *ticket.Ticket) {
		x.Title, x.Description, x.Updated = "B title", "B's description", x.Updated.Add(time.Hour)
	})
	calls := filepath.Join(t.TempDir(), "calls")
	signer := filepath.Join(t.TempDir(), "signer")
	if err := os.WriteFile(signer, []byte("#!/bin/sh\necho x >> "+calls+"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, dirB, "git", "config", "commit.gpgsign", "true")
	run(t, dirB, "git", "config", "gpg.program", signer)
	if _, err := b.Sync(); err == nil {
		t.Fatal("a sync whose commits cannot be signed must fail")
	}
	if got, _ := b.Get(tk.ID); got.Title != "B title" || got.Description != "B's description" {
		t.Fatalf("the local edit was dropped: %+v", got)
	}
	if b.rebasing() {
		t.Fatal("the rebase was left behind")
	}
	if data, _ := os.ReadFile(calls); strings.Count(string(data), "x") > 3 {
		t.Fatalf("the signer was called %d times", strings.Count(string(data), "x"))
	}
	run(t, dirB, "git", "config", "commit.gpgsign", "false")
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.Get(tk.ID); got.Title != "B title" {
		t.Fatalf("the newer local edit must win once signing works: %+v", got)
	}
}

// A ticket file whose id is not its file name would make work on one ticket write another.
func TestATicketFileWithAnotherIDIsRefused(t *testing.T) {
	s, _ := freshStore(t)
	tk, e := newTicket("gt-victim", "victim")
	put(t, s, tk, e)
	data, _ := os.ReadFile(s.path("gt-victim", ".md"))
	if err := os.WriteFile(s.path("gt-copy", ".md"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("gt-copy"); err == nil || !strings.Contains(err.Error(), "not the file name") {
		t.Fatalf("want a refusal, got %v", err)
	}
	sn, err := (&Loader{S: s}).Load()
	if err != nil || len(sn.Tickets) != 1 || len(sn.Errors) != 1 {
		t.Fatalf("listing shows the copy as a problem, not as a second victim: %d tickets %v %v", len(sn.Tickets), sn.Errors, err)
	}
}

// Symbolic links on the ticket branch come from other clones: never follow them.
func TestSymlinksOnTheTicketBranchAreNotFollowed(t *testing.T) {
	s, _ := freshStore(t)
	tk, e := newTicket("gt-a", "a")
	put(t, s, tk, e)
	victim := filepath.Join(t.TempDir(), "victim.txt")
	if err := os.WriteFile(victim, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Remove(s.path("gt-a", ".jsonl"))
	if err := os.Symlink(victim, s.path("gt-a", ".jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(ticket.Entry{TS: time.Now(), Ticket: "gt-a", Actor: "a", Kind: "progress", Msg: "x"}); err == nil {
		t.Fatal("append wrote through a symbolic link")
	}
	if data, _ := os.ReadFile(victim); string(data) != "keep\n" {
		t.Fatalf("victim changed: %q", data)
	}
	if err := os.Symlink("/dev/zero", s.path("gt-zero", ".md")); err != nil {
		t.Fatal(err)
	}
	done := make(chan *Snapshot)
	go func() { sn, _ := (&Loader{S: s}).Load(); done <- sn }()
	select {
	case sn := <-done:
		if len(sn.Tickets) != 1 || len(sn.Errors) < 2 {
			t.Fatalf("links must be reported, not read: %d tickets, %v", len(sn.Tickets), sn.Errors)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("reading a link to /dev/zero hangs")
	}
}

// GTIX_DIR pointing at a code repository is a plain store: no commits on the code branch.
func TestGtixDirOnACodeRepositoryDoesNotCommit(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	run(t, dir, "git", "init", "-q")
	run(t, dir, "sh", "-c", "echo code > code.txt && git add code.txt && git commit -qm code && echo wip >> code.txt && mkdir tickets")
	t.Setenv("GTIX_DIR", dir)
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if s.Git {
		t.Fatal("a code repository must not be a git-mode store")
	}
	tk, e := newTicket("gt-a", "a")
	put(t, s, tk, e)
	if n := gitOut(t, dir, "rev-list", "--count", "HEAD"); n != "1" {
		t.Fatalf("the code branch got %s commits", n)
	}
}

// A user's global ignore rule must not keep ticket logs out of the history.
func TestIgnoreRulesDoNotKeepTicketFilesOutOfCommits(t *testing.T) {
	s, _ := freshStore(t)
	ex := filepath.Join(t.TempDir(), "ignore")
	if err := os.WriteFile(ex, []byte("*.jsonl\n*.md\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, s.Root, "git", "config", "--global", "core.excludesFile", ex)
	tk, e := newTicket("gt-a", "a")
	put(t, s, tk, e)
	files := gitOut(t, s.Root, "ls-files", "tickets")
	if !strings.Contains(files, "gt-a.md") || !strings.Contains(files, "gt-a.jsonl") {
		t.Fatalf("committed: %s", files)
	}
}

// Escape sequences in ticket files and logs never reach the terminal.
func TestControlCharactersAreRemovedOnRead(t *testing.T) {
	s, _ := freshStore(t)
	tk, e := newTicket("gt-a", "red \x1b[31mtitle\x1b]0;pwned\x07")
	tk.Description = "line one\nline \x1b[2Jtwo"
	e.Msg = "msg \x1b]52;c;cHduZWQ=\x07 end"
	put(t, s, tk, e)
	got, _ := s.Get("gt-a")
	log, _ := s.Log("gt-a")
	for _, txt := range []string{got.Title, got.Description, log[0].Msg} {
		if strings.ContainsAny(txt, "\x1b\x07") {
			t.Fatalf("control characters survived: %q", txt)
		}
	}
	if !strings.Contains(got.Description, "\n") {
		t.Fatal("descriptions keep their newlines")
	}
}
