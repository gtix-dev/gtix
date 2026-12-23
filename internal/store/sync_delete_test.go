package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

// A delete in one clone against a change in another keeps the ticket, whichever side syncs
// first and whether the change was to the ticket or only to its log; the sync says so. A
// delete without a change elsewhere reaches every clone.
func TestSyncDeleteAgainstAnEdit(t *testing.T) {
	for _, c := range []struct {
		name     string
		edit     func(t *testing.T, s *Store, tk *ticket.Ticket) // the change in the other clone
		deleteIn string                                          // "b" deletes, a edits; "a" deletes, b edits
		kept     string                                          // what b's sync says
	}{
		{"edit there", editTicket, "b", "rp-1 was deleted here but changed in another clone: kept"},
		{"log there", logOnly, "b", "rp-1 was deleted here but changed in another clone: kept"},
		{"edit here", editTicket, "a", "rp-1 was deleted in another clone but changed here: kept"},
		{"log here", logOnly, "a", "rp-1 was deleted in another clone but changed here: kept"},
		{"no edit", nil, "b", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, b, dirA, dirB, tk := twoClones(t)
			del := func(s *Store) {
				if err := s.Mutate("gtix: delete rp-1", func() error { return s.Delete("rp-1") }); err != nil {
					t.Fatal(err)
				}
			}
			// a acts and syncs first; then b, whose sync meets a's change
			t.Chdir(dirA)
			if c.deleteIn == "a" {
				del(a)
			} else if c.edit != nil {
				c.edit(t, a, tk)
			}
			if _, err := a.Sync(); err != nil {
				t.Fatal(err)
			}
			t.Chdir(dirB)
			if c.deleteIn == "b" {
				del(b)
			} else {
				c.edit(t, b, tk)
			}
			res, err := b.Sync()
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(res.Kept, "; "); got != c.kept {
				t.Fatalf("kept %q, want %q (%s)", got, c.kept, res)
			}
			t.Chdir(dirA)
			if _, err := a.Sync(); err != nil {
				t.Fatal(err)
			}
			for _, side := range []struct {
				s   *Store
				dir string
			}{{a, dirA}, {b, dirB}} {
				md := filepath.Join(side.s.Root, "tickets", "rp-1.md")
				log := filepath.Join(side.s.Root, "tickets", "rp-1.jsonl")
				_, errMD := os.Stat(md)
				_, errLog := os.Stat(log)
				if c.kept == "" {
					if errMD == nil || errLog == nil {
						t.Fatalf("%s: a delete without an edit must reach every clone", side.dir)
					}
					continue
				}
				if errMD != nil || errLog != nil {
					t.Fatalf("%s: the ticket or its log is gone: %v %v", side.dir, errMD, errLog)
				}
				if l, _ := side.s.Log("rp-1"); !strings.Contains(entriesText(l), "the change") {
					t.Fatalf("%s: the change is lost: %v", side.dir, l)
				}
			}
		})
	}
}

func entriesText(l []ticket.Entry) string {
	var b strings.Builder
	for _, e := range l {
		b.WriteString(e.Msg + "\n")
	}
	return b.String()
}

// editTicket changes the ticket and logs it.
func editTicket(t *testing.T, s *Store, tk *ticket.Ticket) {
	t.Helper()
	x := *tk
	x.Title, x.Updated = "changed", time.Now().UTC().Add(time.Second)
	put(t, s, &x, ticket.Entry{TS: x.Updated, Ticket: x.ID, Actor: "x", Kind: ticket.KindUpdate, Msg: "the change"})
}

// logOnly logs on the ticket without changing it, as gtix log does.
func logOnly(t *testing.T, s *Store, tk *ticket.Ticket) {
	t.Helper()
	if err := s.Mutate("test log", func() error {
		return s.Append(ticket.Entry{TS: time.Now().UTC(), Ticket: tk.ID, Actor: "x", Kind: ticket.KindDecision, Msg: "the change"})
	}); err != nil {
		t.Fatal(err)
	}
}

// The other file of a kept ticket comes from the side that kept it: upstream deleted the log
// and changed the ticket, this clone deleted only the ticket file; the log stays deleted.
func TestSyncKeepsTheOtherFileFromTheSideThatKeptIt(t *testing.T) {
	a, b, dirA, dirB, tk := twoClones(t)
	t.Chdir(dirA)
	x := *tk
	x.Title, x.Updated = "changed", time.Now().UTC().Add(time.Second)
	if err := a.Mutate("change, drop the log", func() error {
		if err := a.Put(&x); err != nil {
			return err
		}
		return os.Remove(filepath.Join(a.Root, "tickets", "rp-1.jsonl"))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	if err := b.Mutate("drop the ticket file", func() error { return os.Remove(filepath.Join(b.Root, "tickets", "rp-1.md")) }); err != nil {
		t.Fatal(err)
	}
	res, err := b.Sync()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(b.Root, "tickets", "rp-1.jsonl")); err == nil {
		t.Fatalf("the log upstream deleted came back (%s)", res)
	}
	if got, _ := b.Get("rp-1"); got == nil || got.Title != "changed" {
		t.Fatalf("upstream's ticket: %+v", got)
	}
}

// A ticket kept while one local commit replays, then deleted by a later one, is not
// reported kept; nor is one kept in an attempt that an id collision started over, nor the
// upstream ticket git pairs with the local one the collision renamed away (whether git pairs
// them depends on the new random id: the collision runs three times).
func TestSyncReportsOnlyTicketsStillKept(t *testing.T) {
	for i, collide := range []bool{false, false, true, true, true} {
		recreate := i == 1 // deleted, then created anew under its id: what was kept is gone
		a, b, dirA, dirB, tk := twoClones(t)
		noSquash(t) // the delete is seen in its own commit
		now := time.Now().UTC().Truncate(time.Second)
		t.Chdir(dirA)
		if err := a.Mutate("gtix: delete rp-1", func() error { return a.Delete("rp-1") }); err != nil {
			t.Fatal(err)
		}
		if collide {
			put(t, a, &ticket.Ticket{ID: "rp-9", Title: "upstream's", Status: ticket.Open, Type: "task", Created: now, Updated: now}, ticket.Entry{TS: now, Ticket: "rp-9", Actor: "a", Kind: ticket.KindCreate})
		}
		if _, err := a.Sync(); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dirB)
		logOnly(t, b, tk)
		if err := b.Mutate("gtix: delete rp-1", func() error { return b.Delete("rp-1") }); err != nil {
			t.Fatal(err)
		}
		if recreate {
			later := now.Add(2 * time.Second)
			put(t, b, &ticket.Ticket{ID: "rp-1", Title: "anew", Status: ticket.Open, Type: "task", Created: later, Updated: later}, ticket.Entry{TS: later, Ticket: "rp-1", Actor: "b", Kind: ticket.KindCreate})
		}
		if collide {
			later := now.Add(time.Second)
			put(t, b, &ticket.Ticket{ID: "rp-9", Title: "ours", Status: ticket.Open, Type: "task", Created: later, Updated: later}, ticket.Entry{TS: later, Ticket: "rp-9", Actor: "b", Kind: ticket.KindCreate})
		}
		res, err := b.Sync()
		if err != nil {
			t.Fatal(err)
		}
		if b.Exists("rp-1") != recreate || len(res.Kept) != 0 {
			t.Fatalf("collide %v recreate %v: rp-1 there %v, kept %v (%s)", collide, recreate, b.Exists("rp-1"), res.Kept, res)
		}
		if collide && len(res.Renamed) != 1 {
			t.Fatalf("the collision was not met: %s", res)
		}
	}
}
