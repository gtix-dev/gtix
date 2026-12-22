package ticket

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// Change is a ticket entering a status at a time.
type Change struct {
	At time.Time
	S  Status
}

// Timeline reconstructs the status history of a ticket from its log: open at creation, then
// every logged status change, then the current status if the log does not end in it (tickets
// imported without history, or edited by hand).
func Timeline(t *Ticket, log []Entry) []Change {
	ch := []Change{{t.Created, Open}}
	for _, e := range log {
		if e.To != "" && !e.TS.Before(t.Created) {
			ch = append(ch, Change{e.TS, e.To})
		}
	}
	slices.SortStableFunc(ch, func(a, b Change) int { return a.At.Compare(b.At) })
	if last := ch[len(ch)-1]; last.S != t.Status {
		at := t.Updated
		if t.Status == Closed && !t.ClosedAt.IsZero() {
			at = t.ClosedAt
		}
		ch = append(ch, Change{maxTime(at, last.At), t.Status})
	}
	return ch
}

// StatusAt is the status of a timeline at a time, "" before the ticket existed.
func StatusAt(ch []Change, at time.Time) Status {
	var s Status
	for _, c := range ch {
		if c.At.After(at) {
			break
		}
		s = c.S
	}
	return s
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// Stats summarizes durations: count and percentiles.
type Stats struct {
	N             int
	P50, P85, P95 time.Duration
}

// Summarize computes percentile stats of durations.
func Summarize(ds []time.Duration) Stats {
	if len(ds) == 0 {
		return Stats{}
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	// nearest rank: the smallest value with at least p of the values at or below it
	at := func(p float64) time.Duration {
		return s[max(0, min(len(s)-1, int(math.Ceil(p*float64(len(s))))-1))]
	}
	return Stats{N: len(s), P50: at(0.50), P85: at(0.85), P95: at(0.95)}
}

// Day is the state of the tracker at the end of one day.
type Day struct {
	End                  time.Time
	Open, Active, Review int // status counts at the end of the day
	Done                 int // closed since the window started
	Created, Closed      int // during the day
}

// Remaining is the work not closed at the end of the day.
func (d Day) Remaining() int { return d.Open + d.Active + d.Review }

// Week is the flow of one week.
type Week struct {
	Start           time.Time
	Created, Closed int
}

// Aging is an unfinished ticket with how long it has been in progress.
type Aging struct {
	T     *Ticket
	Since time.Time
}

// Slot is a scheduled unresolved ticket in the forecast.
type Slot struct {
	T          *Ticket
	Start, End time.Time
	Critical   bool
	Estimate   time.Duration
}

// Insights are the flow metrics of the tracker.
type Insights struct {
	Now       time.Time
	Days      []Day // oldest first, the last one is today
	Weeks     []Week
	Lead      Stats // created -> closed
	Cycle     Stats // first in_progress -> closed
	InReview  Stats // in_review -> next status
	LeadBy    map[string]Stats
	Leads     []time.Duration // for the histogram
	Aging     []Aging         // in progress or in review, oldest first
	Reopened  int             // closed -> open in the last 30 days
	Rejected  int             // in_review -> back to work in the last 30 days
	Closed7   int
	Closed30  int
	Created7  int
	Created30 int
	Schedule  []Slot // forecast of the unresolved dependency chains, by start
	Finish    time.Time
	Basis     string // how durations were estimated
}

// ComputeInsights derives flow metrics of the tickets ts over the last days and weeks. The
// forecast follows dependencies into the whole plan (a.ByID), so every ticket gets a timeline.
func ComputeInsights(ts []*Ticket, logs map[string][]Entry, a *Analysis, days, weeks int, now time.Time) *Insights {
	in := &Insights{Now: now, LeadBy: map[string]Stats{}}
	tl := make(map[string][]Change, len(a.ByID))
	for id, t := range a.ByID {
		tl[id] = Timeline(t, logs[id])
	}
	for _, t := range ts {
		if tl[t.ID] == nil {
			tl[t.ID] = Timeline(t, logs[t.ID])
		}
	}
	loc := now.Location()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	in.tickets(ts, tl)
	in.Days = dailyStates(ts, tl, today.AddDate(0, 0, -(days-1)), days)
	in.Weeks = weeksOf(ts, tl, today, weeks)
	in.schedule(a, tl)
	return in
}

// tickets fills in the per-ticket figures: lead, cycle and review times, what was reopened,
// rejected, created and closed lately, and the work in progress by age.
func (in *Insights) tickets(ts []*Ticket, tl map[string][]Change) {
	now := in.Now
	byType := map[string][]time.Duration{}
	var cycles, reviews []time.Duration
	month := now.AddDate(0, 0, -30)
	for _, t := range ts {
		ch := tl[t.ID]
		var started, closedAt time.Time
		for i, c := range ch {
			if c.S == InProgress && started.IsZero() {
				started = c.At
			}
			if c.S == Closed {
				closedAt = c.At
			}
			if i > 0 && c.At.After(month) {
				prev := ch[i-1].S
				switch {
				case prev == Closed && c.S != Closed:
					in.Reopened++
				case prev == InReview && (c.S == InProgress || c.S == Open):
					in.Rejected++
				}
			}
			if c.S == InReview && i+1 < len(ch) {
				reviews = append(reviews, ch[i+1].At.Sub(c.At))
			}
		}
		if t.Status == Closed && !closedAt.IsZero() {
			lead := closedAt.Sub(t.Created)
			in.Leads = append(in.Leads, lead)
			byType[string(t.Type)] = append(byType[string(t.Type)], lead)
			if !started.IsZero() && closedAt.After(started) {
				cycles = append(cycles, closedAt.Sub(started))
			}
		}
		if t.Created.After(now.AddDate(0, 0, -7)) {
			in.Created7++
		}
		if t.Created.After(month) {
			in.Created30++
		}
		if t.Status == Closed && closedAt.After(now.AddDate(0, 0, -7)) {
			in.Closed7++
		}
		if t.Status == Closed && closedAt.After(month) {
			in.Closed30++
		}
		if t.Status == InProgress || t.Status == InReview {
			since := ch[len(ch)-1].At
			for i := len(ch) - 1; i >= 0 && ch[i].S != Open && ch[i].S != Closed; i-- {
				since = ch[i].At // back to the start of the current run of work
			}
			in.Aging = append(in.Aging, Aging{t, since})
		}
	}
	in.Lead, in.Cycle, in.InReview = Summarize(in.Leads), Summarize(cycles), Summarize(reviews)
	for typ, ds := range byType {
		in.LeadBy[typ] = Summarize(ds)
	}
	slices.SortFunc(in.Aging, func(x, y Aging) int { return cmp.Or(x.Since.Compare(y.Since), cmp.Compare(x.T.ID, y.T.ID)) })

}

// dailyStates is the state of the tickets at the end of each of the days from first.
func dailyStates(ts []*Ticket, tl map[string][]Change, first time.Time, days int) []Day {
	var out []Day
	for d := range days {
		start := first.AddDate(0, 0, d)
		end := start.AddDate(0, 0, 1)
		day := Day{End: end}
		for _, t := range ts {
			ch := tl[t.ID]
			switch StatusAt(ch, end.Add(-time.Nanosecond)) {
			case Open:
				day.Open++
			case InProgress:
				day.Active++
			case InReview:
				day.Review++
			case Closed:
				if StatusAt(ch, first) != Closed {
					day.Done++
				}
			}
			if !t.Created.Before(start) && t.Created.Before(end) {
				day.Created++
			}
			for _, c := range ch {
				if c.S == Closed && !c.At.Before(start) && c.At.Before(end) {
					day.Closed++
				}
			}
		}
		out = append(out, day)
	}

	return out
}

// weeksOf is the flow of the last weeks, starting on Monday, the one of today last.
func weeksOf(ts []*Ticket, tl map[string][]Change, today time.Time, weeks int) []Week {
	var out []Week
	monday := today.AddDate(0, 0, -((int(today.Weekday()) + 6) % 7))
	for w := weeks - 1; w >= 0; w-- {
		start := monday.AddDate(0, 0, -7*w)
		end := start.AddDate(0, 0, 7)
		wk := Week{Start: start}
		for _, t := range ts {
			if !t.Created.Before(start) && t.Created.Before(end) {
				wk.Created++
			}
			for _, c := range tl[t.ID] {
				if c.S == Closed && !c.At.Before(start) && c.At.Before(end) {
					wk.Closed++
				}
			}
		}
		out = append(out, wk)
	}
	return out
}

// schedule forecasts the unresolved dependency chains: each ticket starts when its unresolved
// dependencies end (or now), and lasts the median lead time of its type. Capacity is not
// modelled, so this is the earliest finish if everything on a chain proceeds in order. The
// critical chain is the one that ends last: from that ticket back through the dependency
// that set each start.
func (in *Insights) schedule(a *Analysis, tl map[string][]Change) {
	// Tickets closed right after creation give zero medians; a bar needs a length, or every
	// chain ends at the same moment and none is critical.
	est := func(t *Ticket) time.Duration {
		if s := in.LeadBy[string(t.Type)]; s.N >= 3 {
			return max(s.P50, time.Hour)
		}
		if in.Lead.N > 0 {
			return max(in.Lead.P50, time.Hour)
		}
		return 24 * time.Hour
	}
	in.Basis = "median lead time per type"
	if in.Lead.N == 0 {
		in.Basis = "1 day per ticket (no closed tickets yet)"
	}
	unresolved := func(id string) bool { t, ok := a.ByID[id]; return ok && t.Status != Closed }
	// The chains of the tickets in view, followed into other scopes: their work sets our dates.
	involved := map[string]bool{}
	var pull func(id string)
	pull = func(id string) {
		if involved[id] {
			return
		}
		involved[id] = true
		for _, d := range a.ByID[id].Deps {
			if unresolved(d) {
				pull(d)
			}
		}
	}
	for _, t := range a.ByID {
		if !unresolved(t.ID) || !a.View.Shows(t) {
			continue
		}
		if slices.ContainsFunc(t.Deps, unresolved) {
			pull(t.ID)
		}
	}
	for _, t := range a.Critical {
		involved[t.ID] = true
	}
	slots := map[string]*Slot{}
	via := map[string]string{} // the dependency that ends last, which sets the start
	var place func(id string, depth int) time.Time
	place = func(id string, depth int) time.Time {
		if s, ok := slots[id]; ok {
			return s.End
		}
		t := a.ByID[id]
		d := est(t)
		slots[id] = &Slot{T: t, Start: in.Now, End: in.Now.Add(d), Estimate: d} // placeholder breaks cycles
		ready := in.Now
		if depth < 1000 {
			deps := slices.Clone(t.Deps)
			slices.Sort(deps)
			for _, dep := range deps {
				if !unresolved(dep) {
					continue
				}
				if end := place(dep, depth+1); end.After(ready) {
					ready, via[id] = end, dep
				}
			}
		}
		start, end := ready, ready.Add(d)
		if t.Status == InProgress || t.Status == InReview {
			ch := tl[id]
			began := ch[len(ch)-1].At
			for i := len(ch) - 1; i >= 0 && ch[i].S != Open; i-- {
				began = ch[i].At
			}
			// drawn from when it started; it cannot end before its dependencies, nor right now
			start = minTime(ready, began)
			end = maxTime(began.Add(d), maxTime(in.Now, ready).Add(d/4))
		}
		*slots[id] = Slot{T: t, Start: start, End: end, Estimate: d}
		return end
	}
	ids := make([]string, 0, len(involved))
	for id := range involved {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		place(id, 0)
	}
	// The finish and the critical chain are those of the wanted work: a chain that ends in
	// work put off (optional, later) or left under a closed epic does not set the finish.
	wanted := func(id string) bool { return a.Wanted(a.ByID[id]) }
	if !slices.ContainsFunc(ids, wanted) {
		wanted = func(string) bool { return true }
	}
	last := ""
	for _, id := range ids {
		if s := slots[id]; wanted(id) && (last == "" || s.End.After(slots[last].End)) {
			last = id
		}
	}
	for id, n := last, 0; id != "" && n < len(ids); id, n = via[id], n+1 {
		slots[id].Critical = true
	}
	for id, s := range slots {
		in.Schedule = append(in.Schedule, *s)
		if wanted(id) || s.Critical {
			in.Finish = maxTime(in.Finish, s.End)
		}
	}
	rank := func(s Slot) int {
		switch {
		case s.Critical:
			return 0
		case wanted(s.T.ID):
			return 1
		}
		return 2
	}
	slices.SortFunc(in.Schedule, func(x, y Slot) int {
		return cmp.Or(cmp.Compare(rank(x), rank(y)), x.Start.Compare(y.Start), cmp.Compare(x.T.ID, y.T.ID))
	})
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
