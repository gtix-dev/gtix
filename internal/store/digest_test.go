package store

import (
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/digest"
	"gtix.dev/internal/ticket"
)

func syncAs(t *testing.T, s *Store, dir, actor string) SyncResult {
	t.Helper()
	t.Chdir(dir)
	t.Setenv("GTIX_ACTOR", actor)
	res, err := s.Sync()
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func kinds(cs []digest.Change) string {
	var k []string
	for _, c := range cs {
		mark := ""
		if c.ForMe {
			mark = "!"
		}
		k = append(k, c.Ticket+":"+c.Kind+mark)
	}
	return strings.Join(k, " ")
}

// The digest holds what the remote did, not the commits made locally meanwhile, and marks a
// new ticket assigned to me as for me. Both clones changed things, so b rebases.
func TestSyncDigestReportsOnlyTheRemoteSide(t *testing.T) {
	a, b, dirA, dirB, tk := twoClones(t)
	noSquash(t) // the summary counts each commit
	now := tk.Updated.Add(time.Minute)
	t.Chdir(dirA)
	put(t, a, &ticket.Ticket{ID: "rp-2", Title: "for bob", Status: ticket.Open, Type: "bug", Priority: 1, Assignee: "bob", Created: now, Updated: now},
		ticket.Entry{TS: now, Ticket: "rp-2", Actor: "alice", Kind: ticket.KindCreate})
	if err := a.Mutate("log", func() error {
		return a.Append(ticket.Entry{TS: now, Ticket: "rp-1", Actor: "alice", Kind: "blocker", Msg: "the API is down"})
	}); err != nil {
		t.Fatal(err)
	}
	syncAs(t, a, dirA, "alice")

	t.Chdir(dirB)
	put(t, b, &ticket.Ticket{ID: "rp-3", Title: "local", Status: ticket.Open, Type: "task", Created: now, Updated: now},
		ticket.Entry{TS: now, Ticket: "rp-3", Actor: "bob", Kind: ticket.KindCreate})
	if err := b.Mutate("log", func() error {
		return b.Append(ticket.Entry{TS: now.Add(time.Second), Ticket: "rp-1", Actor: "bob", Kind: "decision", Msg: "mine"})
	}); err != nil {
		t.Fatal(err)
	}
	res := syncAs(t, b, dirB, "bob")
	if got := kinds(res.Changes); got != "rp-1:blocker rp-2:new!" {
		t.Fatalf("changes %q: %+v", got, res.Changes)
	}
	if c := res.Changes[1]; c.Actor != "alice" || !strings.Contains(c.Text, "new bug P1 by alice") || c.Title != "for bob" {
		t.Errorf("new ticket change %+v", c)
	}
	if !strings.HasPrefix(res.String(), "pulled 2, pushed 2 commit(s)") || strings.Contains(res.String(), "\n") {
		t.Errorf("summary %q", res.String())
	}
	if b.LastSync().IsZero() || time.Since(b.LastSync()) > time.Minute {
		t.Errorf("last sync not recorded: %v", b.LastSync())
	}
	if res := syncAs(t, b, dirB, "bob"); len(res.Changes) != 0 {
		t.Errorf("a sync that pulled nothing has changes: %+v", res.Changes)
	}
}

// An approval is one change, not a review entry, a status, a reviewer and a closed_at, and
// it is for the implementer; closing the last dependency of my open ticket unblocks it.
func TestSyncDigestApprovalIsOneChangeAndUnblocks(t *testing.T) {
	a, b, dirA, dirB, tk := twoClones(t)
	at := tk.Updated
	t.Chdir(dirA)
	inReview := *tk
	inReview.Status, inReview.Assignee, inReview.Updated = ticket.InReview, "bob", at.Add(time.Minute)
	put(t, a, &inReview, ticket.Entry{TS: at.Add(time.Minute), Ticket: "rp-1", Actor: "bob", Kind: ticket.KindStatus, From: ticket.InProgress, To: ticket.InReview})
	put(t, a, &ticket.Ticket{ID: "rp-5", Title: "after", Status: ticket.Open, Type: "task", Assignee: "bob", Deps: []string{"rp-1"}, Created: at, Updated: at},
		ticket.Entry{TS: at, Ticket: "rp-5", Actor: "bob", Kind: ticket.KindCreate})
	syncAs(t, a, dirA, "alice")
	syncAs(t, b, dirB, "bob")

	t.Chdir(dirA)
	closed := inReview
	closed.Status, closed.Reviewer, closed.ClosedAt, closed.Updated = ticket.Closed, "alice", at.Add(2*time.Minute), at.Add(2*time.Minute)
	put(t, a, &closed, ticket.Entry{TS: at.Add(2 * time.Minute), Ticket: "rp-1", Actor: "alice", Kind: ticket.KindReview, From: ticket.InReview, To: ticket.Closed, Msg: "lgtm"})
	syncAs(t, a, dirA, "alice")
	res := syncAs(t, b, dirB, "bob")
	if got := kinds(res.Changes); got != "rp-1:approved! rp-5:unblocked!" {
		t.Fatalf("changes %q: %+v", got, res.Changes)
	}
	if c := res.Changes[0]; c.Text != "approved by alice: lgtm" {
		t.Errorf("approval text %q", c.Text)
	}
	if res := syncAs(t, a, dirA, "alice"); len(res.Changes) != 0 {
		t.Errorf("alice's own approval came back to her: %+v", res.Changes)
	}
}

// An entry that is not a blob (a tree, as for a directory named like a ticket file) or is too
// large is skipped with its content, so the files after it are still read right.
func TestCatFilesSkipsWhatItDoesNotRead(t *testing.T) {
	s, tk, _ := one(t)
	md := "HEAD:tickets/" + tk.ID + ".md"
	got := catFiles(s.Root, []string{"HEAD:tickets", "HEAD:nosuch", md})
	if _, ok := got["HEAD:tickets"]; ok {
		t.Fatal("read a tree as a file")
	}
	if !strings.Contains(string(got[md]), "id: "+tk.ID) {
		t.Fatalf("the file after a tree was read from the wrong place: %q", got[md])
	}
}
