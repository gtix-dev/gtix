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

// A link planted as the temp file of a write must not let the write escape the store.
func TestWritesDoNotFollowAPlantedLink(t *testing.T) {
	s, _ := freshStore(t)
	tk, e := newTicket("gt-a", "a")
	put(t, s, tk, e)
	victim := filepath.Join(t.TempDir(), "victim.txt")
	os.WriteFile(victim, []byte("keep\n"), 0o644)
	if err := os.Symlink(victim, s.path("gt-a", ".md.tmp")); err != nil {
		t.Fatal(err)
	}
	tk.Title = "changed"
	put(t, s, tk, ticket.Entry{TS: time.Now(), Ticket: "gt-a", Actor: "a", Kind: "update"})
	if data, _ := os.ReadFile(victim); string(data) != "keep\n" {
		t.Fatalf("victim changed: %q", data)
	}
	if got, _ := s.Get("gt-a"); got.Title != "changed" {
		t.Fatalf("the write did not land: %+v", got)
	}
}

// A symbolic link pushed to the ticket branch is checked out as a plain file.
func TestLinksFromTheBranchAreCheckedOutAsFiles(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	t.Chdir(dirA)
	if err := os.Symlink("/etc/passwd", filepath.Join(a.Root, "tickets", "gt-link.jsonl")); err != nil {
		t.Fatal(err)
	}
	run(t, a.Root, "git", "-c", "core.hooksPath=/dev/null", "add", "-A")
	run(t, a.Root, "git", "commit", "-qm", "link")
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(filepath.Join(b.Root, "tickets", "gt-link.jsonl"))
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("checked out as a link: %v %v", info, err)
	}
}

// File names and parse errors from the branch are shown without control characters.
func TestFileNamesAndParseErrorsAreCleaned(t *testing.T) {
	s, _ := freshStore(t)
	os.WriteFile(filepath.Join(s.Root, "tickets", "gt-\x1b[31mx.md"), []byte("---\nid: x\n---\n"), 0o644)
	os.WriteFile(s.path("gt-y", ".md"), []byte("---\nid: gt-y\npriority: \"\x1b]0;pwned\x07\"\n---\n"), 0o644)
	sn, err := (&Loader{S: s}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(sn.Errors) != 2 {
		t.Fatalf("want both reported: %q", sn.Errors)
	}
	for _, e := range sn.Errors {
		if strings.ContainsAny(e, "\x1b\x07") {
			t.Fatalf("control characters in %q", e)
		}
	}
	if _, err := s.Get("gt-y"); err == nil || strings.ContainsAny(err.Error(), "\x1b\x07") {
		t.Fatalf("get: %q", err)
	}
}

// GTIX_DIR may name a checkout of the ticket branch, also through a symlinked path.
func TestGtixDirOnATicketBranchCheckoutCommits(t *testing.T) {
	s, _ := freshStore(t)
	link := filepath.Join(t.TempDir(), "via-link")
	if err := os.Symlink(s.Root, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GTIX_DIR", link)
	o, err := Open()
	if err != nil || !o.Git {
		t.Fatalf("a ticket branch checkout must be a git store: %+v %v", o, err)
	}
	tk, e := newTicket("gt-a", "a")
	put(t, o, tk, e)
	if !strings.Contains(gitOut(t, s.Root, "log", "--oneline", "-1"), "gt-a") {
		t.Fatal("not committed")
	}
}

// Both clones ran init before either synced: there is no common history to squash onto.
func TestIDCollisionWithoutCommonHistory(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	run(t, base, "git", "init", "-q", "--bare", remote)
	a := clone(t, remote, "a")
	b := clone(t, remote, "b") // inits its own branch: origin has none yet
	tk, e := newTicket("gt-same", "from a")
	put(t, a, tk, e)
	t.Chdir(filepath.Join(base, "a"))
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	tb, eb := newTicket("gt-same", "from b")
	tb.Created = tb.Created.Add(time.Minute)
	put(t, b, tb, eb)
	t.Chdir(filepath.Join(base, "b"))
	res, err := b.Sync()
	if err != nil || len(res.Renamed) != 1 {
		t.Fatalf("sync: %v %+v", err, res)
	}
	sn, _ := (&Loader{S: b}).Load()
	titles := map[string]bool{}
	for _, x := range sn.Tickets {
		titles[x.Title] = true
	}
	if !titles["from a"] || !titles["from b"] || len(sn.Errors) > 0 {
		t.Fatalf("both tickets must survive: %v %v", titles, sn.Errors)
	}
}

// The commit that settles a collision fails (no signer): nothing is lost, and the next sync
// finishes the job.
func TestIDCollisionWhoseSettlingCommitFails(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	t.Chdir(dirA)
	tk, e := newTicket("gt-same", "from a")
	put(t, a, tk, e)
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	tb, eb := newTicket("gt-same", "from b")
	tb.Created = tb.Created.Add(time.Minute)
	put(t, b, tb, eb)
	signer := filepath.Join(t.TempDir(), "signer")
	os.WriteFile(signer, []byte("#!/bin/sh\nexit 1\n"), 0o755)
	run(t, dirB, "git", "config", "commit.gpgsign", "true")
	run(t, dirB, "git", "config", "gpg.program", signer)
	if _, err := b.Sync(); err == nil {
		t.Fatal("want an error while commits cannot be signed")
	}
	run(t, dirB, "git", "config", "commit.gpgsign", "false")
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	sn, _ := (&Loader{S: b}).Load()
	titles := map[string]bool{}
	for _, x := range sn.Tickets {
		titles[x.Title] = true
	}
	if !titles["from a"] || !titles["from b"] {
		t.Fatalf("both tickets must survive: %v %v", titles, sn.Errors)
	}
	if st := b.Status(); st.Dirty || st.Ahead != 0 {
		t.Fatalf("clean and pushed: %+v", st)
	}
}

func TestOversizedTicketsAndOrphanLogs(t *testing.T) {
	s, _ := freshStore(t)
	tk, _ := newTicket("gt-big", "big")
	tk.Description = strings.Repeat("x", maxTicketSize)
	if err := s.Mutate("big", func() error { return s.Put(tk) }); err == nil {
		t.Fatal("a ticket the readers refuse was written")
	}
	tk, e := newTicket("gt-a", "a")
	put(t, s, tk, e)
	os.Remove(s.path("gt-a", ".md"))
	if err := s.Mutate("log", func() error { return s.Append(e) }); err == nil {
		t.Fatal("a log entry was written for a missing ticket")
	}
	sn, _ := (&Loader{S: s}).Load()
	if len(sn.Errors) != 1 || !strings.Contains(sn.Errors[0], "without its ticket") {
		t.Fatalf("the orphan log is not reported: %q", sn.Errors)
	}
}

// Work in progress is as fresh as its assignee's last entry: others re-parenting or labelling
// it do not make a dead claim look alive.
func TestLastActivityIsTheAssignees(t *testing.T) {
	day := func(n int) time.Time { return time.Date(2026, 12, n, 0, 0, 0, 0, time.UTC) }
	tk := &ticket.Ticket{ID: "gt-1", Status: ticket.InProgress, Assignee: "agent-1", Updated: day(17)}
	sn := &Snapshot{Tickets: []*ticket.Ticket{tk}, Logs: map[string][]ticket.Entry{"gt-1": {
		{TS: day(1), Actor: "agent-1", Kind: ticket.KindStatus, To: ticket.InProgress},
		{TS: day(2), Actor: "agent-1", Kind: "progress"},
		{TS: day(17), Actor: "cleanup-agent", Kind: ticket.KindUpdate},
	}}}
	if got := sn.LastActivity()["gt-1"]; !got.Equal(day(2)) {
		t.Fatalf("last activity %v, want the assignee's on the 2nd", got)
	}
	tk.Status = ticket.Open
	if got := sn.LastActivity()["gt-1"]; !got.Equal(day(17)) {
		t.Fatalf("open tickets: any activity counts, got %v", got)
	}
}

// Renaming tickets, all of them with short ids, does not make finished or stalled work look
// fresh.
func TestARenameIsNoActivity(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	sn := &Snapshot{Tickets: []*ticket.Ticket{
		{ID: "gt-1", Status: ticket.Closed, Updated: day(1)},
		{ID: "gt-2", Status: ticket.InProgress, Assignee: "ann", Updated: day(1)}},
		Logs: map[string][]ticket.Entry{}}
	for _, id := range []string{"gt-1", "gt-2"} {
		sn.Logs[id] = []ticket.Entry{{TS: day(3), Ticket: id, Actor: "ann", Kind: "progress", Msg: "work"},
			{TS: day(9), Ticket: id, Actor: "ann", Kind: ticket.KindUpdate, Msg: "renamed from gt-12345678"}}
		if got := sn.LastActivity()[id]; !got.Equal(day(3)) {
			t.Errorf("%s: %v", id, got)
		}
	}
}
