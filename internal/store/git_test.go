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

// isolateGit points git at a throwaway global config, so the user's signing, hooks and
// identity do not leak into the tests.
func isolateGit(t *testing.T) {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	content := "[user]\n\tname = tester\n\temail = tester@example.invalid\n[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n"
	if err := os.WriteFile(cfg, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GTIX_DIR", "")
}

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
}

// clone makes a working clone of remote with one code commit and an initialized store.
func clone(t *testing.T, remote, name string) *Store {
	t.Helper()
	dir := filepath.Join(filepath.Dir(remote), name)
	run(t, filepath.Dir(remote), "git", "clone", "-q", remote, name)
	if _, err := os.Stat(filepath.Join(dir, "README")); err != nil {
		run(t, dir, "sh", "-c", "echo code > README && git add README && git commit -qm code && git push -q origin HEAD")
	}
	t.Chdir(dir)
	s, _, err := Init("")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func put(t *testing.T, s *Store, tk *ticket.Ticket, e ticket.Entry) {
	t.Helper()
	if err := s.Mutate("test "+tk.ID, func() error {
		if err := s.Put(tk); err != nil {
			return err
		}
		return s.Append(e)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTwoClonesSyncAndResolveConflicts(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	run(t, base, "git", "init", "-q", "--bare", remote)

	a := clone(t, remote, "a")
	now := time.Now().UTC().Truncate(time.Second)
	tk := &ticket.Ticket{ID: "rp-1", Title: "shared", Status: ticket.Open, Type: "task", Priority: 2, Created: now, Updated: now}
	put(t, a, tk, ticket.Entry{TS: now, Ticket: "rp-1", Actor: "a", Kind: ticket.KindCreate})
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}

	b := clone(t, remote, "b") // fetches the existing gtix.dev branch
	if got, err := b.Get("rp-1"); err != nil || got.Title != "shared" {
		t.Fatalf("clone b does not see the ticket: %v %v", got, err)
	}

	// Both clones change the same ticket and append to the same log: a renames it, b (later)
	// starts it. No claim is upstream, so the newer change wins.
	ta := *tk
	ta.Title, ta.Updated = "renamed by a", now.Add(time.Minute)
	put(t, a, &ta, ticket.Entry{TS: now.Add(time.Minute), Ticket: "rp-1", Actor: "a", Kind: "progress", Msg: "from a"})
	tb := *tk
	tb.Status, tb.Assignee, tb.Updated = ticket.InProgress, "b", now.Add(2*time.Minute)
	put(t, b, &tb, ticket.Entry{TS: now.Add(2 * time.Minute), Ticket: "rp-1", Actor: "b", Kind: "progress", Msg: "from b"})

	t.Chdir(filepath.Join(base, "a"))
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(base, "b"))
	res, err := b.Sync()
	if err != nil {
		t.Fatal(err)
	}
	if res.Pulled != 1 || res.Pushed != 1 || len(res.Resolved) != 1 || res.Resolved[0] != "rp-1.md" {
		t.Fatalf("unexpected sync result: %+v", res)
	}
	t.Chdir(filepath.Join(base, "a"))
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}

	for name, s := range map[string]*Store{"a": a, "b": b} {
		got, err := s.Get("rp-1")
		if err != nil || got.Assignee != "b" {
			t.Errorf("%s: newer update must win, got %+v %v", name, got, err)
		}
		log, _ := s.Log("rp-1")
		var msgs []string
		for _, e := range log {
			msgs = append(msgs, e.Msg)
		}
		if strings.Join(msgs, "|") != "|from a|from b" {
			t.Errorf("%s: log must keep both appends in time order, got %q", name, msgs)
		}
	}
}

func TestPlainStoreHasNoGit(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	s, _, err := Init(dir)
	if err != nil || s.Git {
		t.Fatalf("Init plain: %+v %v", s, err)
	}
	t.Setenv("GTIX_DIR", dir)
	if s, err = Open(); err != nil || s.Git {
		t.Fatalf("Open plain: %+v %v", s, err)
	}
	if _, err := s.Sync(); err == nil {
		t.Fatal("sync of a plain store must fail")
	}
	if err := s.Put(&ticket.Ticket{ID: "../escape"}); err == nil {
		t.Fatal("unsafe id accepted")
	}
}

func TestPushedClaimSurvivesALaterConcurrentClaim(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	run(t, base, "git", "init", "-q", "--bare", remote)
	a := clone(t, remote, "a")
	now := time.Now().UTC().Truncate(time.Second)
	tk := &ticket.Ticket{ID: "rp-1", Title: "contested", Status: ticket.Open, Type: "task", Priority: 2, Created: now, Updated: now}
	put(t, a, tk, ticket.Entry{TS: now, Ticket: "rp-1", Actor: "a", Kind: ticket.KindCreate})
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	b := clone(t, remote, "b")

	// a claims first and pushes; b claims later (newer updated) and syncs second. Only the
	// ticket file changes, so b's commit becomes empty once upstream is taken.
	claim := func(s *Store, who string, at time.Time) {
		c := *tk
		c.Status, c.Assignee, c.Updated = ticket.InProgress, who, at
		if err := s.Mutate("claim", func() error { return s.Put(&c) }); err != nil {
			t.Fatal(err)
		}
	}
	claim(a, "a", now.Add(time.Minute))
	t.Chdir(filepath.Join(base, "a"))
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	claim(b, "b", now.Add(2*time.Minute))
	t.Chdir(filepath.Join(base, "b"))
	res, err := b.Sync()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := b.Get("rp-1"); got.Assignee != "a" {
		t.Fatalf("the pushed claim must survive, got assignee %q (%+v)", got.Assignee, res)
	}
	if st := b.Status(); st.Ahead != 0 || st.Behind != 0 || st.Dirty {
		t.Fatalf("b must end clean and in step with origin: %+v", st)
	}
}

// twoClones returns two initialized clones of a fresh remote that share ticket rp-1.
func twoClones(t *testing.T, cloneArgs ...string) (a, b *Store, dirA, dirB string, tk *ticket.Ticket) {
	t.Helper()
	isolateGit(t)
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	run(t, base, "git", "init", "-q", "--bare", remote)
	a = clone(t, remote, "a")
	now := time.Now().UTC().Truncate(time.Second)
	tk = &ticket.Ticket{ID: "rp-1", Title: "shared", Status: ticket.Open, Type: "task", Priority: 2, Created: now, Updated: now}
	put(t, a, tk, ticket.Entry{TS: now, Ticket: "rp-1", Actor: "a", Kind: ticket.KindCreate})
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	dirA, dirB = filepath.Join(base, "a"), filepath.Join(base, "b")
	run(t, base, append(append([]string{"git", "clone", "-q"}, cloneArgs...), "file://"+remote, "b")...)
	t.Chdir(dirB)
	var err error
	if b, _, err = Init(""); err != nil {
		t.Fatal(err)
	}
	return a, b, dirA, dirB, tk
}

func edit(t *testing.T, s *Store, base *ticket.Ticket, fn func(*ticket.Ticket)) {
	t.Helper()
	c := *base
	fn(&c)
	if err := s.Mutate("edit", func() error { return s.Put(&c) }); err != nil {
		t.Fatal(err)
	}
}

func TestSingleBranchCloneSyncs(t *testing.T) {
	a, b, dirA, dirB, tk := twoClones(t, "--single-branch", "--depth", "1")
	t.Chdir(dirA)
	edit(t, a, tk, func(c *ticket.Ticket) { c.Title, c.Updated = "from a", tk.Updated.Add(time.Minute) })
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	if _, err := b.Sync(); err != nil {
		t.Fatalf("sync in a single-branch clone: %v", err)
	}
	if got, _ := b.Get("rp-1"); got.Title != "from a" {
		t.Fatalf("single-branch clone did not pull: %q", got.Title)
	}
}

func TestLocalStopIsNotUndoneByUpstreamClaimRule(t *testing.T) {
	a, b, dirA, dirB, tk := twoClones(t)
	claimed := *tk
	claimed.Status, claimed.Assignee, claimed.Updated = ticket.InProgress, "a", tk.Updated.Add(time.Minute)
	t.Chdir(dirA)
	edit(t, a, &claimed, func(*ticket.Ticket) {})
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	// b relabels the claimed ticket and pushes; a, not yet synced, stops it later.
	edit(t, b, &claimed, func(c *ticket.Ticket) { c.Labels, c.Updated = []string{"x"}, claimed.Updated.Add(time.Minute) })
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirA)
	edit(t, a, &claimed, func(c *ticket.Ticket) {
		c.Status, c.Assignee, c.Updated = ticket.Open, "", claimed.Updated.Add(2*time.Minute)
	})
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.Get("rp-1"); got.Status != ticket.Open || got.Assignee != "" {
		t.Fatalf("the newer local stop must win, got %s @%s", got.Status, got.Assignee)
	}
}

func TestIDCollisionStopsSyncInsteadOfLosingATicket(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	now := time.Now().UTC().Truncate(time.Second)
	mk := func(title string, created time.Time) *ticket.Ticket {
		return &ticket.Ticket{ID: "rp-2", Title: title, Status: ticket.Open, Type: "task", Created: created, Updated: created}
	}
	t.Chdir(dirA)
	edit(t, a, mk("fix parser", now), func(*ticket.Ticket) {})
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	edit(t, b, mk("update docs", now.Add(time.Second)), func(*ticket.Ticket) {})
	if _, err := b.Sync(); !errors.Is(err, ErrIDCollision) {
		t.Fatalf("want an id collision error, got %v", err)
	}
	if got, _ := b.Get("rp-2"); got == nil || got.Title != "update docs" {
		t.Fatalf("the local ticket must survive the aborted sync, got %+v", got)
	}
	if st := b.Status(); st.Dirty {
		t.Fatalf("aborted sync must leave a clean store: %+v", st)
	}
	// and no rebase or marker that would block the next change
	if _, err := os.Stat(filepath.Join(b.adminDir(), busyFile)); err == nil || b.rebasing() {
		t.Fatal("the stopped sync left a rebase or its marker behind")
	}
	edit(t, b, mk("update docs again", now.Add(2*time.Second)), func(*ticket.Ticket) {})
}

func TestMovedRepositoryRepairsTheStoreWorktree(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	run(t, base, "git", "init", "-q", "--bare", remote)
	a := clone(t, remote, "a")
	moved := filepath.Join(base, "moved")
	if err := os.Rename(a.Repo, moved); err != nil {
		t.Fatal(err)
	}
	t.Chdir(moved)
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	put(t, s, &ticket.Ticket{ID: "rp-moved", Title: "after the move", Status: ticket.Open, Type: "task", Created: now, Updated: now},
		ticket.Entry{TS: now, Ticket: "rp-moved", Actor: "a", Kind: ticket.KindCreate})
	out, err := exec.Command("git", "-C", s.Root, "log", "--oneline", "-1").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "rp-moved") {
		t.Fatalf("store worktree not usable after the move: %v %s", err, out)
	}
}

// The ticket branch explains itself to anyone who browses it, and its worktree is named
// like it.
func TestInitNamesTheBranchAndWorktreeGtixDev(t *testing.T) {
	isolateGit(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	run(t, filepath.Dir(remote), "git", "init", "-q", "--bare", remote)
	s := clone(t, remote, "a")
	if filepath.Base(s.Root) != "gtix.dev" {
		t.Fatalf("worktree %s, want .git/gtix.dev", s.Root)
	}
	out, err := exec.Command("git", "-C", s.Repo, "show", "gtix.dev:README.md").Output()
	if err != nil || !strings.Contains(string(out), "https://gtix.dev") || !strings.Contains(string(out), "go install gtix.dev@latest") {
		t.Fatalf("branch README: %v\n%s", err, out)
	}
}
