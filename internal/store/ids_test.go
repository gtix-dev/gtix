package store

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

func TestShortDigits(t *testing.T) {
	for n, want := range map[int]int{0: 4, 654: 4, 655: 5, 10484: 5, 10485: 6, 167771: 6, 167772: 7} {
		if got := ShortDigits(n); got != want {
			t.Errorf("ShortDigits(%d) = %d, want %d", n, got, want)
		}
	}
}

// fixRand makes the next new ids from the given hex, one after the other.
func fixRand(t *testing.T, hexes ...string) {
	t.Helper()
	prev := randRead
	t.Cleanup(func() { randRead = prev })
	randRead = func(b []byte) (int, error) {
		h := hexes[0]
		if len(hexes) > 1 {
			hexes = hexes[1:]
		}
		for i := range b {
			var v byte
			for _, c := range h[2*i : 2*i+2] {
				v = v*16 + byte(strings.IndexRune("0123456789abcdef", c))
			}
			b[i] = v
		}
		return len(b), nil
	}
}

// Off, new ids are as before: as long as most of the store's of 6 digits or more, else 10,
// with their prefix; a store of short ids only (switched off again) keeps its prefix.
func TestNewIDsWithShortIDsOff(t *testing.T) {
	s, _, _ := one(t)
	for _, id := range []string{"ab-12345678", "ab-87654321", "cd-1234"} {
		addTicket(t, s, id, id)
	}
	if p, d := s.IDShape(); p != "ab" || d != 8 {
		t.Fatalf("shape %s %d", p, d)
	}
	s2, _, _ := one(t)
	for _, id := range []string{"cd-1234", "cd-abcd", "ef-12345"} {
		addTicket(t, s2, id, id)
	}
	if p, d := s2.IDShape(); p != "cd" || d != 10 {
		t.Fatalf("shape of short ids, off: %s %d", p, d)
	}
}

// On, new ids get ShortDigits digits; an id the history has had (deleted, renamed) is not
// made again; the switch reaches the other clones by sync.
func TestShortIDsSwitch(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	t.Chdir(dirA)
	addTicket(t, a, "gt-1111222233", "long")
	if err := a.Mutate("gtix: short ids", func() error { return a.SetShortIDs(true) }); err != nil {
		t.Fatal(err)
	}
	if !a.ShortIDs() {
		t.Fatal("not on")
	}
	if p, d := a.IDShape(); p != "gt" || d != 4 {
		t.Fatalf("shape %s %d", p, d)
	}
	addTicket(t, a, "gt-dead", "gone")
	if err := a.Mutate("gtix: delete", func() error { return a.Delete("gt-dead") }); err != nil {
		t.Fatal(err)
	}
	fixRand(t, "dead", "beef")
	if id, err := a.NewID(); err != nil || id != "gt-beef" {
		t.Fatalf("new id %s %v: a deleted one's id made again?", id, err)
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if !b.ShortIDs() {
		t.Fatal("the switch did not reach the other clone")
	}
	if err := b.Mutate("gtix: long ids", func() error { return b.SetShortIDs(false) }); err != nil {
		t.Fatal(err)
	}
	if b.ShortIDs() {
		t.Fatal("not off")
	}
	fixRand(t, "dead00000000")
	if id, _ := b.NewID(); id != "gt-dead000000" {
		t.Fatalf("off: %s", id)
	}
}

func shorten(t *testing.T, s *Store) map[string]string {
	t.Helper()
	plan, err := s.ShortenIDs("tester", func(old, new string) ticket.Entry {
		return ticket.Entry{TS: time.Now().UTC(), Ticket: new, Actor: "tester", Kind: ticket.KindUpdate, Msg: "renamed from " + old}
	})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// The plan cuts to the fewest digits at which no two tickets, nor a ticket and an id the
// history has had, are one; other ids stay.
func TestShortPlan(t *testing.T) {
	s, _, _ := one(t) // rp-1 stays: not hex enough
	for _, id := range []string{"gt-abcd1111", "gt-abcd2222", "gt-12345678", "gt-ABCDEF12", "gt-1234"} {
		addTicket(t, s, id, id)
	}
	if err := s.Mutate("gtix: delete", func() error { return s.Delete("gt-1234") }); err != nil {
		t.Fatal(err)
	}
	plan, n, err := s.ShortPlan()
	want := map[string]string{"gt-abcd1111": "gt-abcd1", "gt-abcd2222": "gt-abcd2", "gt-12345678": "gt-12345"}
	if err != nil || n != 5 || !maps.Equal(plan, want) {
		t.Fatalf("plan %v (%d), want %v: %v", plan, n, want, err)
	}
	s3, _, _ := one(t) // the 4 digits a deleted ticket had
	addTicket(t, s3, "gt-12345678", "live")
	addTicket(t, s3, "gt-1234", "gone")
	if err := s3.Mutate("gtix: delete", func() error { return s3.Delete("gt-1234") }); err != nil {
		t.Fatal(err)
	}
	if plan, _, _ := s3.ShortPlan(); plan["gt-12345678"] != "gt-12345" {
		t.Fatalf("a deleted ticket's id made again: %v", plan)
	}
	s2, _, _ := one(t) // two tickets alike in their first 4 digits, nothing in the history
	for _, id := range []string{"gt-abcd1111", "gt-abcd2222"} {
		addTicket(t, s2, id, id)
	}
	if _, n, _ := s2.ShortPlan(); n != 5 {
		t.Fatalf("two tickets made one: %d digits", n)
	}
}

// Shortening renames in one commit: references follow, each ticket logs its old id (which
// keeps resolving), the switch is on and the format is the one older gtix refuse.
func TestShortenIDs(t *testing.T) {
	s, _, _ := one(t)
	for _, id := range []string{"gt-aaaa111111", "gt-bbbb222222"} {
		addTicket(t, s, id, id)
	}
	child, _ := s.Get("gt-bbbb222222")
	child.Parent, child.Deps = "gt-aaaa111111", []string{"gt-aaaa111111", "rp-1"}
	if err := s.Mutate("refs", func() error { return s.Put(child) }); err != nil {
		t.Fatal(err)
	}
	before := revParse(s.Root, "rev-parse", "HEAD")
	plan := shorten(t, s)
	if len(plan) != 2 || plan["gt-aaaa111111"] != "gt-aaaa" {
		t.Fatalf("plan %v", plan)
	}
	if got := revParse(s.Root, "rev-parse", "HEAD~1"); got != before {
		t.Fatal("not one commit")
	}
	c, err := s.Get("gt-bbbb")
	if err != nil || c.Parent != "gt-aaaa" || !slices.Equal(c.Deps, []string{"gt-aaaa", "rp-1"}) {
		t.Fatalf("refs %v %v", c, err)
	}
	if id, err := s.Resolve("gt-aaaa111111"); err != nil || id != "gt-aaaa" || !hasEntry(t, s, "gt-aaaa", "renamed from gt-aaaa111111") {
		t.Fatalf("old id: %s %v", id, err)
	}
	if v, _ := s.format(); v != ShortFormat || !s.ShortIDs() {
		t.Fatalf("format %d, short %v", v, s.ShortIDs())
	}
	if st, _ := git(s.Root, "status", "--porcelain"); st != "" {
		t.Fatalf("left uncommitted:\n%s", st)
	}
}

// A failure before the commit, or gtix killed there, leaves the store as it was.
func TestShortenIDsFailsOrDiesWhole(t *testing.T) {
	s, _, _ := one(t)
	addTicket(t, s, "gt-aaaa111111", "a")
	t.Setenv(DeferEnv, "1") // a change waiting for its commit: committed first, kept
	logOnly(t, s, &ticket.Ticket{ID: "gt-aaaa111111"})
	t.Setenv(DeferEnv, "")
	if _, err := s.ShortenIDs("x", func(o, n string) ticket.Entry {
		return ticket.Entry{Ticket: n, Kind: ticket.KindUpdate, Msg: "renamed from " + o}
	}); err != nil {
		t.Fatal(err)
	}
	if !hasEntry(t, s, "gt-aaaa", "the change") || len(s.Pending()) != 0 {
		t.Fatal("the waiting change was lost")
	}
	if msg, _ := git(s.Root, "log", "-1", "--format=%s", "HEAD~1"); !strings.Contains(msg, "test log") {
		t.Fatalf("the waiting change was not committed first: %q", msg)
	}
	s, _, notes := one(t)
	addTicket(t, s, "gt-aaaa111111", "a")
	head := revParse(s.Root, "rev-parse", "HEAD")
	asBefore := func(what string) {
		t.Helper()
		ids, _ := s.IDs()
		st, _ := git(s.Root, "status", "--porcelain", "--ignored", "--", ".", ":!.lock")
		if got := revParse(s.Root, "rev-parse", "HEAD"); got != head || !slices.Equal(ids, []string{"gt-aaaa111111", "rp-1"}) || st != "" || s.ShortIDs() {
			t.Fatalf("%s: head %s, ids %v, status %q", what, got, ids, st)
		}
	}
	prev := beforeShortCommit
	t.Cleanup(func() { beforeShortCommit = prev })
	beforeShortCommit = func() error { return errors.New("boom") }
	if _, err := s.ShortenIDs("x", func(o, n string) ticket.Entry {
		return ticket.Entry{Ticket: n, Kind: ticket.KindUpdate, Msg: "renamed from " + o}
	}); err == nil {
		t.Fatal("no error")
	}
	asBefore("failed")
	var marker []byte
	beforeShortCommit = func() error { marker, _ = os.ReadFile(s.foldPath()); panic("killed") }
	func() {
		defer func() { _ = recover() }()
		_, _ = s.ShortenIDs("x", func(o, n string) ticket.Entry {
			return ticket.Entry{Ticket: n, Kind: ticket.KindUpdate, Msg: "renamed from " + o}
		})
	}()
	beforeShortCommit = prev
	// what a kill leaves: the markers, which the panic's deferred clean-up took away
	if err := os.WriteFile(s.foldPath(), marker, 0o644); err != nil || len(marker) == 0 {
		t.Fatalf("no marker: %v", err)
	}
	if err := os.WriteFile(filepath.Join(s.adminDir(), busyFile), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Mutate("next", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	asBefore("killed")
	if !slices.ContainsFunc(*notes, func(m string) bool { return strings.Contains(m, "put the store back") }) {
		t.Fatalf("not said: %q", *notes)
	}
}

// Shortened in one clone: the other gets the switch, the format and the new ids by sync, its
// local work on a ticket follows; shortened in both before they synced: one ticket each.
func TestShortenIDsInTwoClones(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprint("both ", both), func(t *testing.T) {
			a, b, dirA, dirB, _ := twoClones(t)
			t.Chdir(dirA)
			addTicket(t, a, "gt-aaaa111111", "a")
			addTicket(t, a, "gt-bbbb222222", "b")
			if _, err := a.Sync(); err != nil {
				t.Fatal(err)
			}
			t.Chdir(dirB)
			if _, err := b.Sync(); err != nil {
				t.Fatal(err)
			}
			logOnly(t, b, &ticket.Ticket{ID: "gt-aaaa111111"})
			if both {
				shorten(t, b)
			}
			t.Chdir(dirA)
			shorten(t, a)
			if _, err := a.Sync(); err != nil {
				t.Fatal(err)
			}
			t.Chdir(dirB)
			if _, err := b.Sync(); err != nil {
				t.Fatal(err)
			}
			ids, _ := b.IDs()
			if !slices.Equal(ids, []string{"gt-aaaa", "gt-bbbb", "rp-1"}) || !b.ShortIDs() {
				t.Fatalf("ids %v, short %v", ids, b.ShortIDs())
			}
			if v, _ := b.format(); v != ShortFormat || !hasEntry(t, b, "gt-aaaa", "the change") {
				t.Fatalf("format %d, or the local change lost", v)
			}
		})
	}
}

// gtix killed after the shortening commit, before it took its marker away: the next change
// keeps the commit.
func TestShortenIDsKilledAfterItsCommitIsKept(t *testing.T) {
	s, _, _ := one(t)
	addTicket(t, s, "gt-aaaa111111", "a")
	head := revParse(s.Root, "rev-parse", "HEAD")
	shorten(t, s)
	if err := os.WriteFile(s.foldPath(), []byte(head+" "+head+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.adminDir(), busyFile), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Mutate("next", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if !s.Exists("gt-aaaa") || s.Exists("gt-aaaa111111") || !s.ShortIDs() {
		t.Fatal("the shortening was undone")
	}
	if _, err := os.Stat(s.foldPath()); err == nil {
		t.Fatal("the marker stayed")
	}
}

// A new short id does not start with an id the store has had: given in full, that one must
// keep meaning its own ticket (or none), not the new one.
func TestNewShortIDsDoNotStartWithAnOldOne(t *testing.T) {
	s, _, _ := one(t)
	addTicket(t, s, "gt-abcd", "gone")
	if err := s.Mutate("gtix: delete", func() error { return s.Delete("gt-abcd") }); err != nil {
		t.Fatal(err)
	}
	if err := s.Mutate("gtix: short ids", func() error { return s.SetShortIDs(true) }); err != nil {
		t.Fatal(err)
	}
	prevRand := randRead
	t.Cleanup(func() { randRead = prevRand })
	calls := 0
	randRead = func(b []byte) (int, error) { // 5 digits: gt-abcd7, then gt-beef7
		calls++
		v := []byte{0xab, 0xcd, 0x70}
		if calls > 1 {
			v = []byte{0xbe, 0xef, 0x70}
		}
		copy(b, v)
		return len(b), nil
	}
	prevDigits := shortDigitsFor
	t.Cleanup(func() { shortDigitsFor = prevDigits })
	shortDigitsFor = func(int) int { return 5 }
	if id, err := s.NewID(); err != nil || id != "gt-beef7" {
		t.Fatalf("new id %s %v", id, err)
	}
}

// Renamed here (shortened) while another clone changed the ticket and made a child of it: the
// sync after keeps one ticket, the new id, with the changes of both, and the child points at
// it; nothing is reported kept.
func TestSyncFollowsLocalRenamesOverChangesUpstream(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	t.Chdir(dirA)
	addTicket(t, a, "gt-aaaa111111", "a")
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	logOnly(t, b, &ticket.Ticket{ID: "gt-aaaa111111"})
	now := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
	there, _ := b.Get("gt-aaaa111111")
	there.Title, there.Updated = "changed there", now
	if err := b.Mutate("title", func() error { return b.Put(there) }); err != nil {
		t.Fatal(err)
	}
	put(t, b, &ticket.Ticket{ID: "gt-cccc333333", Title: "child", Status: ticket.Open, Type: "task", Parent: "gt-aaaa111111", Created: now, Updated: now},
		ticket.Entry{TS: now, Ticket: "gt-cccc333333", Actor: "b", Kind: ticket.KindCreate})
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirA)
	shorten(t, a)
	var said []string
	prev := SetNotify(func(m string) { said = append(said, m) })
	t.Cleanup(func() { SetNotify(prev) })
	res, err := a.Sync()
	if err != nil {
		t.Fatal(err)
	}
	ids, _ := a.IDs()
	if !slices.Equal(ids, []string{"gt-aaaa", "gt-cccc333333", "rp-1"}) || len(res.Kept) != 0 {
		t.Fatalf("ids %v, kept %v, said %q", ids, res.Kept, said)
	}
	if !hasEntry(t, a, "gt-aaaa", "the change") || !hasEntry(t, a, "gt-aaaa", "renamed from gt-aaaa111111") {
		t.Fatal("a side's changes lost")
	}
	if raw, _ := os.ReadFile(a.path("gt-aaaa", ".jsonl")); strings.Contains(string(raw), `"ticket":"gt-aaaa111111"`) {
		t.Fatalf("log entries of another id:\n%s", raw)
	}
	if got, _ := a.Get("gt-aaaa"); got.Title != "changed there" {
		t.Fatalf("the newer ticket file lost: %q", got.Title)
	}
	if c, _ := a.Get("gt-cccc333333"); c.Parent != "gt-aaaa" {
		t.Fatalf("the child points at %s", c.Parent)
	}
	if out, _ := git(a.Root, "ls-tree", "--name-only", "origin/gtix", "tickets/"); strings.Contains(out, "gt-aaaa111111") {
		t.Fatalf("pushed:\n%s", out)
	}
}

// A ticket kept under its old id beside its renamed self becomes part of it: the newer ticket
// file under the new id, the log lines the new one lacks.
func TestMergeInto(t *testing.T) {
	s, _, _ := one(t)
	addTicket(t, s, "gt-aaaa", "mine")
	later := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	put(t, s, &ticket.Ticket{ID: "gt-aaaa111111", Title: "theirs, newer", Status: ticket.Open, Type: "task", Created: later, Updated: later},
		ticket.Entry{TS: later, Ticket: "gt-aaaa111111", Actor: "b", Kind: ticket.KindDecision, Msg: "theirs"})
	if err := s.Mutate("merge", func() error { return s.mergeInto("gt-aaaa111111", "gt-aaaa") }); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get("gt-aaaa")
	if err != nil || got.Title != "theirs, newer" || s.Exists("gt-aaaa111111") || !hasEntry(t, s, "gt-aaaa", "theirs") {
		t.Fatalf("merged: %v %v", got, err)
	}
	if log, _ := s.Log("gt-aaaa"); len(log) != 2 || log[1].Ticket != "gt-aaaa" {
		t.Fatalf("log %v", log)
	}
}

// ownID gives a ticket's files its id where git merged another's into them.
func TestOwnID(t *testing.T) {
	s, _, _ := one(t)
	addTicket(t, s, "gt-aaaa", "a")
	md, _ := os.ReadFile(s.path("gt-aaaa", ".md"))
	log, _ := os.ReadFile(s.path("gt-aaaa", ".jsonl"))
	if err := os.WriteFile(s.path("gt-aaaa", ".md"), []byte(strings.Replace(string(md), "id: gt-aaaa", "id: gt-old", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path("gt-aaaa", ".jsonl"), append(log, []byte(`{"ticket":"gt-old","kind":"decision","msg":"theirs"}`+"\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if fixed, err := s.ownID("gt-aaaa"); !fixed || err != nil {
		t.Fatalf("%v %v", fixed, err)
	}
	raw, _ := os.ReadFile(s.path("gt-aaaa", ".jsonl"))
	if _, err := s.Get("gt-aaaa"); err != nil || strings.Contains(string(raw), "gt-old") {
		t.Fatalf("%v\n%s", err, raw)
	}
	if fixed, _ := s.ownID("gt-aaaa"); fixed {
		t.Fatal("fixed what was right")
	}
}

// Renamed here to an id another clone gave its own new ticket meanwhile, while it also changed
// the renamed one: sync moves the local ticket on to a free id and follows it there; the other
// clone's ticket is left alone.
func TestSyncFollowsALocalRenameMovedOnByACollision(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	t.Chdir(dirA)
	addTicket(t, a, "gt-aaaa111111", "a")
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	logOnly(t, b, &ticket.Ticket{ID: "gt-aaaa111111"})
	later := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	put(t, b, &ticket.Ticket{ID: "gt-aaaa", Title: "theirs", Status: ticket.Open, Type: "task", Created: later, Updated: later},
		ticket.Entry{TS: later, Ticket: "gt-aaaa", Actor: "b", Kind: ticket.KindCreate})
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirA)
	renameIn(t, a, "gt-aaaa111111", "gt-aaaa")
	res, err := a.Sync()
	if err != nil || len(res.Renamed) != 1 {
		t.Fatalf("%v: renamed %v", err, res.Renamed)
	}
	moved := strings.TrimPrefix(res.Renamed[0], "gt-aaaa → ")
	theirs, _ := a.Get("gt-aaaa")
	if theirs == nil || theirs.Title != "theirs" || hasEntry(t, a, "gt-aaaa", "the change") {
		t.Fatalf("the other clone's ticket was merged into: %+v", theirs)
	}
	if a.Exists("gt-aaaa111111") || !hasEntry(t, a, moved, "the change") {
		ids, _ := a.IDs()
		t.Fatalf("not followed to %s: %v", moved, ids)
	}
}

// Following the renames made here fails: sync leaves the local commits as they were, not
// rebased, and the next sync follows them.
func TestSyncRetriesAFailedFollow(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	t.Chdir(dirA)
	addTicket(t, a, "gt-aaaa111111", "a")
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	logOnly(t, b, &ticket.Ticket{ID: "gt-aaaa111111"})
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirA)
	shorten(t, a)
	head := revParse(a.Root, "rev-parse", "HEAD")
	prev := beforeFollowLocal
	t.Cleanup(func() { beforeFollowLocal = prev })
	beforeFollowLocal = func() error { return errors.New("boom") }
	if _, err := a.Sync(); err == nil {
		t.Fatal("no error")
	}
	if got := revParse(a.Root, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD %s, want the local commit %s", got, head)
	}
	beforeFollowLocal = prev
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	if ids, _ := a.IDs(); !slices.Equal(ids, []string{"gt-aaaa", "rp-1"}) || !hasEntry(t, a, "gt-aaaa", "the change") {
		t.Fatalf("ids %v", ids)
	}
}
