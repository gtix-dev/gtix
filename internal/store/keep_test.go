package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

// workedAndDeleted is a clone with a ticket logged on and deleted since the last sync.
func workedAndDeleted(t *testing.T) (a, b *Store, inA, inB func()) {
	t.Helper()
	a, b, inA, inB = three(t)
	inB()
	note(t, b, "rp-2", "last work")
	remove(t, b, "rp-2")
	return a, b, inA, inB
}

func remove(t *testing.T, s *Store, id string) {
	t.Helper()
	if err := s.Mutate("gtix: delete "+id, func() error { return s.Delete(id) }); err != nil {
		t.Fatal(err)
	}
}

// lastWorkRestored restores rp-2 in s, which must have the last work.
func lastWorkRestored(t *testing.T, s *Store) {
	t.Helper()
	if err := s.Mutate("gtix: restore rp-2", func() error { _, err := s.Restore("rp-2"); return err }); err != nil {
		t.Fatal(err)
	}
	if !hasEntry(t, s, "rp-2", "last work") {
		t.Fatal("restored without the last work")
	}
}

// A sync killed after it made one commit of the local ones still puts the last version of a
// deleted ticket into the history: with the next sync, or before a restore reads it.
func TestKeepDeletedAfterACrash(t *testing.T) {
	for _, next := range []string{"sync", "restore"} {
		t.Run(next, func(t *testing.T) {
			a, b, inA, _ := workedAndDeleted(t)
			if err := b.noteDeleted(); err != nil {
				t.Fatal(err)
			}
			if n, err := b.squash(); err != nil || n != 2 {
				t.Fatalf("%d %v", n, err)
			}
			if next == "restore" {
				lastWorkRestored(t, b)
				return
			}
			mustSync(t, b)
			inA()
			mustSync(t, a)
			lastWorkRestored(t, a)
		})
	}
}

// When the last version cannot be committed nothing is pushed, and the next sync does both.
func TestSyncPushesNoDeletionWithoutTheLastVersion(t *testing.T) {
	a, b, inA, inB := workedAndDeleted(t)
	beforeKeep = func() error { return errors.New("boom") }
	t.Cleanup(func() { beforeKeep = func() error { return nil } })
	for range 2 { // the second stops in the recovery
		if _, err := b.Sync(); err == nil || !strings.Contains(err.Error(), "could not be put into the history") {
			t.Fatalf("%v", err)
		}
	}
	beforeKeep = func() error { return nil }
	inA()
	if res := mustSync(t, a); res.Pulled != 0 {
		t.Fatalf("pushed: %+v", res)
	}
	inB()
	mustSync(t, b)
	inA()
	mustSync(t, a)
	lastWorkRestored(t, a)
}

// A ticket created and deleted since the last sync is not pushed, also when nothing else is.
func TestSyncPushesNoTicketCreatedAndDeleted(t *testing.T) {
	a, _, inA, _ := three(t)
	inA()
	put(t, a, &ticket.Ticket{ID: "rp-9", Title: "a mistake", Status: ticket.Open, Type: "task", Created: time.Now().UTC().Truncate(time.Second), Updated: time.Now().UTC().Truncate(time.Second)}, ticket.Entry{TS: time.Now().UTC().Truncate(time.Second), Ticket: "rp-9", Actor: "a", Kind: ticket.KindCreate})
	remove(t, a, "rp-9")
	if res := mustSync(t, a); res.Pushed != 0 {
		t.Fatalf("%+v", res)
	}
	if out, _ := git(a.Root, "log", "--format=%H", a.trackRef(), "--", "tickets/rp-9.md"); out != "" {
		t.Fatalf("pushed in %s", out)
	}
	if len(a.Pending()) > 0 || a.Status().Ahead != 0 {
		t.Fatalf("%v %+v", a.Pending(), a.Status())
	}
}

// A ticket without a log (an import) whose title changed is one origin had.
func TestSyncKeepsAChangedTicketWithoutALog(t *testing.T) {
	a, b, inA, inB := three(t)
	inA()
	at := time.Now().UTC().Truncate(time.Second)
	if err := a.Mutate("gtix: import", func() error {
		return a.Put(&ticket.Ticket{ID: "rp-9", Title: "old title", Status: ticket.Open, Type: "task", Created: at, Updated: at})
	}); err != nil {
		t.Fatal(err)
	}
	mustSync(t, a)
	change(t, a, "rp-9", func(x *ticket.Ticket) { x.Title = "new title" })
	remove(t, a, "rp-9")
	mustSync(t, a)
	inB()
	mustSync(t, b)
	if err := b.Mutate("gtix: restore rp-9", func() error { _, err := b.Restore("rp-9"); return err }); err != nil {
		t.Fatal(err)
	}
	if x, err := b.Get("rp-9"); err != nil || x.Title != "new title" {
		t.Fatalf("%+v %v", x, err)
	}
}

// While what a killed sync left cannot be committed nothing else changes: a restore would
// bring back an older version, and the noted one would be dropped as the ticket is back.
func TestNoChangeBeforeTheLastVersionIsKept(t *testing.T) {
	_, b, _, _ := workedAndDeleted(t)
	if err := b.noteDeleted(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.squash(); err != nil {
		t.Fatal(err)
	}
	beforeKeep = func() error { return errors.New("boom") }
	t.Cleanup(func() { beforeKeep = func() error { return nil } })
	if err := b.Mutate("gtix: restore rp-2", func() error { _, err := b.Restore("rp-2"); return err }); err == nil || b.Exists("rp-2") {
		t.Fatalf("restored: %v", err)
	}
	beforeKeep = func() error { return nil }
	lastWorkRestored(t, b)
}

// A deletion like one another clone made, and took back, is no commit origin has already.
func TestSyncDeletesATicketRestoredElsewhere(t *testing.T) {
	a, b, inA, inB := workedAndDeleted(t)
	inA()
	remove(t, a, "rp-2")
	mustSync(t, a) // two commits on origin, the first with the very change b makes
	if err := a.Mutate("gtix: restore rp-2", func() error { _, err := a.Restore("rp-2"); return err }); err != nil {
		t.Fatal(err)
	}
	mustSync(t, a)
	inB()
	mustSync(t, b)
	if b.Exists("rp-2") {
		t.Fatal("the deletion was dropped")
	}
	inA()
	mustSync(t, a)
	lastWorkRestored(t, a)
}

// Two clones restore one deleted ticket, and it has two ids then: it stays one ticket, with
// the changes of both, under origin's id unless only this clone renamed it.
func TestSyncOneTicketRestoredInTwoClones(t *testing.T) {
	for _, first := range []string{"a", "b"} { // who syncs first; b renames
		t.Run(first, func(t *testing.T) {
			a, b, inA, inB := three(t)
			inA()
			remove(t, a, "rp-2")
			mustSync(t, a)
			inB()
			mustSync(t, b)
			for _, c := range []struct {
				s  *Store
				in func()
			}{{a, inA}, {b, inB}} {
				c.in()
				if err := c.s.Mutate("gtix: restore rp-2", func() error { _, err := c.s.Restore("rp-2"); return err }); err != nil {
					t.Fatal(err)
				}
			}
			renameIn(t, b, "rp-2", "moved")
			note(t, b, "moved", "of b")
			inA()
			note(t, a, "rp-2", "of a")
			if first == "b" {
				inB()
				mustSync(t, b)
				inA()
			}
			mustSync(t, a)
			inB()
			mustSync(t, b)
			inA()
			mustSync(t, a)
			sameTree(t, a, b)
			if ids, _ := a.IDs(); len(ids) != 3 {
				t.Fatalf("%v", ids)
			}
			if x := born(t, a, "rp-2"); x.ID != "moved" || !hasEntry(t, a, "moved", "of a") || !hasEntry(t, a, "moved", "of b") {
				t.Fatalf("%+v", x)
			}
		})
	}
}

// A ticket deleted, and another that got its id before the sync: to git a file changed in the
// one commit, and the deleted ticket is found still.
func TestATicketWhoseIDAnotherGotInOneCommitIsFound(t *testing.T) {
	a, _, inA, _ := three(t)
	inA()
	remove(t, a, "rp-3")
	mustSync(t, a)
	if err := a.Mutate("gtix: both", func() error {
		if err := a.Delete("rp-2"); err != nil {
			return err
		}
		_, err := a.RestoreAs("rp-3", "rp-2")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if out, _ := git(a.Root, "show", "--no-renames", "--name-status", "--format=", "HEAD", "--", "tickets/rp-2.md"); !strings.HasPrefix(out, "M") {
		t.Fatalf("not a file changed: %q", out)
	}
	// whatever the user's git takes these files for
	attrs := filepath.Join(t.TempDir(), "attributes")
	if err := os.WriteFile(attrs, []byte("*.md binary\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := git(a.Root, "config", "core.attributesFile", attrs); err != nil {
		t.Fatal(err)
	}
	mustSync(t, a)
	renameIn(t, a, "rp-2", "rp-3")
	d, err := a.ResolveDeleted("rp-2", false)
	if err != nil || d.ID != "rp-2" {
		t.Fatalf("%+v %v", d, err)
	}
	if err := a.Mutate("gtix: restore rp-2", func() error { return a.RestoreDeleted(d, "rp-2") }); err != nil {
		t.Fatal(err)
	}
	if x := born(t, a, "rp-2"); x.ID != "rp-2" {
		t.Fatalf("%+v", x)
	}
}
