package cli

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

// list orders by priority, then the oldest first, then by id: tickets equal in both come in
// the same order whatever order they were read in.
func TestListOrderTieBreak(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var ts []*ticket.Ticket
	for i := range 20 {
		ts = append(ts, &ticket.Ticket{ID: fmt.Sprintf("gt-%02d", i), Priority: 2, Created: at})
	}
	ts = append(ts, &ticket.Ticket{ID: "gt-zz", Priority: 1, Created: at}, &ticket.Ticket{ID: "gt-aa", Priority: 2, Created: at.Add(time.Hour)})
	var want []string
	want = append(want, "gt-zz")
	for i := range 20 {
		want = append(want, fmt.Sprintf("gt-%02d", i))
	}
	want = append(want, "gt-aa")
	slices.Reverse(ts) // read in another order
	sortList(ts)
	var got []string
	for _, x := range ts {
		got = append(got, x.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("order %v\nwant %v", got, want)
	}
}
