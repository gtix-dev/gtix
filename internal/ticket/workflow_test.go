package ticket

import "testing"

func TestTransitionAllows(t *testing.T) {
	for _, c := range []struct {
		tr   Transition
		s    Status
		want bool
	}{
		{Start, Open, true}, {Start, InProgress, false},
		{Approve, InReview, true}, {Approve, InProgress, false},
		{Close, Open, true}, {Close, InReview, true}, {Close, Closed, false},
		{Reopen, Closed, true}, {Reopen, Open, false},
	} {
		if got := c.tr.Allows(c.s); got != c.want {
			t.Errorf("%s from %s: %v", c.tr.Name, c.s, got)
		}
	}
}
