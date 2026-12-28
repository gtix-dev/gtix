package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

// three makes two clones that both have rp-1 (shared), rp-2 and rp-3, each with a creation
// time of its own and a log line that names it.
func three(t *testing.T) (a, b *Store, inA, inB func()) {
	t.Helper()
	a, b, dirA, dirB, _ := twoClones(t)
	t.Chdir(dirA)
	now := time.Now().UTC().Truncate(time.Second)
	for i, id := range []string{"rp-2", "rp-3"} {
		c := now.Add(time.Duration(i-10) * time.Minute)
		put(t, a, &ticket.Ticket{ID: id, Title: "title of " + id, Status: ticket.Open, Type: "task", Created: c, Updated: c}, ticket.Entry{TS: c, Ticket: id, Actor: "a", Kind: ticket.KindCreate, Msg: "born " + id})
	}
	note(t, a, "rp-1", "born rp-1")
	mustSync(t, a)
	t.Chdir(dirB)
	mustSync(t, b)
	return a, b, func() { t.Chdir(dirA) }, func() { t.Chdir(dirB) }
}

func note(t *testing.T, s *Store, id, msg string) {
	t.Helper()
	if err := s.Mutate("gtix: log "+id, func() error {
		return s.Append(ticket.Entry{TS: time.Now().UTC(), Ticket: id, Actor: "x", Kind: ticket.Kind("progress"), Msg: msg})
	}); err != nil {
		t.Fatal(err)
	}
}

func mustSync(t *testing.T, s *Store) SyncResult {
	t.Helper()
	res, err := s.Sync()
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// change edits a ticket as gtix update does, a moment later than any change before.
func change(t *testing.T, s *Store, id string, fn func(*ticket.Ticket)) {
	t.Helper()
	if err := s.Mutate("gtix: update "+id, func() error {
		tk, err := s.Get(id)
		if err != nil {
			return err
		}
		fn(tk)
		time.Sleep(2 * time.Millisecond)
		tk.Updated = time.Now().UTC().Truncate(time.Millisecond)
		return s.Put(tk)
	}); err != nil {
		t.Fatal(err)
	}
}

// born is the ticket whose log says it was born as id; a store has it once, readable, with
// its own birth line only.
func born(t *testing.T, s *Store, id string) *ticket.Ticket {
	t.Helper()
	ids, _ := s.IDs()
	var found *ticket.Ticket
	for _, x := range ids {
		tk, err := s.Get(x)
		if err != nil {
			t.Fatalf("%s is damaged: %v", x, err)
		}
		var births []string
		log, _ := s.Log(x)
		for _, e := range log {
			if e.Ticket != x {
				t.Fatalf("%s: a log line of %s", x, e.Ticket)
			}
			if strings.HasPrefix(e.Msg, "born ") {
				births = append(births, e.Msg)
			}
		}
		if slices.Contains(births, "born "+id) {
			if found != nil || len(births) != 1 {
				t.Fatalf("%s twice or mixed: %s has %q", id, x, births)
			}
			found = tk
		}
	}
	if found == nil {
		t.Fatalf("%s is lost; tickets %v", id, ids)
	}
	return found
}

func sameTree(t *testing.T, a, b *Store) {
	t.Helper()
	if x, y := revParse(a.Root, "rev-parse", "HEAD:tickets"), revParse(b.Root, "rev-parse", "HEAD:tickets"); x != y || x == "" {
		t.Fatalf("the clones differ: %s %s", x, y)
	}
}

// Renames that reuse ids, upstream or here, met by work in the other clone: every ticket
// stays one ticket, with the other clone's changes, and references mean the same ticket.
func TestSyncTellsTicketsByIdentity(t *testing.T) {
	steps := map[string][][2]string{
		"chain":          {{"rp-2", "x-c"}, {"rp-1", "rp-2"}, {"rp-2", "x-d"}},
		"swap":           {{"rp-1", "tmp"}, {"rp-2", "rp-1"}, {"tmp", "rp-2"}},
		"shift":          {{"rp-1", "x-1"}, {"rp-2", "rp-1"}},
		"there and back": {{"rp-1", "x-1"}, {"x-1", "rp-1"}, {"rp-2", "x-2"}},
		"cycle":          {{"rp-1", "tmp"}, {"rp-2", "rp-1"}, {"rp-3", "rp-2"}, {"tmp", "rp-3"}},
	}
	for name, renames := range steps {
		for _, renamerFirst := range []bool{true, false} {
			for _, squash := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/renamer first %v/squash %v", name, renamerFirst, squash), func(t *testing.T) {
					a, b, inA, inB := three(t)
					if !squash {
						noSquash(t)
					}
					rename := func() {
						inA()
						for _, r := range renames {
							renameIn(t, a, r[0], r[1])
						}
						note(t, a, born(t, a, "rp-2").ID, "a on 2")
					}
					work := func() {
						inB()
						change(t, b, "rp-1", func(x *ticket.Ticket) { x.Description = "b on 1" })
						note(t, b, "rp-1", "b on 1")
						note(t, b, "rp-2", "b on 2")
						change(t, b, "rp-3", func(x *ticket.Ticket) { x.Parent, x.Deps = "rp-1", []string{"rp-2"} })
					}
					rename()
					work()
					if renamerFirst {
						inA()
						mustSync(t, a)
						inB()
						mustSync(t, b)
						inA()
						mustSync(t, a)
					} else {
						inB()
						mustSync(t, b)
						inA()
						mustSync(t, a)
						inB()
						mustSync(t, b)
					}
					sameTree(t, a, b)
					for _, s := range []*Store{a, b} {
						if ids, _ := s.IDs(); len(ids) != 3 {
							t.Fatalf("tickets %v", ids)
						}
						one, two, thr := born(t, s, "rp-1"), born(t, s, "rp-2"), born(t, s, "rp-3")
						if one.Description != "b on 1" || !hasEntry(t, s, one.ID, "b on 1") || !hasEntry(t, s, two.ID, "b on 2") || !hasEntry(t, s, two.ID, "a on 2") {
							t.Fatalf("a change is lost or misplaced: %+v", one)
						}
						if thr.Parent != one.ID || !slices.Equal(thr.Deps, []string{two.ID}) {
							t.Fatalf("rp-3 refers to %s, %v; want %s, %s", thr.Parent, thr.Deps, one.ID, two.ID)
						}
					}
				})
			}
		}
	}
}

// Two clones give different tickets one new id: the clone that syncs second gets a new id
// for its own, and sync does not get stuck.
func TestSyncOneNewIDForTwoTickets(t *testing.T) {
	for _, more := range []bool{false, true} {
		t.Run(fmt.Sprint(more), func(t *testing.T) {
			a, b, inA, inB := three(t)
			inA()
			renameIn(t, a, "rp-1", "p")
			mustSync(t, a)
			inB()
			renameIn(t, b, "rp-2", "p")
			if more {
				renameIn(t, b, "rp-1", "q")
				note(t, b, "q", "localnote")
			}
			res := mustSync(t, b)
			if born(t, b, "rp-1").ID != "p" || born(t, b, "rp-2").ID == "p" || len(res.Renamed) != 1 {
				t.Fatalf("rp-1 is %s, rp-2 is %s, %s", born(t, b, "rp-1").ID, born(t, b, "rp-2").ID, res)
			}
			if more && !hasEntry(t, b, "p", "localnote") {
				t.Fatal("the local note is lost")
			}
			inA()
			mustSync(t, a)
			sameTree(t, a, b)
		})
	}
}

// A claim pushed by one clone is not taken over by another that renamed the ticket and
// started it before it synced.
func TestPushedClaimSurvivesARename(t *testing.T) {
	a, b, inA, inB := three(t)
	start := func(s *Store, id, who string) {
		change(t, s, id, func(x *ticket.Ticket) { x.Status, x.Assignee, x.Claim = ticket.InProgress, who, NewClaim() })
	}
	inA()
	start(a, "rp-1", "alice")
	mustSync(t, a)
	inB()
	renameIn(t, b, "rp-1", "q")
	start(b, "q", "bob")
	mustSync(t, b)
	if q := born(t, b, "rp-1"); q.ID != "q" || q.Assignee != "alice" {
		t.Fatalf("%s is assigned to %s", q.ID, q.Assignee)
	}
}

// Log lines that went through a rename are not told apart by their form: none comes twice.
func TestSyncDoesNotRepeatLogLines(t *testing.T) {
	a, b, inA, inB := three(t)
	inA()
	note(t, a, "rp-1", "one")
	mustSync(t, a)
	inB()
	renameIn(t, b, "rp-1", "q")
	mustSync(t, b)
	inA()
	note(t, a, "rp-1", "two")
	mustSync(t, a)
	log, _ := a.Log("q")
	n := map[string]int{}
	for _, e := range log {
		n[e.Msg]++
	}
	if n["one"] != 1 || n["two"] != 1 || n["born rp-1"] != 1 {
		t.Fatalf("%v", n)
	}
}

// A merge among the local commits does not keep sync from following a rename.
func TestSyncFollowsARenameAcrossALocalMerge(t *testing.T) {
	a, b, inA, inB := three(t)
	inA()
	renameIn(t, a, "rp-1", "q")
	mustSync(t, a)
	inB()
	note(t, b, "rp-1", "mine")
	run(t, b.Root, "sh", "-c", "git checkout -q -b side HEAD~1 && echo x > note.txt && git add note.txt && git commit -qm side && git checkout -q gtix && git merge -q --no-ff -m merge side")
	mustSync(t, b)
	if x := born(t, b, "rp-1"); x.ID != "q" || !hasEntry(t, b, "q", "mine") {
		t.Fatalf("%+v", x)
	}
	if _, err := os.Stat(filepath.Join(b.Root, "note.txt")); err != nil {
		t.Fatal("the file of the merged branch is lost")
	}
}

// An old id keeps meaning its ticket, however many tickets were renamed at once and
// whatever else the renaming commit changed.
func TestOldIDsResolveWhateverGitTakesForARename(t *testing.T) {
	a, _, inA, _ := three(t)
	inA()
	renameIn(t, a, "rp-1", "q")
	change(t, a, "q", func(x *ticket.Ticket) { x.Description = strings.Repeat("quite another text\n", 60) })
	mustSync(t, a)
	if id, err := a.Resolve("rp-1"); err != nil || id != "q" {
		t.Fatalf("%s %v", id, err)
	}
	if d, ok := a.Deleted("rp-1"); ok {
		t.Fatalf("taken for deleted: %+v", d)
	}
	if err := a.Mutate("gtix: many", func() error {
		for i := range 1100 {
			c := time.Unix(1767225600+int64(i), 0).UTC()
			id := fmt.Sprintf("gt-%06x0000", i*7919)
			if err := a.Put(&ticket.Ticket{ID: id, Title: fmt.Sprintf("ticket %d", i), Status: ticket.Open, Type: "task", Created: c, Updated: c}); err != nil {
				return err
			}
			if err := a.Append(ticket.Entry{TS: c, Ticket: id, Actor: "a", Kind: ticket.KindCreate}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	plan := shorten(t, a)
	n := 0
	for old, to := range plan {
		if id, err := a.Resolve(old); err != nil || id != to {
			t.Fatalf("%s: %s %v", old, id, err)
		}
		if n++; n == 5 {
			break
		}
	}
}

// Another ticket whose id starts with an old id is not taken for the renamed one.
func TestAnOldIDIsNoAbbreviationOfAnotherTicket(t *testing.T) {
	a, _, inA, _ := three(t)
	inA()
	renameIn(t, a, "rp-2", "login")
	now := time.Now().UTC()
	put(t, a, &ticket.Ticket{ID: "rp-2ff", Title: "other", Status: ticket.Open, Type: "task", Created: now, Updated: now}, ticket.Entry{TS: now, Ticket: "rp-2ff", Actor: "a", Kind: ticket.KindCreate})
	if id, err := a.Resolve("rp-2"); err == nil || !strings.Contains(err.Error(), "login") || !strings.Contains(err.Error(), "rp-2ff") {
		t.Fatalf("%s %v", id, err)
	}
}

// Shortening gives no ticket an id another one had, one that was renamed away before a sync
// (so that no commit has it) included.
func TestShortPlanKnowsIDsOnlyLogsName(t *testing.T) {
	a, _, inA, _ := three(t)
	inA()
	renameIn(t, a, "rp-1", "gt-abcd9999")
	renameIn(t, a, "rp-2", "gt-abcd")
	renameIn(t, a, "gt-abcd", "gt-bbbb")
	mustSync(t, a)
	plan, _, err := a.ShortPlan()
	if err != nil || plan["gt-abcd9999"] == "" || plan["gt-abcd9999"] == "gt-abcd" {
		t.Fatalf("%v %v", plan, err)
	}
}

// A ticket deleted while a similar one was made in the same commit was deleted.
func TestADeletionIsNoRenameToASimilarTicket(t *testing.T) {
	a, _, inA, _ := three(t)
	inA()
	if err := a.Mutate("gtix: both", func() error {
		tk, err := a.Get("rp-2")
		if err != nil {
			return err
		}
		tk.ID, tk.Created = "rp-9", tk.Created.Add(time.Second)
		if err := a.Put(tk); err != nil {
			return err
		}
		return a.Delete("rp-2")
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Deleted("rp-2"); !ok {
		t.Fatal("not seen as deleted")
	}
}

// Files of the branch other than tickets go through the merge: added, changed and removed
// here, unless the other clone changed them too.
func TestMergeRenamesKeepsOtherFiles(t *testing.T) {
	a, b, inA, inB := three(t)
	write := func(s *Store, name, text string) {
		t.Helper()
		if err := s.Mutate("gtix: "+name, func() error {
			if text == "" {
				return os.Remove(filepath.Join(s.Root, name))
			}
			return os.WriteFile(filepath.Join(s.Root, name), []byte(text), 0o644)
		}); err != nil {
			t.Fatal(err)
		}
	}
	inA()
	write(a, "gone.txt", "x")
	write(a, "both.txt", "x")
	mustSync(t, a)
	inB()
	mustSync(t, b)
	write(b, "gone.txt", "")
	write(b, "both.txt", "b")
	write(b, "a *new.txt", "b")
	note(t, b, "rp-1", "mine")
	inA()
	renameIn(t, a, "rp-1", "q")
	write(a, "both.txt", "a")
	mustSync(t, a)
	inB()
	mustSync(t, b)
	for name, want := range map[string]string{"gone.txt": "", "both.txt": "a", "a *new.txt": "b"} {
		if got, _ := os.ReadFile(filepath.Join(b.Root, name)); string(got) != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if st, _ := git(b.Root, "status", "--porcelain"); st != "" || !hasEntry(t, b, "q", "mine") {
		t.Fatalf("status %q", st)
	}
}

// What gtix keeps of the ids of the history is right after commits it knew were replaced, is
// extended by later ones, and a damaged file is not believed.
func TestHistoryKeptFollowsTheHistory(t *testing.T) {
	a, _, inA, _ := three(t)
	inA()
	del := func(id string) {
		t.Helper()
		if err := a.Mutate("gtix: delete "+id, func() error { return a.Delete(id) }); err != nil {
			t.Fatal(err)
		}
	}
	del("rp-2")
	first, ok := a.Deleted("rp-2")
	if !ok {
		t.Fatal("rp-2 not deleted")
	}
	run(t, a.Root, "git", "commit", "-q", "--amend", "-m", "another commit") // as a rebase does
	if d, ok := a.Deleted("rp-2"); !ok || d.Commit == first.Commit || d.Subject != "another commit" {
		t.Fatalf("after a rewrite: %v %+v", ok, d)
	}
	del("rp-3")
	if d, ok := a.Deleted("rp-3"); !ok || d.Subject != "gtix: delete rp-3" {
		t.Fatalf("%v %+v", ok, d)
	}
	path := filepath.Join(a.adminDir(), historyFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "junk", string(data[:len(data)/2])} {
		if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		historyCache.root = ""
		if _, ok := a.Deleted("rp-2"); !ok {
			t.Fatalf("believed %q", bad)
		}
	}
	used, err := a.everUsed()
	if err != nil || !used["rp-1"] || !used["rp-2"] || !used["rp-3"] {
		t.Fatalf("%v %v", used, err)
	}
}

// A GTIX_DIR checkout of the ticket branch follows renames too, and is put back after a crash
// there.
func TestSyncInAGtixDirFollowsRenames(t *testing.T) {
	a, b, inA, inB := three(t)
	inA()
	renameIn(t, a, "rp-1", "q")
	mustSync(t, a)
	inB()
	d := &Store{Root: b.Root, Git: true, Branch: b.Branch}
	note(t, d, "rp-1", "from the directory")
	head := revParse(d.Root, "rev-parse", "HEAD")
	var fold []byte
	afterSquashReset = func() { fold, _ = os.ReadFile(d.foldPath()); panic("killed") }
	t.Cleanup(func() { afterSquashReset = func() {} })
	func() {
		defer func() { _ = recover() }()
		_, _ = d.Sync()
	}()
	afterSquashReset = func() {}
	if err := os.WriteFile(d.foldPath(), fold, 0o644); err != nil || len(fold) == 0 {
		t.Fatalf("no marker: %v", err)
	}
	if err := d.Mutate("next", func() error { return nil }); err != nil || revParse(d.Root, "rev-parse", "HEAD") != head {
		t.Fatalf("not put back: %v", err)
	}
	mustSync(t, d)
	if x := born(t, d, "rp-1"); x.ID != "q" || !hasEntry(t, d, "q", "from the directory") {
		t.Fatalf("%+v", x)
	}
}

// The user's git configuration does not hide renames.
func TestRenamesUnderGitDiffSettings(t *testing.T) {
	a, b, inA, inB := three(t)
	for _, kv := range [][2]string{{"diff.noprefix", "true"}, {"diff.mnemonicPrefix", "true"}, {"diff.external", "false"}, {"color.ui", "always"}} {
		run(t, a.Root, "git", "config", "--global", kv[0], kv[1])
	}
	inA()
	renameIn(t, a, "rp-1", "q")
	mustSync(t, a)
	if id, err := a.Resolve("rp-1"); err != nil || id != "q" {
		t.Fatalf("%s %v", id, err)
	}
	inB()
	note(t, b, "rp-1", "mine")
	mustSync(t, b)
	if x := born(t, b, "rp-1"); x.ID != "q" || !hasEntry(t, b, "q", "mine") {
		t.Fatalf("%+v", x)
	}
}

// A file of the branch both clones changed is merged, as a rebase does; where the changes
// clash origin's stays, and gtix says so.
func TestMergeRenamesMergesOtherFiles(t *testing.T) {
	a, b, inA, inB := three(t)
	write := func(s *Store, name string, line int) {
		t.Helper()
		if err := s.Mutate("gtix: "+name, func() error {
			lines := strings.Split(strings.Repeat("line\n", 20), "\n")
			if line > 0 {
				lines[line] = "changed in " + filepath.Base(filepath.Dir(filepath.Dir(s.Root)))
			}
			return os.WriteFile(filepath.Join(s.Root, name), []byte(strings.Join(lines, "\n")), 0o644)
		}); err != nil {
			t.Fatal(err)
		}
	}
	inA()
	write(a, "notes", 0)
	write(a, "clash", 0)
	mustSync(t, a)
	inB()
	mustSync(t, b)
	write(b, "notes", 18)
	write(b, "clash", 5)
	note(t, b, "rp-1", "mine")
	inA()
	renameIn(t, a, "rp-1", "q")
	write(a, "notes", 1)
	write(a, "clash", 5)
	mustSync(t, a)
	inB()
	var said []string
	prev := SetNotify(func(m string) { said = append(said, m) })
	t.Cleanup(func() { SetNotify(prev) })
	mustSync(t, b)
	notes, _ := os.ReadFile(filepath.Join(b.Root, "notes"))
	clash, _ := os.ReadFile(filepath.Join(b.Root, "clash"))
	theirs, _ := os.ReadFile(filepath.Join(a.Root, "clash"))
	if strings.Count(string(notes), "changed in") != 2 || string(clash) != string(theirs) {
		t.Fatalf("notes:\n%s\nclash:\n%s", notes, clash)
	}
	if !slices.ContainsFunc(said, func(m string) bool { return strings.Contains(m, "clash") }) || slices.ContainsFunc(said, func(m string) bool { return strings.Contains(m, "notes") }) {
		t.Fatalf("said %q", said)
	}
}

// A ticket restored under a new id, its own taken meanwhile, is still that ticket.
func TestSyncFollowsARestoreUnderANewID(t *testing.T) {
	for _, last := range []string{"back", "final"} { // renamed once more, or not
		t.Run(last, func(t *testing.T) { restoredUnderANewID(t, last) })
	}
}

func restoredUnderANewID(t *testing.T, last string) {
	a, b, inA, inB := three(t)
	inA()
	if err := a.Mutate("gtix: delete rp-1", func() error { return a.Delete("rp-1") }); err != nil {
		t.Fatal(err)
	}
	renameIn(t, a, "rp-2", "rp-1")
	if err := a.Mutate("gtix: restore", func() error {
		if _, err := a.RestoreAs("rp-1", "back"); err != nil {
			return err
		}
		return a.Append(ticket.Entry{TS: time.Now().UTC(), Ticket: "back", Actor: "a", Kind: ticket.KindUpdate, Msg: RestoredAs("back", "rp-1") + ": deleted in 1234567 by a"})
	}); err != nil {
		t.Fatal(err)
	}
	if last != "back" {
		renameIn(t, a, "back", last)
	}
	mustSync(t, a)
	inB()
	note(t, b, "rp-1", "mine")
	mustSync(t, b)
	ids, _ := b.IDs()
	if x := born(t, b, "rp-1"); x.ID != last || !hasEntry(t, b, last, "mine") || len(ids) != 3 {
		t.Fatalf("%+v", x)
	}
}

// After a crash in a GTIX_DIR store its owner's edits made since are not thrown away.
func TestRecoverInAGtixDirKeepsTheOwnersEdits(t *testing.T) {
	a, _, inA, _ := three(t)
	inA()
	d := &Store{Root: a.Root, Git: true, Branch: a.Branch}
	head := revParse(d.Root, "rev-parse", "HEAD")
	if err := os.WriteFile(d.foldPath(), []byte(head+" "+head+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(d.Root, "mine.txt")
	if err := os.WriteFile(mine, []byte("edits"), 0o644); err != nil {
		t.Fatal(err)
	}
	readme := filepath.Join(d.Root, FormatFile)
	was, _ := os.ReadFile(readme)
	if err := os.WriteFile(readme, append(was, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	err := d.Mutate("next", func() error { return nil })
	if now, _ := os.ReadFile(readme); err == nil || !strings.Contains(err.Error(), "reset --hard "+head) || len(now) != len(was)+1 {
		t.Fatalf("%v", err)
	}
	if err := os.WriteFile(readme, was, 0o644); err != nil {
		t.Fatal(err)
	}
	// a ticket edited since, and one made by hand, are put aside
	edited, _ := os.ReadFile(d.path("rp-1", ".md"))
	for id, text := range map[string]string{"rp-1": string(edited) + "\nowner's words\n", "rp-9": "by hand", "rp-2": "---\n", "rp-3": ""} { // and shortened or emptied
		if err := os.WriteFile(d.path(id, ".md"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Mutate("next", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if x, _ := os.ReadFile(mine); string(x) != "edits" {
		t.Fatal("an untracked file of the owner's is gone")
	}
	for id, text := range map[string]string{"rp-1": "owner's words", "rp-9": "by hand", "rp-2": "---\n", "rp-3": ""} {
		found, _ := filepath.Glob(filepath.Join(d.adminDir(), savedDir, "*", "tickets", id+".md"))
		if len(found) != 1 {
			t.Fatalf("%s saved: %v", id, found)
		}
		if x, _ := os.ReadFile(found[0]); !strings.Contains(string(x), text) {
			t.Fatalf("%s saved as %q", id, x)
		}
	}
}

// A reference one clone took away from a ticket the other renamed stays away, a ticket deleted
// in one while the other's rename only rewrote its reference stays deleted, and so whichever
// clone syncs first.
func TestSyncKeepsAReferenceTakenFromARenamedTicket(t *testing.T) {
	for _, to := range []string{"", "rp-3"} {
		for _, renamerFirst := range []bool{true, false} {
			t.Run(fmt.Sprintf("to %q, renamer first %v", to, renamerFirst), func(t *testing.T) {
				a, b, inA, inB := three(t)
				inA()
				change(t, a, "rp-2", func(x *ticket.Ticket) { x.Parent = "rp-1" })
				now := time.Now().UTC().Add(-time.Hour)
				put(t, a, &ticket.Ticket{ID: "rp-4", Title: "four", Status: ticket.Open, Type: "task", Parent: "rp-1", Created: now, Updated: now}, ticket.Entry{TS: now, Ticket: "rp-4", Actor: "a", Kind: ticket.KindCreate})
				mustSync(t, a)
				inB()
				mustSync(t, b)
				change(t, b, "rp-2", func(x *ticket.Ticket) { x.Parent = to })
				if err := b.Mutate("gtix: delete rp-4", func() error { return b.Delete("rp-4") }); err != nil {
					t.Fatal(err)
				}
				inA()
				renameIn(t, a, "rp-1", "q")
				first, second := func() { inA(); mustSync(t, a) }, func() { inB(); mustSync(t, b) }
				if !renamerFirst {
					first, second = second, first
				}
				first()
				second()
				first()
				sameTree(t, a, b)
				if p := born(t, a, "rp-2").Parent; p != to || a.Exists("rp-4") {
					t.Fatalf("parent %q, want %q; rp-4 there: %v", p, to, a.Exists("rp-4"))
				}
			})
		}
	}
}

// A file of the branch deleted on one side and changed on the other stays, as in a rebase.
func TestMergeRenamesKeepsAFileOneSideDeleted(t *testing.T) {
	a, b, inA, inB := three(t)
	do := func(s *Store, name string, fn func(string) error) {
		t.Helper()
		if err := s.Mutate("gtix: "+name, func() error { return fn(filepath.Join(s.Root, name)) }); err != nil {
			t.Fatal(err)
		}
	}
	text := func(x string) func(string) error {
		return func(p string) error { return os.WriteFile(p, []byte(x), 0o644) }
	}
	inA()
	do(a, "x", text("1\n"))
	do(a, "y", text("1\n"))
	mustSync(t, a)
	inB()
	mustSync(t, b)
	do(b, "x", text("b\n"))
	do(b, "y", os.Remove)
	note(t, b, "rp-1", "mine")
	inA()
	renameIn(t, a, "rp-1", "q")
	do(a, "x", os.Remove)
	do(a, "y", text("a\n"))
	mustSync(t, a)
	inB()
	mustSync(t, b)
	x, _ := os.ReadFile(filepath.Join(b.Root, "x"))
	y, _ := os.ReadFile(filepath.Join(b.Root, "y"))
	if string(x) != "b\n" || string(y) != "a\n" {
		t.Fatalf("x %q, y %q", x, y)
	}
}

// The locks a killed fetch or rebase leaves do not stop every later sync.
func TestStaleLocksOfASyncAreRemoved(t *testing.T) {
	a, _, inA, _ := three(t)
	inA()
	locks := []string{filepath.Join(a.refsDir(), "refs", "remotes", a.trackRef()+".lock"), filepath.Join(a.adminDir(), "CHERRY_PICK_HEAD.lock")}
	old := time.Now().Add(-time.Hour)
	for _, lock := range locks {
		if err := errors.Join(os.WriteFile(lock, nil, 0o644), os.Chtimes(lock, old, old)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(a.adminDir(), busyFile), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustSync(t, a)
	for _, lock := range locks {
		if _, err := os.Stat(lock); err == nil {
			t.Fatal("the lock stayed: " + lock)
		}
	}
}

// A ticket without a log (an import) deleted in one clone and logged on in the other stays,
// file and log, whoever syncs first, as one that had a log does.
func TestSyncKeepsATicketWithoutALogLoggedOnAndDeleted(t *testing.T) {
	for _, deleterFirst := range []bool{true, false} {
		for _, squash := range []string{"true", "false"} {
			t.Run(fmt.Sprintf("deleter first %v, squash %s", deleterFirst, squash), func(t *testing.T) {
				a, b, inA, inB := three(t)
				inA()
				now := time.Now().UTC().Truncate(time.Second)
				if err := a.Mutate("import", func() error {
					for _, id := range []string{"rp-8", "rp-9"} {
						if err := a.Put(&ticket.Ticket{ID: id, Title: id, Status: ticket.Open, Type: "task", Created: now, Updated: now}); err != nil {
							return err
						}
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				mustSync(t, a)
				inB()
				mustSync(t, b)
				for _, s := range []*Store{a, b} {
					if _, err := git(s.Root, "config", "gtix.squash", squash); err != nil {
						t.Fatal(err)
					}
				}
				note(t, b, "rp-8", "first entry")
				note(t, b, "rp-2", "other work")
				inA()
				if err := a.Mutate("gtix: delete", func() error { return errors.Join(a.Delete("rp-8"), a.Delete("rp-9")) }); err != nil {
					t.Fatal(err)
				}
				note(t, a, "rp-3", "other work")
				first, second := func() SyncResult { inA(); return mustSync(t, a) }, func() SyncResult { inB(); return mustSync(t, b) }
				if !deleterFirst {
					first, second = second, first
				}
				first()
				if res := second(); len(res.Kept) != 1 || !strings.HasPrefix(res.Kept[0], "rp-8 was deleted") {
					t.Fatalf("kept %v", res.Kept)
				}
				first()
				sameTree(t, a, b)
				log, _ := os.ReadFile(filepath.Join(a.Root, "tickets", "rp-8.jsonl"))
				if !a.Exists("rp-8") || !strings.Contains(string(log), "first entry") || a.Exists("rp-9") {
					t.Fatalf("rp-8 there: %v, its log %q; rp-9 there: %v", a.Exists("rp-8"), log, a.Exists("rp-9"))
				}
			})
		}
	}
}

func plain(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular()
}

// The mode of a branch's file comes along in a merge, and a file may take a directory's place.
func TestMergeRenamesKeepsModesOfOtherFiles(t *testing.T) {
	a, b, inA, inB := three(t)
	inA()
	if err := a.Mutate("gtix: files", func() error {
		return errors.Join(os.Mkdir(filepath.Join(a.Root, "d"), 0o755), os.WriteFile(filepath.Join(a.Root, "d", "x"), []byte("x\n"), 0o644), os.WriteFile(filepath.Join(a.Root, "tool"), []byte("1\n2\n3\n4\n5\n"), 0o644))
	}); err != nil {
		t.Fatal(err)
	}
	mustSync(t, a)
	inB()
	mustSync(t, b)
	if err := b.Mutate("gtix: mine", func() error {
		return errors.Join(os.WriteFile(filepath.Join(b.Root, "script.sh"), []byte("s\n"), 0o755), os.Symlink("tool", filepath.Join(b.Root, "link")),
			os.Chmod(filepath.Join(b.Root, "tool"), 0o755), os.RemoveAll(filepath.Join(b.Root, "d")), os.WriteFile(filepath.Join(b.Root, "d"), []byte("file\n"), 0o644),
			os.WriteFile(filepath.Join(b.Root, ":odd"), []byte("name\n"), 0o644), os.WriteFile(filepath.Join(b.Root, ":(glob)x"), []byte("name\n"), 0o644))
	}); err != nil {
		t.Fatal(err)
	}
	want, _ := git(b.Root, "--literal-pathspecs", "ls-tree", "HEAD", "script.sh", "link", "d", ":odd", ":(glob)x")
	note(t, b, "rp-1", "mine")
	inA()
	if err := a.Mutate("gtix: tool", func() error { return os.WriteFile(filepath.Join(a.Root, "tool"), []byte("1\n2\n3\n4\nfive\n"), 0o644) }); err != nil {
		t.Fatal(err)
	}
	renameIn(t, a, "rp-1", "q")
	mustSync(t, a)
	inB()
	mustSync(t, b)
	got, _ := git(b.Root, "--literal-pathspecs", "ls-tree", "HEAD", "script.sh", "link", "d", ":odd", ":(glob)x")
	tool, _ := git(b.Root, "ls-tree", "HEAD", "tool")
	text, _ := git(b.Root, "show", "HEAD:tool")
	if got != want || strings.Count(got, "\n") != 5 || !plain(filepath.Join(b.Root, "link")) || !strings.HasPrefix(tool, "100755") || !strings.Contains(text, "five") {
		t.Fatalf("got\n%swant\n%stool %s%s", got, want, tool, text)
	}
}

// Shortened ids need format 2: a sync with a clone that wrote the format of a store without a
// marker keeps it, merged ticket by ticket or rebased.
func TestSyncNeverLowersTheFormat(t *testing.T) {
	for _, shorten := range []bool{true, false} {
		t.Run(fmt.Sprintf("tickets renamed %v", shorten), func(t *testing.T) {
			a, b, inA, inB := three(t)
			inA()
			if shorten {
				addTicket(t, a, "gt-aaaa111111", "long")
			}
			if err := os.Remove(filepath.Join(a.Root, FormatFile)); err != nil {
				t.Fatal(err)
			}
			if _, err := git(a.Root, "add", "-A"); err != nil {
				t.Fatal(err)
			}
			if _, err := git(a.Root, "commit", "-q", "-m", "before markers"); err != nil {
				t.Fatal(err)
			}
			if _, err := git(a.Root, "push", "-q", "origin", "HEAD"); err != nil {
				t.Fatal(err)
			}
			inB()
			if _, err := git(b.Root, "pull", "-q", "--ff-only", "origin", b.branch()); err != nil {
				t.Fatal(err)
			}
			if _, err := b.ShortenIDs("x", func(o, n string) ticket.Entry {
				return ticket.Entry{TS: time.Now().UTC(), Ticket: n, Actor: "b", Kind: ticket.KindUpdate, Msg: "renamed from " + o}
			}); err != nil {
				t.Fatal(err)
			}
			inA()
			if shorten {
				note(t, a, "gt-aaaa111111", "work")
			}
			note(t, a, "rp-1", "work")
			mustSync(t, a)
			inB()
			mustSync(t, b)
			if v, err := b.format(); err != nil || v != ShortFormat || !b.ShortIDs() {
				t.Fatalf("format %d %v, short ids %v", v, err, b.ShortIDs())
			}
		})
	}
}

// A new short id does not start with an old one of a few digits either, unless nothing is left.
func TestNewShortIDsAndOldOnesOfFewDigits(t *testing.T) {
	s, _, _ := one(t)
	if err := s.SetShortIDs(true); err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{"gt-a": true}
	if !s.usedBefore("gt-a299", used, 1) || s.usedBefore("gt-b299", used, 1) || s.usedBefore("gt-a299", used, 4) {
		t.Fatal("gt-a")
	}
	if err := s.Mutate("old ids", func() error {
		for i := range 16 {
			if err := s.Append(ticket.Entry{TS: time.Now().UTC(), Ticket: "rp-1", Actor: "a", Kind: ticket.KindUpdate, Msg: fmt.Sprintf("renamed from rp-%x", i)}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if id, err := s.NewID(); err != nil {
		t.Fatal(id, err)
	}
}

// A ticket renamed in two clones keeps its first id whichever clock is behind.
func TestOriginSurvivesClocksThatDiffer(t *testing.T) {
	a, b, inA, inB := three(t)
	inA()
	renameIn(t, a, "rp-1", "aa-1")
	mustSync(t, a)
	inB()
	mustSync(t, b)
	if err := b.Mutate("gtix: rename", func() error {
		if err := b.RenameTicket("aa-1", "bb-1"); err != nil {
			return err
		}
		return b.Append(ticket.Entry{TS: time.Now().UTC().Add(-time.Hour), Ticket: "bb-1", Actor: "b", Kind: ticket.KindUpdate, Msg: "renamed from aa-1"})
	}); err != nil {
		t.Fatal(err)
	}
	inA()
	note(t, a, "aa-1", "work")
	mustSync(t, a)
	inB()
	mustSync(t, b)
	if x, err := b.Get("bb-1"); err != nil || x.Origin != "rp-1" || !hasEntry(t, b, "bb-1", "work") {
		t.Fatalf("%+v %v", x, err)
	}
	for _, id := range []string{"rp-1", "aa-1"} {
		if d, ok := b.Deleted(id); ok {
			t.Fatalf("%s taken for deleted: %+v", id, d)
		}
	}
}

// Two tickets of one import, alike but for their ids: one restored under a new id and the
// other deleted are not one renamed, to gtix or to git.
func TestSyncTellsTicketsOfAnImportApart(t *testing.T) {
	a, b, inA, inB := three(t)
	inA()
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	body := strings.Repeat("the same words\n", 20)
	if err := a.Mutate("gtix: import", func() error {
		return errors.Join(a.Put(&ticket.Ticket{ID: "i-1", Title: "same", Description: body + "one", Status: ticket.Open, Type: "task", Created: at, Updated: at}),
			a.Put(&ticket.Ticket{ID: "i-2", Title: "same", Description: body + "two", Status: ticket.Open, Type: "task", Created: at, Updated: at}))
	}); err != nil {
		t.Fatal(err)
	}
	mustSync(t, a)
	renameIn(t, a, "i-1", "xx-1")
	remove(t, a, "xx-1")
	renameIn(t, a, "i-2", "xx-1")
	mustSync(t, a)
	inB()
	mustSync(t, b)
	inA()
	if err := a.Mutate("gtix: restore", func() error {
		if _, err := a.RestoreAs("i-1", "yy-1"); err != nil {
			return err
		}
		return a.Append(ticket.Entry{TS: at, Ticket: "yy-1", Actor: "a", Kind: ticket.KindUpdate, Msg: RestoredAs("yy-1", "xx-1")})
	}); err != nil {
		t.Fatal(err)
	}
	remove(t, a, "xx-1")
	mustSync(t, a)
	inB()
	change(t, b, "xx-1", func(x *ticket.Ticket) { x.Title = "two edited" })
	mustSync(t, b)
	for id, want := range map[string]string{"yy-1": "one", "xx-1": "two"} {
		if x, err := b.Get(id); err != nil || !strings.HasSuffix(x.Description, want) {
			t.Fatalf("%s: %+v %v", id, x, err)
		}
	}
}

// A ticket edited here whose id another one of its import has upstream now is not that one.
func TestSyncKeepsATicketWhoseIDItsTwinTook(t *testing.T) {
	a, b, inA, inB := three(t)
	inA()
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour) // not that of rp-1
	if err := a.Mutate("gtix: import", func() error {
		return errors.Join(a.Put(&ticket.Ticket{ID: "i-1", Title: "one", Status: ticket.Open, Type: "task", Created: at, Updated: at}),
			a.Put(&ticket.Ticket{ID: "i-2", Title: "two", Status: ticket.Open, Type: "task", Created: at, Updated: at}))
	}); err != nil {
		t.Fatal(err)
	}
	mustSync(t, a)
	inB()
	mustSync(t, b)
	inA()
	remove(t, a, "i-2")
	renameIn(t, a, "i-1", "i-2")
	mustSync(t, a)
	inB()
	change(t, b, "i-2", func(x *ticket.Ticket) { x.Title = "two edited" })
	mustSync(t, b)
	var titles []string
	ids, _ := b.IDs()
	for _, id := range ids {
		if x, err := b.Get(id); err == nil && x.Created.Equal(at) {
			titles = append(titles, x.Title)
		}
	}
	slices.Sort(titles)
	if !slices.Equal(titles, []string{"one", "two edited"}) {
		t.Fatalf("%q", titles)
	}
}
