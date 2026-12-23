package store

import (
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

func commitsOn(t *testing.T, dir, rng string) []string {
	t.Helper()
	out, err := git(dir, "log", "--format=%s", rng)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(strings.ReplaceAll(strings.TrimSpace(out), " ", "_"))
}

// Sync pushes the changes not on origin yet as one commit naming each of them (a batch's
// lines, not its subject); the other clone gets every change; a conflict with what came in
// is settled once. git config gtix.squash false pushes each commit.
func TestSyncSquashesTheLocalCommits(t *testing.T) {
	a, b, dirA, dirB, tk := twoClones(t)
	now := tk.Updated.Add(time.Minute)
	t.Chdir(dirB)
	for i, msg := range []string{"one", "two"} {
		if err := b.Mutate("gtix: log rp-1 by b ("+msg+")", func() error {
			return b.Append(ticket.Entry{TS: now.Add(time.Duration(i) * time.Second), Ticket: "rp-1", Actor: "b", Kind: ticket.KindDecision, Msg: msg})
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(DeferEnv, "1") // a batch of two: the monitor's commit
	for _, id := range []string{"rp-2", "rp-3"} {
		put(t, b, &ticket.Ticket{ID: id, Title: id, Status: ticket.Open, Type: "task", Created: now, Updated: now}, ticket.Entry{TS: now, Ticket: id, Actor: "b", Kind: ticket.KindCreate})
	}
	if _, err := b.Commit(); err != nil {
		t.Fatal(err)
	}
	t.Setenv(DeferEnv, "")
	t.Chdir(dirA) // meanwhile upstream: a change of the same ticket, so the rebase has work
	later := *tk
	later.Title, later.Updated = "renamed upstream", now.Add(time.Hour)
	put(t, a, &later, ticket.Entry{TS: now.Add(time.Hour), Ticket: "rp-1", Actor: "a", Kind: ticket.KindUpdate})
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}

	before := len(commitsOn(t, dirB, "origin/gtix"))
	res := syncAs(t, b, dirB, "b")
	if res.Pushed != 1 || res.Squashed != 4 || res.Pulled != 1 || !strings.Contains(res.String(), "pushed 4 changes in 1 commit") {
		t.Fatalf("%+v: %s", res, res)
	}
	msg, _ := git(b.Root, "log", "-1", "--format=%B", "origin/gtix")
	if !strings.HasPrefix(msg, "gtix: 4 changes\n\n") || strings.Count(msg, "gtix: 2 changes") != 0 ||
		!strings.Contains(msg, "(one)") || !strings.Contains(msg, "(two)") || !strings.Contains(msg, "test rp-2") || !strings.Contains(msg, "test rp-3") {
		t.Fatalf("message:\n%s", msg)
	}
	if n := len(commitsOn(t, dirB, "origin/gtix")); n != before+2 { // a's change and b's one
		t.Fatalf("%d commits went up, want 2 (a's, b's squashed)", n-before)
	}
	syncAs(t, a, dirA, "a")
	got, err := a.Get("rp-1")
	log, _ := a.Log("rp-1")
	if err != nil || got.Title != "renamed upstream" || len(log) < 4 || !a.Exists("rp-2") || !a.Exists("rp-3") {
		t.Fatalf("the other clone: %v %+v, %d entries", err, got, len(log))
	}

	// switched off: each commit goes up
	noSquash(t)
	t.Chdir(dirB)
	for _, id := range []string{"rp-4", "rp-5"} {
		put(t, b, &ticket.Ticket{ID: id, Title: id, Status: ticket.Open, Type: "task", Created: now, Updated: now}, ticket.Entry{TS: now, Ticket: id, Actor: "b", Kind: ticket.KindCreate})
	}
	if res := syncAs(t, b, dirB, "b"); res.Pushed != 2 || res.Squashed != 0 {
		t.Fatalf("gtix.squash false: %+v", res)
	}
}

// One change alone is pushed as it is; a branch pushed for the first time keeps its history
// (nothing on origin to squash onto).
func TestSyncSquashLeavesOneCommitAndTheFirstPush(t *testing.T) {
	a, _, dirA, _, _ := twoClones(t)
	if n := len(commitsOn(t, a.Root, "origin/gtix")); n < 2 {
		t.Fatalf("the first push squashed the history: %d commits", n)
	}
	t.Chdir(dirA)
	now := time.Now().UTC().Truncate(time.Second)
	put(t, a, &ticket.Ticket{ID: "rp-7", Title: "one", Status: ticket.Open, Type: "task", Created: now, Updated: now}, ticket.Entry{TS: now, Ticket: "rp-7", Actor: "a", Kind: ticket.KindCreate})
	head := revParse(a.Root, "rev-parse", "HEAD")
	if res := syncAs(t, a, dirA, "a"); res.Pushed != 1 || res.Squashed != 0 || revParse(a.Root, "rev-parse", "HEAD") != head {
		t.Fatalf("one change: %+v", res)
	}
}

// A squash whose commit fails (a signing key the monitor cannot unlock) leaves the branch as
// it was and says why; the sync goes on and pushes the commits as they are.
func TestSyncSquashFailingPushesTheCommits(t *testing.T) {
	a, _, dirA, _, _ := twoClones(t)
	t.Chdir(dirA)
	twoChanges(t, a, "rp-7", "rp-8")
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "commit.gpgsign")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")
	t.Setenv("GIT_CONFIG_KEY_1", "gpg.program")
	t.Setenv("GIT_CONFIG_VALUE_1", "false")
	var said []string
	prev := SetNotify(func(m string) { said = append(said, m) })
	t.Cleanup(func() { SetNotify(prev) })
	res, err := a.Sync()
	if err != nil || res.Pushed != 2 || res.Squashed != 0 || len(said) != 1 || !strings.Contains(said[0], "not squashed") {
		t.Fatalf("%v: %+v, said %q", err, res, said)
	}
	if len(a.Pending()) != 0 {
		t.Fatalf("lines left pending: %q", a.Pending())
	}
}

// gtix dying between squash's reset and its commit loses no change: the next commit takes
// them up, its message naming each.
func TestSyncSquashCrashKeepsTheChanges(t *testing.T) {
	a, _, dirA, _, _ := twoClones(t)
	t.Chdir(dirA)
	twoChanges(t, a, "rp-7", "rp-8")
	afterSquashReset = func() { panic("killed") }
	t.Cleanup(func() { afterSquashReset = func() {} })
	func() {
		defer func() { _ = recover() }()
		_, _ = a.Sync()
	}()
	afterSquashReset = func() {}
	if _, err := a.Commit(); err != nil {
		t.Fatal(err)
	}
	msg, _ := git(a.Root, "log", "-1", "--format=%B")
	if !strings.Contains(msg, "test rp-7") || !strings.Contains(msg, "test rp-8") || !a.Exists("rp-7") || !a.Exists("rp-8") {
		t.Fatalf("after the crash: %q", msg)
	}
}

// Never squashed: a GTIX_DIR store (the branch is its owner's), commits with a merge among
// them, and a store whose own git config says gtix.squash false, wherever gtix runs.
func TestSyncSquashLeavesOthersAlone(t *testing.T) {
	a, _, dirA, _, _ := twoClones(t)
	t.Chdir(dirA)
	twoChanges(t, a, "rp-7", "rp-8")
	run(t, a.Root, "git", "config", "gtix.squash", "false")
	t.Chdir(t.TempDir()) // gtix run elsewhere: the store's config still counts
	if res, err := a.Sync(); err != nil || res.Pushed != 2 || res.Squashed != 0 {
		t.Fatalf("the store's gtix.squash false: %v %+v", err, res)
	}
	run(t, a.Root, "git", "config", "--unset", "gtix.squash")

	t.Chdir(dirA)
	run(t, a.Root, "git", "checkout", "-q", "-b", "side")
	run(t, a.Root, "sh", "-c", "echo x > notes.txt && git add notes.txt && git commit -qm side")
	run(t, a.Root, "git", "checkout", "-q", "gtix")
	twoChanges(t, a, "rp-9", "rp-10")
	run(t, a.Root, "git", "merge", "-q", "--no-ff", "-m", "merge side", "side")
	var said []string
	prev := SetNotify(func(m string) { said = append(said, m) })
	t.Cleanup(func() { SetNotify(prev) })
	if res := syncAs(t, a, dirA, "a"); res.Squashed != 0 || res.Pushed < 3 || len(said) != 1 || !strings.Contains(said[0], "merge") {
		t.Fatalf("with a merge: %+v, said %q", res, said)
	}

	t.Setenv("GTIX_DIR", a.Root) // the ticket branch's checkout itself: its owner's
	s, err := Open()
	if err != nil || s.Repo != "" {
		t.Fatalf("%v %+v", err, s)
	}
	twoChanges(t, s, "rp-11", "rp-12")
	if res, err := s.Sync(); err != nil || res.Pushed != 2 || res.Squashed != 0 {
		t.Fatalf("GTIX_DIR: %v %+v", err, res)
	}
}

func twoChanges(t *testing.T, s *Store, ids ...string) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	for _, id := range ids {
		put(t, s, &ticket.Ticket{ID: id, Title: id, Status: ticket.Open, Type: "task", Created: now, Updated: now}, ticket.Entry{TS: now, Ticket: id, Actor: "a", Kind: ticket.KindCreate})
	}
}
