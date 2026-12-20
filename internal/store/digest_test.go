package store

import (
	"strings"
	"testing"
	"time"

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

func kinds(cs []Change) string {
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

// A log line that only moved (union merges keep logs sorted) is not news; a line added in
// the middle is.
func TestParseTicketDiffSkipsMovedLogLines(t *testing.T) {
	diff := `diff --git a/tickets/rp-1.jsonl b/tickets/rp-1.jsonl
index 1..2 100644
--- a/tickets/rp-1.jsonl
+++ b/tickets/rp-1.jsonl
@@ -2 +1,0 @@
-{"moved":1}
@@ -3,0 +3,2 @@
+{"moved":1}
+{"new":1}
diff --git a/tickets/rp-2.md b/tickets/rp-2.md
new file mode 100644
--- /dev/null
+++ b/tickets/rp-2.md
@@ -0,0 +1 @@
+---
diff --git a/tickets/../x.md b/tickets/../x.md
`
	ids, added := parseTicketDiff(diff)
	if strings.Join(ids, ",") != "rp-1,rp-2" {
		t.Errorf("ids %v", ids)
	}
	if got := added["rp-1"]; len(got) != 1 || got[0] != `{"new":1}` {
		t.Errorf("added %q", got)
	}
}

// The rules for what is for me, one ticket at a time.
func TestDigestTicketForMe(t *testing.T) {
	base := ticket.Ticket{ID: "rp-1", Title: "t", Status: ticket.InProgress, Type: "task", Assignee: "me"}
	with := func(fn func(*ticket.Ticket)) *ticket.Ticket { c := base; fn(&c); return &c }
	ts := time.Now()
	cases := []struct {
		name     string
		old, cur *ticket.Ticket
		added    []ticket.Entry
		want     string
	}{
		{"someone else's work goes to review: I can review it",
			with(func(t *ticket.Ticket) { t.Assignee = "ann" }), with(func(t *ticket.Ticket) { t.Assignee, t.Status = "ann", ticket.InReview }),
			[]ticket.Entry{{TS: ts, Actor: "ann", Kind: ticket.KindStatus, From: ticket.InProgress, To: ticket.InReview}},
			"rp-1:needs_review!"},
		{"my own work goes to review from another computer: nothing for me",
			&base, with(func(t *ticket.Ticket) { t.Status = ticket.InReview }),
			[]ticket.Entry{{TS: ts, Actor: "me", Kind: ticket.KindStatus, From: ticket.InProgress, To: ticket.InReview}},
			"rp-1:status"},
		{"my work is rejected",
			with(func(t *ticket.Ticket) { t.Status = ticket.InReview }), with(func(t *ticket.Ticket) { t.Reviewer = "rev" }),
			[]ticket.Entry{{TS: ts, Actor: "rev", Kind: ticket.KindReview, From: ticket.InReview, To: ticket.InProgress, Msg: "tests"}},
			"rp-1:rejected!"},
		{"a handoff on my ticket, and a decision",
			&base, &base,
			[]ticket.Entry{{TS: ts, Actor: "ann", Kind: ticket.KindHandoff, Handoff: &ticket.Handoff{Remaining: []string{"docs"}}},
				{TS: ts, Actor: "ann", Kind: "decision", Msg: "use v2"}, {TS: ts, Actor: "ann", Kind: "progress", Msg: "quiet"}},
			"rp-1:handoff! rp-1:decision!"},
		{"a ticket given to me",
			with(func(t *ticket.Ticket) { t.Assignee = "ann" }), &base,
			[]ticket.Entry{{TS: ts, Actor: "lead", Kind: ticket.KindUpdate}},
			"rp-1:assignee!"},
		{"a ticket taken from me",
			&base, with(func(t *ticket.Ticket) { t.Assignee = "ann" }),
			[]ticket.Entry{{TS: ts, Actor: "lead", Kind: ticket.KindUpdate}},
			"rp-1:assignee!"},
		{"I am asked to review",
			with(func(t *ticket.Ticket) { t.Assignee, t.Status = "ann", ticket.InReview }),
			with(func(t *ticket.Ticket) { t.Assignee, t.Status, t.Reviewer = "ann", ticket.InReview, "me" }),
			[]ticket.Entry{{TS: ts, Actor: "ann", Kind: ticket.KindUpdate}},
			"rp-1:reviewer!"},
		{"a new ticket that arrives already in review",
			nil, with(func(t *ticket.Ticket) { t.Assignee, t.Status = "ann", ticket.InReview }),
			[]ticket.Entry{{TS: ts, Actor: "ann", Kind: ticket.KindCreate}, {TS: ts, Actor: "ann", Kind: ticket.KindStatus, To: ticket.InReview}},
			"rp-1:needs_review!"},
		{"rejected and sent back to review in one pull: both, and it needs a reviewer again",
			with(func(t *ticket.Ticket) { t.Assignee, t.Status = "ann", ticket.InReview }), with(func(t *ticket.Ticket) { t.Assignee, t.Status, t.Reviewer = "ann", ticket.InReview, "me" }),
			[]ticket.Entry{{TS: ts, Actor: "me", Kind: ticket.KindReview, From: ticket.InReview, To: ticket.InProgress},
				{TS: ts.Add(time.Second), Actor: "ann", Kind: ticket.KindStatus, From: ticket.InProgress, To: ticket.InReview}},
			"rp-1:rejected rp-1:needs_review!"},
		{"other people's tickets are news, not for me",
			with(func(t *ticket.Ticket) { t.Assignee = "ann" }), with(func(t *ticket.Ticket) { t.Assignee, t.Status = "ann", ticket.Closed }),
			[]ticket.Entry{{TS: ts, Actor: "ann", Kind: ticket.KindStatus, To: ticket.Closed, Msg: "dup"}},
			"rp-1:closed"},
	}
	for _, c := range cases {
		if got := kinds(digestTicket(c.old, c.cur, c.added, "me")); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// The digest under the summary: for me first, the rest counted, each list capped.
func TestDigestLines(t *testing.T) {
	var others []Change
	for range 12 {
		others = append(others, Change{Ticket: "rp-2", Title: "x", Text: "new"})
	}
	lines := DigestLines([]Change{{Ticket: "rp-1", Title: "mine", Text: "rejected by ann", ForMe: true}}, others, 10)
	got := strings.Join(lines, "\n")
	for _, want := range []string{"for you:\n  rp-1  rejected by ann  · mine\nalso: 12 change(s) on 1 ticket(s)", "  … 2 more"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if len(lines) != 1+1+1+10+1 {
		t.Errorf("%d lines:\n%s", len(lines), got)
	}
	if DigestLines(nil, nil, 10) != nil {
		t.Error("no changes, no lines")
	}
}

// In a scope its tickets' changes come first; the others stay.
func TestInViewFirst(t *testing.T) {
	cs := []Change{{Ticket: "a"}, {Ticket: "b", Scope: "auth"}, {Ticket: "c"}}
	if got := kinds(InViewFirst(cs, ticket.View{Scope: "auth"})); got != "b: a: c:" {
		t.Errorf("got %q", got)
	}
	if got := kinds(InViewFirst(cs, ticket.View{})); got != "a: b: c:" {
		t.Errorf("no scope reordered: %q", got)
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
