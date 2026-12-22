package ticket

import (
	"strings"
	"testing"
	"time"
)

func TestTimelineFallsBackToCurrentStatusWithoutHistory(t *testing.T) {
	x := tk("x", Closed, 2)
	x.ClosedAt = t0.Add(48 * time.Hour)
	ch := Timeline(x, nil)
	if len(ch) != 2 || ch[1].S != Closed || !ch[1].At.Equal(x.ClosedAt) {
		t.Fatalf("timeline without log: %+v", ch)
	}
	if StatusAt(ch, t0.Add(-time.Hour)) != "" || StatusAt(ch, t0.Add(time.Hour)) != Open || StatusAt(ch, t0.Add(72*time.Hour)) != Closed {
		t.Fatal("StatusAt does not follow the timeline")
	}
}

func TestInsightsMeasureFlowAndForecastChains(t *testing.T) {
	now := t0.Add(10 * 24 * time.Hour)
	h := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Hour) }
	status := func(id string, at time.Time, from, to Status) Entry {
		return Entry{TS: at, Ticket: id, Kind: KindStatus, From: from, To: to}
	}
	done := tk("done", Closed, 2)
	done.ClosedAt = h(30)
	a, b := tk("a", InProgress, 1), tk("b", Open, 2, "a")
	ts := []*Ticket{done, a, b}
	logs := map[string][]Entry{
		"done": {status("done", h(6), Open, InProgress), status("done", h(18), InProgress, InReview), status("done", h(24), InReview, InProgress),
			status("done", h(26), InProgress, InReview), status("done", h(30), InReview, Closed)},
		"a": {status("a", now.Add(-5*time.Hour), Open, InProgress)},
	}
	an := Analyze(ts, nil, 0, now)
	in := ComputeInsights(ts, logs, an, 14, 4, now)

	if in.Lead.N != 1 || in.Lead.P50 != 30*time.Hour || in.Cycle.P50 != 24*time.Hour {
		t.Errorf("lead %+v cycle %+v, want 30h and 24h", in.Lead, in.Cycle)
	}
	if in.InReview.N != 2 || in.Rejected != 1 {
		t.Errorf("reviews %+v rejected %d, want two review spells and one rejection", in.InReview, in.Rejected)
	}
	last := in.Days[len(in.Days)-1]
	if last.Open != 1 || last.Active != 1 || last.Remaining() != 2 || len(in.Days) != 14 {
		t.Errorf("today %+v, want 1 open and 1 active", last)
	}
	if len(in.Aging) != 1 || !in.Aging[0].Since.Equal(now.Add(-5*time.Hour)) {
		t.Errorf("aging %+v, want a since 5h ago", in.Aging)
	}
	// b waits on a: it starts when a is expected to end, and both are on the critical path.
	if len(in.Schedule) != 2 || in.Schedule[0].T.ID != "a" || !in.Schedule[1].Start.Equal(in.Schedule[0].End) || !in.Schedule[1].Critical {
		t.Fatalf("schedule %+v", in.Schedule)
	}
	if !in.Finish.Equal(in.Schedule[1].End) || !in.Finish.After(now) {
		t.Errorf("finish %v", in.Finish)
	}
}

func TestForecastMarksTheChainThatEndsLast(t *testing.T) {
	now := t0.Add(30 * 24 * time.Hour)
	var ts []*Ticket
	closed := func(id string, typ Type, lead time.Duration) {
		x := tk(id, Closed, 2)
		x.Type, x.ClosedAt = typ, t0.Add(lead)
		ts = append(ts, x)
	}
	for _, id := range []string{"t1", "t2", "t3"} {
		closed(id, "task", time.Hour)
	}
	for _, id := range []string{"f1", "f2", "f3"} {
		closed(id, "feature", 10*24*time.Hour)
	}
	// three short tasks in a row: the longest chain by count
	ts = append(ts, tk("x1", Open, 2), tk("x2", Open, 2, "x1"), tk("x3", Open, 2, "x2"))
	// one long feature before a task: shorter by count, later by time
	y1 := tk("y1", Open, 2)
	y1.Type = "feature"
	ts = append(ts, y1, tk("y2", Open, 2, "y1"))
	// an in-progress ticket cannot finish before the open ticket it waits on
	w := tk("w", InProgress, 2, "y1")
	ts = append(ts, w)
	logs := map[string][]Entry{"w": {{TS: now.Add(-time.Hour), Ticket: "w", Kind: KindStatus, From: Open, To: InProgress}}}

	an := Analyze(ts, nil, 0, now)
	if ids(an.Critical) != "x1,x2,x3" {
		t.Fatalf("longest chain %s", ids(an.Critical))
	}
	in := ComputeInsights(ts, logs, an, 7, 2, now)
	slot := map[string]Slot{}
	var critical []string
	for _, s := range in.Schedule {
		slot[s.T.ID] = s
		if s.Critical {
			critical = append(critical, s.T.ID)
		}
	}
	if strings.Join(critical, ",") != "y1,y2" {
		t.Errorf("critical chain %v, want the y chain that sets the finish", critical)
	}
	if !in.Finish.Equal(slot["y2"].End) {
		t.Errorf("finish %v, want the end of y2 %v", in.Finish, slot["y2"].End)
	}
	if !slot["w"].End.After(slot["y1"].End) || !slot["w"].Start.Equal(now.Add(-time.Hour)) {
		t.Errorf("w %v..%v must start when it began and end after y1 %v", slot["w"].Start, slot["w"].End, slot["y1"].End)
	}
}

func TestForecastKeepsTheChainWhenTicketsCloseInstantly(t *testing.T) {
	now := t0.Add(24 * time.Hour)
	instant := tk("z", Closed, 2) // closed the moment it was created: median lead time 0
	a, b, c := tk("a", Open, 2), tk("b", Open, 2, "a"), tk("c", Open, 2, "b")
	ts := []*Ticket{instant, a, b, c}
	in := ComputeInsights(ts, nil, Analyze(ts, nil, 0, now), 7, 2, now)
	var crit []string
	for _, s := range in.Schedule {
		if s.Critical {
			crit = append(crit, s.T.ID)
		}
		if !s.End.After(s.Start) {
			t.Errorf("%s has no length: %v..%v", s.T.ID, s.Start, s.End)
		}
	}
	if strings.Join(crit, ",") != "a,b,c" {
		t.Errorf("critical %v", crit)
	}
}
