package ticket

import (
	"slices"
	"testing"
	"time"
)

// Work rank: in progress, in review, open, closed; closed order: newest first, then by id.
func TestStatusOrders(t *testing.T) {
	if got := []int{InProgress.WorkRank(), InReview.WorkRank(), Open.WorkRank(), Closed.WorkRank()}; !slices.Equal(got, []int{0, 1, 2, 3}) {
		t.Fatalf("work ranks %v", got)
	}
	day := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	ts := []*Ticket{{ID: "b", ClosedAt: day}, {ID: "c", ClosedAt: day.Add(time.Hour)}, {ID: "a", ClosedAt: day}, {ID: "d"}}
	slices.SortFunc(ts, ByNewestClosed)
	var ids []string
	for _, x := range ts {
		ids = append(ids, x.ID)
	}
	if !slices.Equal(ids, []string{"c", "a", "b", "d"}) {
		t.Fatalf("closed order %v", ids)
	}
}
