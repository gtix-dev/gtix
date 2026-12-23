package store

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

// renameIn renames as gtix rename does: the files, the references, a log entry.
func renameIn(t *testing.T, s *Store, old, new string) {
	t.Helper()
	if err := s.Mutate("gtix: rename "+old+" to "+new, func() error {
		if err := s.RenameTicket(old, new); err != nil {
			return err
		}
		return s.Append(ticket.Entry{TS: time.Now().UTC(), Ticket: new, Actor: "a", Kind: ticket.KindUpdate, Msg: "renamed from " + old})
	}); err != nil {
		t.Fatal(err)
	}
}

func hasEntry(t *testing.T, s *Store, id, msg string) bool {
	t.Helper()
	log, err := s.Log(id)
	return err == nil && slices.ContainsFunc(log, func(e ticket.Entry) bool { return e.Msg == msg })
}

// Local work on a ticket another clone renamed meanwhile goes to the new id on sync: no
// old file comes back, nothing is "kept", the other clone gets the change; the local
// commits became one (said so with squashing off).
func TestSyncFollowsARenameOfALocallyChangedTicket(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	noSquash(t)
	t.Chdir(dirA)
	renameIn(t, a, "rp-1", "rp-1n")
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	logOnly(t, b, &ticket.Ticket{ID: "rp-1"})
	if err := b.Mutate("gtix: log rp-1 again", func() error {
		return b.Append(ticket.Entry{TS: time.Now().UTC(), Ticket: "rp-1", Actor: "b", Kind: ticket.KindDecision, Msg: "second"})
	}); err != nil {
		t.Fatal(err)
	}
	var said []string
	prev := SetNotify(func(m string) { said = append(said, m) })
	t.Cleanup(func() { SetNotify(prev) })
	res, err := b.Sync()
	if err != nil {
		t.Fatal(err)
	}
	if b.Exists("rp-1") || !b.Exists("rp-1n") || len(res.Kept) != 0 || !hasEntry(t, b, "rp-1n", "the change") || !hasEntry(t, b, "rp-1n", "second") || !hasEntry(t, b, "rp-1n", "renamed from rp-1") {
		t.Fatalf("after following: rp-1 %v, rp-1n %v, %s", b.Exists("rp-1"), b.Exists("rp-1n"), res)
	}
	if len(said) != 1 || !strings.Contains(said[0], "became one commit") {
		t.Fatalf("said %q", said)
	}
	msg, _ := git(b.Root, "log", "-1", "--format=%B", "origin/gtix")
	if !strings.Contains(msg, "followed the renames of another clone: rp-1 → rp-1n") {
		t.Fatalf("message:\n%s", msg)
	}
	t.Chdir(dirA)
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	if a.Exists("rp-1") || !hasEntry(t, a, "rp-1n", "second") {
		t.Fatal("the other clone did not get the change on the new id")
	}
}

// A ticket made here whose parent and dependency another clone renamed points at the new id;
// a chain of renames there (x to y to z) is followed to its end.
func TestSyncFollowsRenamesInReferencesAndChains(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	t.Chdir(dirA)
	renameIn(t, a, "rp-1", "rp-mid")
	renameIn(t, a, "rp-mid", "rp-end")
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	now := time.Now().UTC().Truncate(time.Second)
	put(t, b, &ticket.Ticket{ID: "rp-2", Title: "child", Status: ticket.Open, Type: "task", Parent: "rp-1", Deps: []string{"rp-1"}, Created: now, Updated: now}, ticket.Entry{TS: now, Ticket: "rp-2", Actor: "b", Kind: ticket.KindCreate})
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	c, err := b.Get("rp-2")
	if err != nil || c.Parent != "rp-end" || !slices.Equal(c.Deps, []string{"rp-end"}) || b.Exists("rp-1") || b.Exists("rp-mid") {
		t.Fatalf("%v %+v", err, c)
	}
}

// A ticket deleted here that another clone renamed: said so, and the renamed one stays;
// work that touches no renamed ticket is not folded.
func TestSyncRenameMeetsALocalDeleteAndUntouchedWork(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	noSquash(t)
	t.Chdir(dirA)
	renameIn(t, a, "rp-1", "rp-1n")
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	if err := b.Mutate("gtix: delete rp-1", func() error { return b.Delete("rp-1") }); err != nil {
		t.Fatal(err)
	}
	var said []string
	prev := SetNotify(func(m string) { said = append(said, m) })
	t.Cleanup(func() { SetNotify(prev) })
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if !b.Exists("rp-1n") || len(said) == 0 || !strings.Contains(said[0], "and deleted here: rp-1n kept") {
		t.Fatalf("rp-1n %v, said %q", b.Exists("rp-1n"), said)
	}

	t.Chdir(dirA)
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	renameIn(t, a, "rp-1n", "rp-1m")
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	now := time.Now().UTC().Truncate(time.Second)
	for _, id := range []string{"rp-5", "rp-6"} {
		put(t, b, &ticket.Ticket{ID: id, Title: id, Status: ticket.Open, Type: "task", Created: now, Updated: now}, ticket.Entry{TS: now, Ticket: id, Actor: "b", Kind: ticket.KindCreate})
	}
	if res, err := b.Sync(); err != nil || res.Pushed != 2 || b.Exists("rp-1n") || !b.Exists("rp-1m") {
		t.Fatalf("untouched work: %v %+v", err, res)
	}
}

// Not renames: a "renamed from" line for an id origin did not take away (one reused here), and
// one logged as anything but a rename's update. A folded commit that cannot be made puts back
// the branch and the files, and says why; the local work is as it was.
func TestSyncFollowsOnlyRealRenames(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	now := time.Now().UTC().Truncate(time.Second)
	t.Chdir(dirA)
	for _, id := range []string{"rp-7", "rp-9"} {
		put(t, a, &ticket.Ticket{ID: id, Title: id, Status: ticket.Open, Type: "task", Created: now, Updated: now}, ticket.Entry{TS: now, Ticket: id, Actor: "a", Kind: ticket.KindCreate})
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirA)                                    // rp-9 stays; rp-7 goes, and a decision only says renamed
	if err := a.Mutate("gtix: lines", func() error { // on tickets new upstream, which this clone has not
		for id, e := range map[string]ticket.Entry{
			"rp-x": {TS: now, Ticket: "rp-x", Actor: "a", Kind: ticket.KindUpdate, Msg: "renamed from rp-9"},
			"rp-y": {TS: now, Ticket: "rp-y", Actor: "a", Kind: ticket.KindDecision, Msg: "renamed from rp-7"},
		} {
			if err := a.Put(&ticket.Ticket{ID: id, Title: id, Status: ticket.Open, Type: "task", Created: now, Updated: now}); err != nil {
				return err
			}
			if err := a.Append(e); err != nil {
				return err
			}
		}
		return a.Delete("rp-7")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	logOnly(t, b, &ticket.Ticket{ID: "rp-9"})
	logOnly(t, b, &ticket.Ticket{ID: "rp-7"})
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if !b.Exists("rp-9") || !hasEntry(t, b, "rp-9", "the change") || !b.Exists("rp-7") || !hasEntry(t, b, "rp-7", "the change") {
		t.Fatalf("followed what was no rename: rp-9 %v, rp-7 %v", b.Exists("rp-9"), b.Exists("rp-7"))
	}

	// a real rename, and a commit that cannot be made
	t.Chdir(dirA)
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	renameIn(t, a, "rp-9", "rp-9n")
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	logOnly(t, b, &ticket.Ticket{ID: "rp-9"})
	head := revParse(b.Root, "rev-parse", "HEAD")
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "commit.gpgsign")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")
	t.Setenv("GIT_CONFIG_KEY_1", "gpg.program")
	t.Setenv("GIT_CONFIG_VALUE_1", "false")
	_, err := b.Sync()
	st, _ := git(b.Root, "status", "--porcelain")
	if err == nil || !strings.Contains(err.Error(), "following the renames") || revParse(b.Root, "rev-parse", "HEAD") != head || strings.TrimSpace(st) != "" || !b.Exists("rp-9") || b.Exists("rp-9n") {
		t.Fatalf("%v: head moved %v, status %q", err, revParse(b.Root, "rev-parse", "HEAD") != head, st)
	}
}

// An ignore rule on ticket files (the user's core.excludesFile) does not keep the renamed
// files out of the folded commit: the local change survives.
func TestSyncFollowsRenamesPastIgnoreRules(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	t.Chdir(dirA)
	renameIn(t, a, "rp-1", "rp-1n")
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	logOnly(t, b, &ticket.Ticket{ID: "rp-1"})
	ignore := filepath.Join(t.TempDir(), "ignore")
	if err := os.WriteFile(ignore, []byte("*.md\n*.jsonl\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.excludesFile")
	t.Setenv("GIT_CONFIG_VALUE_0", ignore)
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if !hasEntry(t, b, "rp-1n", "the change") || b.Exists("rp-1") {
		t.Fatal("the local change was lost to an ignore rule")
	}
	if out, _ := git(b.Root, "show", "origin/gtix:tickets/rp-1n.jsonl"); !strings.Contains(out, "the change") {
		t.Fatal("the change did not go up")
	}
}

// gtix killed while folding (after the reset, the renames half made): the next change puts
// the branch and the files back as they were before the sync, and says so.
func TestSyncKilledWhileFoldingIsPutBack(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	t.Chdir(dirA)
	renameIn(t, a, "rp-1", "rp-1n")
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	logOnly(t, b, &ticket.Ticket{ID: "rp-1"})
	head := revParse(b.Root, "rev-parse", "HEAD")
	var fold []byte
	afterSquashReset = func() { fold, _ = os.ReadFile(b.foldPath()); panic("killed") }
	t.Cleanup(func() { afterSquashReset = func() {} })
	func() {
		defer func() { _ = recover() }()
		_, _ = b.Sync()
	}()
	afterSquashReset = func() {}
	// what a kill leaves, which the panic's deferred clean-up took away
	if err := os.WriteFile(b.foldPath(), fold, 0o644); err != nil || len(fold) == 0 {
		t.Fatalf("no fold marker: %v", err)
	}
	if err := os.WriteFile(filepath.Join(b.adminDir(), busyFile), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var said []string
	prev := SetNotify(func(m string) { said = append(said, m) })
	t.Cleanup(func() { SetNotify(prev) })
	logOnly(t, b, &ticket.Ticket{ID: "rp-1"}) // the next change
	if got := revParse(b.Root, "rev-parse", "HEAD~1"); got != head || len(said) == 0 || !strings.Contains(said[0], "put the store back") || len(b.Pending()) != 0 {
		t.Fatalf("not put back: HEAD~1 %s, want %s; said %q; pending %q", got, head, said, b.Pending())
	}
	if _, err := os.Stat(b.foldPath()); err == nil {
		t.Fatal("the fold marker stayed")
	}
	if _, err := b.Sync(); err != nil || !b.Exists("rp-1n") || b.Exists("rp-1") {
		t.Fatalf("the sync after: %v", err)
	}
}

// Both clones renamed the same ticket before they synced: to the same id (as shortening ids
// in two clones does), or to two. One ticket is left, the other clone's id, with the local
// changes made under either id.
func TestSyncSameTicketRenamedInBothClones(t *testing.T) {
	for _, to := range []string{"rp-1a", "rp-1b"} {
		t.Run(to, func(t *testing.T) {
			a, b, dirA, dirB, _ := twoClones(t)
			t.Chdir(dirA)
			renameIn(t, a, "rp-1", "rp-1a")
			if _, err := a.Sync(); err != nil {
				t.Fatal(err)
			}
			t.Chdir(dirB)
			renameIn(t, b, "rp-1", to)
			logOnly(t, b, &ticket.Ticket{ID: to})
			var said []string
			prev := SetNotify(func(m string) { said = append(said, m) })
			t.Cleanup(func() { SetNotify(prev) })
			if _, err := b.Sync(); err != nil {
				t.Fatal(err)
			}
			ids, _ := b.IDs()
			if !slices.Equal(ids, []string{"rp-1a"}) || !hasEntry(t, b, "rp-1a", "the change") {
				t.Fatalf("tickets %v; said %q", ids, said)
			}
			if to == "rp-1a" && len(said) > 0 {
				t.Fatalf("the same rename was reported: %q", said)
			}
			if out, _ := git(b.Root, "ls-tree", "--name-only", "origin/gtix", "tickets/"); strings.Contains(out, "rp-1b") || strings.Contains(out, "rp-1.md") {
				t.Fatalf("pushed:\n%s", out)
			}
		})
	}
}
