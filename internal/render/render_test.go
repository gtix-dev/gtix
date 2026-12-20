package render

import (
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

var now = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// A log entry: the age, the actor in ten columns, the kind in eight, then the message with
// its whitespace folded.
func TestEntryHeadAndMsg(t *testing.T) {
	cases := []struct {
		name string
		e    ticket.Entry
		want string
	}{
		{"progress", ticket.Entry{TS: now.Add(-90 * time.Second), Actor: "ann", Kind: "progress", Msg: "half\n  way"},
			"  1m ago  ann        progress half way"},
		{"status move", ticket.Entry{TS: now.Add(-47 * time.Hour), Actor: "bob", Kind: ticket.KindStatus, From: ticket.Open, To: ticket.InProgress, Msg: "go"},
			" 47h ago  bob        status   open → in_progress go"},
		{"review verdict", ticket.Entry{TS: now.Add(-48 * time.Hour), Actor: "rev", Kind: ticket.KindReview, From: ticket.InReview, To: ticket.Closed},
			"  2d ago  rev        review   in_review → closed"},
		{"review comment", ticket.Entry{TS: now, Actor: "rev", Kind: ticket.KindReview, Msg: "looks fine"},
			"  0s ago  rev        review   looks fine"},
		{"handoff", ticket.Entry{TS: now.Add(-5 * time.Minute), Actor: "agent", Kind: ticket.KindHandoff, Msg: "ignored",
			Handoff: &ticket.Handoff{Done: []string{"a", "b"}, Remaining: []string{"c"}, Uncertain: []string{"d"}}},
			"  5m ago  agent      handoff  done 2 · remaining 1 · decisions 0 · uncertain 1"},
		{"long actor", ticket.Entry{TS: now, Actor: "a-very-long-agent-name", Kind: "note", Msg: "x"},
			"  0s ago  a-very-lo… note     x"},
	}
	for _, c := range cases {
		if got := entryHead(c.e, now) + EntryMsg(c.e); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}
