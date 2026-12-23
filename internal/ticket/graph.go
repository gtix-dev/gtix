package ticket

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Blocked is a non-closed ticket together with the unresolved tickets it waits on.
type Blocked struct {
	T  *Ticket
	By []*Ticket
}

// Epic is a container ticket with its descendant progress.
type Epic struct {
	T                          *Ticket
	Total, Closed, Active, Rev int
}

// Pct is the share of closed descendants, 0..100.
func (e Epic) Pct() int { return Percent(e.Closed, e.Total) }

// Percent is part's share of total, 0..100, rounded down; 0 when total is 0.
func Percent(part, total int) int {
	if total == 0 {
		return 0
	}
	return part * 100 / total
}

// Analysis is everything the CLI queries and the monitor derive from a set of tickets.
type Analysis struct {
	ByID   map[string]*Ticket
	Counts map[Status]int
	Total  int
	Ready  []*Ticket       // open, not an epic, every dep closed; best first, strays last
	Strays map[string]bool // not closed, but a ticket above it is: left behind, wants a decision
	Later  map[string]bool // put off: a "not now" label on it or on an epic above it
	// Effective is the priority a ticket is ranked by: its own, or the highest of the work
	// that waits on it (InheritedFrom names that ticket).
	Effective     map[string]int
	InheritedFrom map[string]string
	Active        []*Ticket // in_progress
	Review        []*Ticket // in_review
	Blocked       []Blocked // non-closed with at least one unresolved dep
	Critical      []*Ticket // longest chain of unresolved deps: first to do ... last
	Unblocks      map[string]int
	Epics         []Epic
	Warnings      []string
	Issues        []Issue // the warnings, with the tickets and the commands that fix them

	// Set by In: the view the lists above are restricted to, and its boundary.
	View     View
	Hidden   int    // tickets outside the view
	WaitsOn  []Edge // in the view, waiting on an unresolved ticket outside it
	NeededBy []Edge // outside the view, waiting on an unresolved ticket in it

	sorted     []*Ticket
	unresolved func(string) bool
}

// Next is the single best ticket to pick up, or nil.
func (a *Analysis) Next() *Ticket {
	if len(a.Ready) == 0 {
		return nil
	}
	return a.Ready[0]
}

// Dependents lists the tickets that depend directly on id.
func (a *Analysis) Dependents(id string) []*Ticket {
	var out []*Ticket
	for _, t := range a.ByID {
		if slices.Contains(t.Deps, id) {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, ByPriority)
	return out
}

// Children lists the tickets whose parent is id, by id.
func (a *Analysis) Children(id string) []*Ticket {
	var out []*Ticket
	for _, t := range a.ByID {
		if t.Parent == id {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(x, y *Ticket) int { return cmp.Compare(x.ID, y.ID) })
	return out
}

// DefaultStale is how long in-progress work may go without activity before it is called
// stale, unless --stale says otherwise.
const DefaultStale = 72 * time.Hour

// Analyze derives queue, graph and progress views. lastActivity may be nil; when given, an
// in_progress ticket whose last activity is older than stale is reported as a warning.
func Analyze(ts []*Ticket, lastActivity map[string]time.Time, stale time.Duration, now time.Time) *Analysis {
	a := &Analysis{ByID: make(map[string]*Ticket, len(ts)), Counts: map[Status]int{}, Unblocks: map[string]int{}, Strays: map[string]bool{},
		Later: map[string]bool{}, Effective: map[string]int{}, InheritedFrom: map[string]string{}}
	for _, t := range ts {
		a.ByID[t.ID] = t
		a.Counts[t.Status]++
	}
	a.Total = len(ts)
	sorted := slices.Clone(ts)
	slices.SortFunc(sorted, func(x, y *Ticket) int { return cmp.Compare(x.ID, y.ID) })

	unresolved := func(id string) bool {
		d, ok := a.ByID[id]
		return ok && d.Status != Closed
	}
	a.unresolved = unresolved

	dependents := a.references(sorted)
	for _, t := range sorted {
		if t.Status != Closed {
			a.Unblocks[t.ID] = countReach(t.ID, dependents)
		}
	}
	strayUnder, strayAll := a.classify(sorted, lastActivity, stale, now)
	a.closedParents(sorted, strayUnder, strayAll)
	a.rank(sorted, dependents)
	a.sortReady()
	slices.SortStableFunc(a.Active, ByPriority)
	slices.SortStableFunc(a.Review, ByPriority)
	slices.SortStableFunc(a.Blocked, func(x, y Blocked) int { return ByPriority(x.T, y.T) })

	a.sorted = sorted
	var cycles []string
	a.Critical, cycles = criticalPath(sorted, a.ByID, unresolved, a.Wanted)
	for _, w := range cycles {
		a.warn(a.cycleIssue(w))
	}
	a.Epics = epics(sorted, a.ByID)
	return a
}

// references reports dependencies and parents that do not exist, and returns the reverse
// edges among unresolved tickets (dependency -> the tickets waiting on it), for the unblock
// counts.
func (a *Analysis) references(sorted []*Ticket) map[string][]string {
	dependents := map[string][]string{}
	for _, t := range sorted {
		for _, d := range t.Deps {
			if _, ok := a.ByID[d]; !ok {
				a.warn(Issue{Kind: IssueMissingDep, Tickets: []string{t.ID}, Safe: true,
					Message: fmt.Sprintf("%s depends on missing %s", t.ID, d), Fixes: []string{cmdLine("dep", "rm", t.ID, d)}})
				continue
			}
			if t.Status != Closed && a.unresolved(d) {
				dependents[d] = append(dependents[d], t.ID)
			}
		}
		if t.Parent != "" {
			if _, ok := a.ByID[t.Parent]; !ok {
				a.warn(Issue{Kind: IssueMissingParent, Tickets: []string{t.ID}, Safe: true,
					Message: fmt.Sprintf("%s has missing parent %s", t.ID, t.Parent), Fixes: []string{cmdLine("update", t.ID, "--parent", "-")}})
			}
		}
	}
	return dependents
}

// classify sorts the tickets into blocked, ready, active and in review, finds work left under
// a closed ticket (strays) and reports stale work. It returns, per closed ticket, the
// unfinished tickets directly under it and how many there are below it in all.
func (a *Analysis) classify(sorted []*Ticket, lastActivity map[string]time.Time, stale time.Duration,
	now time.Time) (strayUnder map[string][]string, strayAll map[string]int) {
	strayUnder, strayAll = map[string][]string{}, map[string]int{}
	for _, t := range sorted {
		by := a.UnresolvedDeps(t)
		if t.Status != Closed {
			if above := a.closedAncestor(t); above != nil {
				a.Strays[t.ID] = true
				strayAll[above.ID]++
				if t.Parent == above.ID { // fixing those fixes the ones below them
					strayUnder[above.ID] = append(strayUnder[above.ID], t.ID)
				}
			}
		}
		switch {
		case t.Status == Closed:
		case len(by) > 0:
			a.Blocked = append(a.Blocked, Blocked{T: t, By: by})
		case t.Status == Open && t.Type != TypeEpic:
			a.Ready = append(a.Ready, t)
		}
		switch t.Status {
		case InProgress:
			a.Active = append(a.Active, t)
		case InReview:
			a.Review = append(a.Review, t)
		}
		if t.Status == InProgress && lastActivity != nil && stale > 0 {
			if last, ok := lastActivity[t.ID]; ok && now.Sub(last) > stale {
				a.warn(issueStale(t, Age(now.Sub(last))))
			}
		}
	}
	return strayUnder, strayAll
}

// closedParents reports each closed ticket with unfinished work under it.
func (a *Analysis) closedParents(sorted []*Ticket, strayUnder map[string][]string, strayAll map[string]int) {
	for _, t := range sorted {
		if under := strayUnder[t.ID]; len(under) > 0 {
			what := t.Type
			if what == "" {
				what = "ticket"
			}
			n := fmt.Sprintf("%d unfinished ticket(s) directly under it", len(under))
			if more := strayAll[t.ID] - len(under); more > 0 {
				n += fmt.Sprintf(" (%d more below those)", more)
			}
			is := Issue{Kind: IssueClosedParent, Tickets: append([]string{t.ID}, under...),
				Message: fmt.Sprintf("%s (%s) is closed with %s: give them a new parent or close them", t.ID, what, n),
				Fixes: []string{cmdLine("reopen", t.ID),
					cmdLine("close", "<ticket>", "-r", "<why it is no longer needed>"),
					cmdLine("update", "<ticket>", "--parent", "<open epic>")}}
			a.warn(is)
		}
	}
}

// sortReady orders the ready work: work put off, then work left under a closed ticket (epic
// or parent), last; then the effective priority, work of an epic in progress, the earlier
// milestone, how much finishing it unblocks, and age.
func (a *Analysis) sortReady() {
	tier := func(t *Ticket) int {
		switch {
		case a.Strays[t.ID]:
			return 2
		case a.Later[t.ID]:
			return 1
		}
		return 0
	}
	slices.SortStableFunc(a.Ready, func(x, y *Ticket) int {
		return cmp.Or(cmp.Compare(tier(x), tier(y)), cmp.Compare(a.Effective[x.ID], a.Effective[y.ID]),
			cmp.Compare(a.activeAbove(y), a.activeAbove(x)), cmp.Compare(Milestone(x), Milestone(y)),
			cmp.Compare(a.Unblocks[y.ID], a.Unblocks[x.ID]), x.Created.Compare(y.Created))
	})
}

// LabelDeferred is the label gtix defer puts on a ticket.
const LabelDeferred = "deferred"

// laterLabels put a ticket off: ready ranks it after the work that is wanted now. A label
// that ends in "-later" counts too (search-later).
var laterLabels = []string{LabelDeferred, "optional", "later", "someday", "icebox", "wontfix", "parked"}

// IsLater reports whether a ticket itself carries a "not now" label.
func IsLater(t *Ticket) bool { return slices.ContainsFunc(t.Labels, IsLaterLabel) }

// IsLaterLabel reports whether label puts a ticket off.
func IsLaterLabel(label string) bool {
	l := strings.ToLower(label)
	return slices.Contains(laterLabels, l) || strings.HasSuffix(l, "-later")
}

var milestoneLabel = regexp.MustCompile(`(?i)(?:^|[-_])m(\d+)$`)

// Milestone is the number of a milestone label (m1, lumen-m2), lowest if several, or a
// large number for none.
func Milestone(t *Ticket) int {
	best := 1 << 30
	for _, l := range t.Labels {
		if m := milestoneLabel.FindStringSubmatch(l); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				best = min(best, n)
			}
		}
	}
	return best
}

// ancestors walks t's parents, nearest first, stopping at a cycle.
func (a *Analysis) ancestors(t *Ticket, fn func(*Ticket) bool) {
	seen := map[string]bool{t.ID: true}
	for p := a.ByID[t.Parent]; p != nil && !seen[p.ID]; p = a.ByID[p.Parent] {
		if fn(p) {
			return
		}
		seen[p.ID] = true
	}
}

// activeAbove is 1 when an epic or parent above t is in progress: work under way gets done
// before new work is started.
func (a *Analysis) activeAbove(t *Ticket) int {
	n := 0
	a.ancestors(t, func(p *Ticket) bool {
		if p.Status == InProgress {
			n = 1
		}
		return n == 1
	})
	return n
}

// rank sets Later, Effective and InheritedFrom, and warns about high priority work that
// waits on lower priority work. dependents are the reverse dependency edges among
// unresolved tickets.
func (a *Analysis) rank(sorted []*Ticket, dependents map[string][]string) {
	for _, t := range sorted {
		later := IsLater(t)
		a.ancestors(t, func(p *Ticket) bool { later = later || IsLater(p); return later })
		if later {
			a.Later[t.ID] = true
		}
	}
	wanted := a.Wanted
	for _, t := range sorted {
		if t.Status == Closed {
			continue
		}
		a.Effective[t.ID] = t.Priority
		seen := map[string]bool{t.ID: true}
		queue := slices.Clone(dependents[t.ID])
		for len(queue) > 0 {
			id := queue[0]
			queue = queue[1:]
			if seen[id] {
				continue
			}
			seen[id] = true
			if d := a.ByID[id]; d != nil && wanted(d) && d.Priority < a.Effective[t.ID] {
				a.Effective[t.ID], a.InheritedFrom[t.ID] = d.Priority, id
			}
			queue = append(queue, dependents[id]...)
		}
	}
	for _, t := range sorted {
		if !wanted(t) {
			continue
		}
		for _, id := range t.Deps {
			d := a.ByID[id]
			switch {
			case d == nil || d.Status == Closed:
			case a.Later[d.ID]:
				what := ""
				if d.Type == TypeEpic {
					what = "the epic "
				}
				a.warn(Issue{Kind: IssueWaitsOnLater, Tickets: []string{t.ID, d.ID},
					Message: fmt.Sprintf("%s waits on %s%s, which is put off: take it up, or drop the dependency", t.ID, what, d.ID),
					Fixes:   []string{a.takeUp(d), cmdLine("dep", "rm", t.ID, d.ID)}})
			case d.Priority > t.Priority:
				a.warn(Issue{Kind: IssuePriority, Tickets: []string{t.ID, d.ID},
					Message: fmt.Sprintf("%s (P%d) waits on %s (P%d): raise %s, or drop the dependency", t.ID, t.Priority, d.ID, d.Priority, d.ID),
					Fixes:   []string{cmdLine("update", d.ID, "-p", t.PriorityLabel()), cmdLine("dep", "rm", t.ID, d.ID)}})
			}
		}
	}
}

// Wanted reports whether a ticket is unfinished work that is wanted now: not put off and not
// left under a closed epic. The critical path and the forecast finish are taken over it.
func (a *Analysis) Wanted(t *Ticket) bool {
	return t.Status != Closed && !a.Later[t.ID] && !a.Strays[t.ID]
}

// closedAncestor is the nearest closed ticket among t's parents, or nil.
func (a *Analysis) closedAncestor(t *Ticket) *Ticket {
	seen := map[string]bool{t.ID: true}
	for p := a.ByID[t.Parent]; p != nil && !seen[p.ID]; p = a.ByID[p.Parent] {
		if p.Status == Closed {
			return p
		}
		seen[p.ID] = true
	}
	return nil
}

// UnresolvedDeps lists the unresolved tickets t depends on: known to the analysis and not closed.
func (a *Analysis) UnresolvedDeps(t *Ticket) []*Ticket {
	var out []*Ticket
	for _, id := range t.Deps {
		if d := a.ByID[id]; d != nil && d.Status != Closed {
			out = append(out, d)
		}
	}
	return out
}

// ByPriority orders tickets by priority, then the older first, then by id.
func ByPriority(x, y *Ticket) int {
	return cmp.Or(cmp.Compare(x.Priority, y.Priority), x.Created.Compare(y.Created), cmp.Compare(x.ID, y.ID))
}

func countReach(id string, edges map[string][]string) int {
	seen := map[string]bool{id: true}
	stack := []string{id}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, m := range edges[n] {
			if !seen[m] {
				seen[m] = true
				stack = append(stack, m)
			}
		}
	}
	return len(seen) - 1
}

// criticalPath finds the longest chain of unresolved tickets linked by deps, ending at a
// ticket for which last is true (any ticket when last is nil). A chain of one ticket is not a
// path, so the result is empty when no unresolved ticket waits on another.
func criticalPath(ts []*Ticket, byID map[string]*Ticket, unresolved func(string) bool, last func(*Ticket) bool) (chain []*Ticket, warnings []string) {
	const visiting = -1
	depth := map[string]int{}
	next := map[string]string{}
	cyclic := map[string]bool{}
	var visit func(id string) int
	visit = func(id string) int {
		switch d := depth[id]; {
		case d == visiting:
			cyclic[id] = true
			return 0
		case d > 0:
			return d
		}
		depth[id] = visiting
		best, bestDep := 0, ""
		for _, d := range byID[id].Deps {
			if !unresolved(d) {
				continue
			}
			if l := visit(d); l > best || (l == best && l > 0 && ByPriority(byID[d], byID[bestDep]) < 0) {
				best, bestDep = l, d
			}
		}
		depth[id] = best + 1
		if bestDep != "" {
			next[id] = bestDep
		}
		return best + 1
	}
	var head *Ticket
	for _, t := range ts {
		if t.Status == Closed || (last != nil && !last(t)) {
			continue
		}
		if d := visit(t.ID); head == nil || d > depth[head.ID] || (d == depth[head.ID] && ByPriority(t, head) < 0) {
			head = t
		}
	}
	for _, t := range ts {
		if cyclic[t.ID] {
			warnings = append(warnings, fmt.Sprintf("%s is part of a dependency cycle", t.ID))
		}
	}
	if head == nil || depth[head.ID] < 2 {
		return nil, warnings
	}
	seen := map[string]bool{}
	for id := head.ID; id != "" && !seen[id]; id = next[id] {
		seen[id] = true
		chain = append(chain, byID[id])
	}
	slices.Reverse(chain)
	return chain, warnings
}

func epics(ts []*Ticket, byID map[string]*Ticket) []Epic {
	children := map[string][]*Ticket{}
	for _, t := range ts {
		if t.Parent != "" {
			children[t.Parent] = append(children[t.Parent], t)
		}
	}
	var out []Epic
	for _, t := range ts {
		if t.Status == Closed || t.Type != TypeEpic { // epics only: a task's children show under it (+)
			continue
		}
		e := Epic{T: t}
		seen := map[string]bool{t.ID: true}
		stack := []string{t.ID}
		for len(stack) > 0 {
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for _, c := range children[n] {
				if seen[c.ID] {
					continue
				}
				seen[c.ID] = true
				stack = append(stack, c.ID)
				e.Total++
				switch c.Status {
				case Closed:
					e.Closed++
				case InProgress:
					e.Active++
				case InReview:
					e.Rev++
				}
			}
		}
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(x, y Epic) int { return ByPriority(x.T, y.T) })
	return out
}

// Age renders a duration compactly: 45s, 12m, 5h, 3d.
func Age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// Bottlenecks lists up to n unresolved tickets that unblock the most others.
func Bottlenecks(a *Analysis, n int) []string {
	var ids []string
	for id, u := range a.Unblocks {
		if u > 0 && a.View.Shows(a.ByID[id]) {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(x, y string) int {
		if d := a.Unblocks[y] - a.Unblocks[x]; d != 0 {
			return d
		}
		return strings.Compare(x, y)
	})
	return ids[:min(n, len(ids))]
}
