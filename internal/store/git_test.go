package store

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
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

// noSquash has sync push each change's commit (git config gtix.squash false), for the tests of
// what happens commit by commit.
func noSquash(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "gtix.squash")
	t.Setenv("GIT_CONFIG_VALUE_0", "false")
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
	s, _, err := InitWith(InitOptions{})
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

	b := clone(t, remote, "b") // fetches the existing ticket branch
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
	s, _, err := InitWith(InitOptions{Dir: dir})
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
	for _, sameName := range []bool{false, true} {
		t.Run(map[bool]string{false: "two names", true: "one name"}[sameName], func(t *testing.T) { testConcurrentClaim(t, sameName) })
	}
}

// Two agents under one name are told apart by their claim tokens.
func testConcurrentClaim(t *testing.T, sameName bool) {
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
		if sameName {
			who = "agent"
		}
		c.Status, c.Assignee, c.Updated, c.Claim = ticket.InProgress, who, at, NewClaim()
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
	if got, _ := b.Get("rp-1"); got.Assignee != map[bool]string{false: "a", true: "agent"}[sameName] || got.Claim != firstClaim(t, a) {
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
	if b, _, err = InitWith(InitOptions{}); err != nil {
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

func TestIDCollisionRenamesTheLocalTicket(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	now := time.Now().UTC().Truncate(time.Second)
	mk := func(id, title string, created time.Time, deps ...string) *ticket.Ticket {
		return &ticket.Ticket{ID: id, Title: title, Status: ticket.Open, Type: "task", Created: created, Updated: created, Deps: deps}
	}
	t.Chdir(dirA)
	put(t, a, mk("rp-2", "fix parser", now), ticket.Entry{TS: now, Ticket: "rp-2", Actor: "a", Kind: ticket.KindCreate})
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	later := now.Add(time.Second)
	put(t, b, mk("rp-2", "update docs", later), ticket.Entry{TS: later, Ticket: "rp-2", Actor: "b", Kind: ticket.KindCreate})
	put(t, b, mk("rp-3", "release", later, "rp-2"), ticket.Entry{TS: later, Ticket: "rp-3", Actor: "b", Kind: ticket.KindCreate})
	edit(t, b, mk("rp-2", "update the docs", later), func(tk *ticket.Ticket) { tk.Updated = later.Add(time.Second) })
	res, err := b.Sync()
	if err != nil || len(res.Renamed) != 1 {
		t.Fatalf("sync: %v %+v", err, res)
	}
	newID := strings.TrimPrefix(res.Renamed[0], "rp-2 → ")
	if got, _ := b.Get("rp-2"); got == nil || got.Title != "fix parser" {
		t.Fatalf("rp-2 must be the upstream ticket, got %+v", got)
	}
	got, err := b.Get(newID)
	if err != nil || got.Title != "update the docs" {
		t.Fatalf("the local ticket must survive as %s with its last edit: %+v %v", newID, got, err)
	}
	if log, _ := b.Log(newID); len(log) != 1 || log[0].Ticket != newID || log[0].Actor != "b" {
		t.Fatalf("its log moves with it: %+v", log)
	}
	if dep, _ := b.Get("rp-3"); len(dep.Deps) != 1 || dep.Deps[0] != newID {
		t.Fatalf("a local dependency follows the rename: %+v", dep.Deps)
	}
	if st := b.Status(); st.Dirty || st.Ahead != 0 {
		t.Fatalf("all pushed and clean: %+v", st)
	}
	t.Chdir(dirA)
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.Get(newID); got == nil || got.Title != "update the docs" {
		t.Fatalf("the other clone gets the renamed ticket: %+v", got)
	}
}

// One import run in two clones creates the same tickets twice: that is no collision.
func TestTheSameTicketCreatedInTwoClonesIsNoCollision(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	now := time.Now().UTC().Truncate(time.Second)
	mk := func(created time.Time) *ticket.Ticket {
		return &ticket.Ticket{ID: "imp-1", Title: "one", Description: "same", Status: ticket.Open, Type: "task", Created: created, Updated: created}
	}
	t.Chdir(dirA)
	put(t, a, mk(now), ticket.Entry{TS: now, Ticket: "imp-1", Actor: "a", Kind: ticket.KindCreate})
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	put(t, b, mk(now.Add(time.Minute)), ticket.Entry{TS: now.Add(time.Minute), Ticket: "imp-1", Actor: "b", Kind: ticket.KindCreate})
	if res, err := b.Sync(); err != nil || len(res.Renamed) != 0 {
		t.Fatalf("sync: %v %+v", err, res)
	}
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

// The ticket branch is gtix, in the worktree .git/gtix; it explains itself to anyone who
// browses it, and carries the format marker.
func TestInitNamesTheBranchAndWorktreeGtix(t *testing.T) {
	isolateGit(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	run(t, filepath.Dir(remote), "git", "init", "-q", "--bare", remote)
	s := clone(t, remote, "a")
	if filepath.Base(s.Root) != "gtix" || s.Branch != "gtix" || s.Central != "" {
		t.Fatalf("store %s on %q (central %q), want .git/gtix on gtix", s.Root, s.Branch, s.Central)
	}
	out, err := exec.Command("git", "-C", s.Repo, "show", "gtix:README.md").Output()
	if err != nil || !strings.Contains(string(out), "https://gtix.dev") || !strings.Contains(string(out), "go install gtix.dev/gtix@latest") {
		t.Fatalf("branch README: %v\n%s", err, out)
	}
	if f, err := exec.Command("git", "-C", s.Repo, "show", "gtix:"+FormatFile).Output(); err != nil || strings.TrimSpace(string(f)) != "1" {
		t.Fatalf("format marker: %v %q", err, f)
	}
}

func firstClaim(t *testing.T, a *Store) string {
	t.Helper()
	got, err := a.Get("rp-1")
	if err != nil {
		t.Fatal(err)
	}
	return got.Claim
}

// Detach starts a command in a session of its own (no terminal to ask on) and without GPG_TTY.
func TestDetach(t *testing.T) {
	t.Setenv("GPG_TTY", "/dev/pts/9")
	sid := "ps -o sid= -p $$" // Linux; macOS's ps has no session id
	if runtime.GOOS != "linux" {
		sid = "echo $$"
	}
	cmd := exec.Command("sh", "-c", "echo \"tty=${GPG_TTY:-none}\"; "+sid)
	Detach(cmd)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(string(out))
	if len(f) != 2 || f[0] != "tty=none" || cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Fatalf("not detached: %q", out)
	}
	if f[1] != strconv.Itoa(cmd.Process.Pid) {
		t.Fatalf("not a session of its own: sid %s, pid %d", f[1], cmd.Process.Pid)
	}
}

// A kind gtix does not know (gtix log --kind anything) is kept as it is, through a write and
// a read: the set of kinds is open.
func TestUnknownLogKindSurvives(t *testing.T) {
	isolateGit(t)
	s, _, err := InitWith(InitOptions{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	tk := &ticket.Ticket{ID: "k-1", Title: "kinds", Status: ticket.Open, Type: "task", Priority: 2, Created: now, Updated: now}
	put(t, s, tk, ticket.Entry{TS: now, Ticket: "k-1", Actor: "a", Kind: ticket.KindCreate})
	put(t, s, tk, ticket.Entry{TS: now, Ticket: "k-1", Actor: "a", Kind: "experiment-42", Msg: "tried it"})
	log, err := s.Log("k-1")
	if err != nil || len(log) != 2 || log[1].Kind != "experiment-42" || log[1].Msg != "tried it" {
		t.Fatalf("log %+v %v", log, err)
	}
}

// A ticket created and deleted in one clone between syncs, whose id another clone took
// meanwhile, leaves nothing to rename: sync goes through and the id is the other clone's.
func TestIDCollisionWithATicketDeletedLocally(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	now := time.Now().UTC().Truncate(time.Second)
	mk := func(id, title string, created time.Time) *ticket.Ticket {
		return &ticket.Ticket{ID: id, Title: title, Status: ticket.Open, Type: "task", Created: created, Updated: created}
	}
	t.Chdir(dirA)
	put(t, a, mk("rp-2", "fix parser", now), ticket.Entry{TS: now, Ticket: "rp-2", Actor: "a", Kind: ticket.KindCreate})
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	later := now.Add(time.Second)
	put(t, b, mk("rp-2", "a mistake", later), ticket.Entry{TS: later, Ticket: "rp-2", Actor: "b", Kind: ticket.KindCreate})
	put(t, b, mk("rp-3", "kept", later), ticket.Entry{TS: later, Ticket: "rp-3", Actor: "b", Kind: ticket.KindCreate})
	if err := b.Mutate("gtix: delete rp-2", func() error { return b.Delete("rp-2") }); err != nil {
		t.Fatal(err)
	}
	res, err := b.Sync()
	if err != nil || len(res.Renamed) != 0 {
		t.Fatalf("sync: %v %+v", err, res)
	}
	if got, _ := b.Get("rp-2"); got == nil || got.Title != "fix parser" {
		t.Fatalf("rp-2 must be the upstream ticket, got %+v", got)
	}
	if got, _ := b.Get("rp-3"); got == nil {
		t.Fatal("the other local change is lost")
	}
	if st := b.Status(); st.Dirty || st.Ahead != 0 {
		t.Fatalf("all pushed and clean: %+v", st)
	}
}

// blobAt refuses a deleted file larger than gtix reads before reading it, and gives "" for
// one the revision does not have; restore reads the deleted ticket back.
func TestRestoreRefusesAnOversizedFile(t *testing.T) {
	a, _, dirA, _, _ := twoClones(t)
	t.Chdir(dirA)
	now := time.Now().UTC().Truncate(time.Second)
	put(t, a, &ticket.Ticket{ID: "rp-9", Title: "big log", Status: ticket.Open, Type: "task", Created: now, Updated: now},
		ticket.Entry{TS: now, Ticket: "rp-9", Actor: "a", Kind: ticket.KindCreate, Msg: strings.Repeat("x", 200)})
	if err := a.Mutate("gtix: delete rp-9", func() error { return a.Delete("rp-9") }); err != nil {
		t.Fatal(err)
	}
	d, ok := a.Deleted("rp-9")
	if !ok || d.Pending {
		t.Fatalf("deleted: %+v %v", d, ok)
	}
	if _, err := a.blobAt(d.source(), "rp-9.jsonl", 100); err == nil || !strings.Contains(err.Error(), "larger than gtix reads") {
		t.Fatalf("an oversized log: %v", err)
	}
	if got, err := a.blobAt(d.source(), "rp-9.missing", 100); err != nil || got != "" {
		t.Fatalf("a file the revision does not have: %q %v", got, err)
	}
	if _, err := a.Restore("rp-9"); err != nil || !a.Exists("rp-9") {
		t.Fatalf("restore: %v", err)
	}
}
