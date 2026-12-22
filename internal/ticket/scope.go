package ticket

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// View is the part of the plan one person works on: the tickets of one scope (a feature),
// or everything. It only decides what is shown; dependencies, readiness and chains are
// always computed over the whole plan.
type View struct {
	Scope string // "" when no scope is set: everything is shown
	All   bool   // show every ticket, scoped or not, even when a scope is set
}

// NoScope as a view's scope selects the unscoped tickets, e.g. to sort them into scopes.
const NoScope = "-"

// Active reports whether the view hides anything.
func (v View) Active() bool { return v.Scope != "" && !v.All }

// Shows reports whether t is in the view. Unscoped tickets are only in an inactive view, or
// in the NoScope view.
func (v View) Shows(t *Ticket) bool {
	if t == nil {
		return false
	}
	if !v.Active() {
		return true
	}
	if v.Scope == NoScope {
		return t.Scope == ""
	}
	return t.Scope == v.Scope
}

// Name is the scope a new ticket created in this view joins ("" for none).
func (v View) Name() string {
	if v.Scope == NoScope {
		return ""
	}
	return v.Scope
}

// ScopeTitle names a scope for display: "(unscoped)" for NoScope and "".
func ScopeTitle(name string) string {
	if name == "" || name == NoScope {
		return "(unscoped)"
	}
	return name
}

// ScopeLabel names a ticket's scope for display, "unscoped" for none.
func ScopeLabel(t *Ticket) string {
	if t.Scope == "" {
		return "unscoped"
	}
	return t.Scope
}

// Edge is a dependency: From waits on To.
type Edge struct{ From, To *Ticket }

// In returns the analysis restricted to a view. The lists hold only tickets in the view;
// ByID, Unblocks and the readiness of every ticket still come from the whole plan, so a
// ticket waiting on another team's work is never shown as ready. The critical path is the
// longest chain ending in the view and may pass through tickets outside it.
func (a *Analysis) In(v View) *Analysis {
	out := *a
	out.View = v
	if !v.Active() {
		return &out
	}
	keep := func(ts []*Ticket) []*Ticket {
		var r []*Ticket
		for _, t := range ts {
			if v.Shows(t) {
				r = append(r, t)
			}
		}
		return r
	}
	out.Ready, out.Active, out.Review = keep(a.Ready), keep(a.Active), keep(a.Review)
	out.Blocked, out.Epics = nil, nil
	for _, b := range a.Blocked {
		if v.Shows(b.T) {
			out.Blocked = append(out.Blocked, b)
		}
	}
	for _, e := range a.Epics {
		if v.Shows(e.T) {
			out.Epics = append(out.Epics, e)
		}
	}
	out.Counts, out.Total = map[Status]int{}, 0
	for _, t := range a.sorted {
		if v.Shows(t) {
			out.Counts[t.Status]++
			out.Total++
		}
	}
	out.Hidden = a.Total - out.Total
	out.Warnings, out.Issues = nil, nil
	for _, is := range a.Issues { // those about a ticket of the view
		if t, ok := a.ByID[is.Tickets[0]]; !ok || v.Shows(t) {
			out.Issues = append(out.Issues, is)
			out.Warnings = append(out.Warnings, is.Message)
		}
	}
	out.Critical, _ = criticalPath(a.sorted, a.ByID, a.unresolved, func(t *Ticket) bool { return v.Shows(t) && a.Wanted(t) })
	out.WaitsOn, out.NeededBy = nil, nil
	for _, t := range a.sorted {
		if t.Status == Closed {
			continue
		}
		for _, dt := range a.UnresolvedDeps(t) {
			if v.Shows(t) == v.Shows(dt) {
				continue
			}
			if v.Shows(t) {
				out.WaitsOn = append(out.WaitsOn, Edge{t, dt})
			} else {
				out.NeededBy = append(out.NeededBy, Edge{t, dt})
			}
		}
	}
	return &out
}

// ScopeStat is one scope of the plan as the scopes view shows it. Name is "" for the
// unscoped tickets. BlocksUs counts dependencies of the current scope's unresolved tickets on
// unresolved tickets of this one; WaitsOnUs the other way round.
type ScopeStat struct {
	Name                  string
	Counts                map[Status]int
	Total, Ready, Blocked int
	BlocksUs, WaitsOnUs   int
	Last                  time.Time // newest activity of its tickets
}

// Pct is the share of closed tickets, 0..100.
func (s ScopeStat) Pct() int { return Percent(s.Counts[Closed], s.Total) }

// ScopeStats summarizes every scope of a whole-plan analysis, named scopes by name and the
// unscoped tickets last; dependency counts are relative to the scope current (a name, NoScope
// or "").
func ScopeStats(a *Analysis, last map[string]time.Time, current string) []ScopeStat {
	by := map[string]*ScopeStat{}
	get := func(name string) *ScopeStat {
		if by[name] == nil {
			by[name] = &ScopeStat{Name: name, Counts: map[Status]int{}}
		}
		return by[name]
	}
	for _, t := range a.sorted {
		s := get(t.Scope)
		s.Counts[t.Status]++
		s.Total++
		if l := last[t.ID]; l.After(s.Last) {
			s.Last = l
		}
	}
	for _, t := range a.Ready {
		get(t.Scope).Ready++
	}
	for _, b := range a.Blocked {
		get(b.T.Scope).Blocked++
	}
	if current != "" {
		cur := current
		if cur == NoScope {
			cur = ""
		}
		for _, t := range a.sorted {
			if t.Status == Closed {
				continue
			}
			for _, dt := range a.UnresolvedDeps(t) {
				if dt.Scope == t.Scope {
					continue
				}
				switch {
				case t.Scope == cur:
					get(dt.Scope).BlocksUs++
				case dt.Scope == cur:
					get(t.Scope).WaitsOnUs++
				}
			}
		}
	}
	var out []ScopeStat
	for _, s := range by {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(x, y ScopeStat) int { return compareScopes(x.Name, y.Name) })
	return out
}

// CompareScopes orders scope names as ScopeStats does: by name, the unscoped ("") last.
func CompareScopes(x, y string) int { return compareScopes(x, y) }

// compareScopes orders scope names: by name, the unscoped ("") last.
func compareScopes(x, y string) int {
	if (x == "") != (y == "") {
		if x == "" {
			return 1
		}
		return -1
	}
	return strings.Compare(x, y)
}

// ScopeCount is one scope of the plan with its ticket counts.
type ScopeCount struct {
	Name  string `json:"name"` // "" for unscoped tickets
	Open  int    `json:"open"`
	Total int    `json:"total"`
}

// Scopes counts the tickets per scope, by name; unscoped tickets come last.
func Scopes(ts []*Ticket) []ScopeCount {
	by := map[string]*ScopeCount{}
	for _, t := range ts {
		c := by[t.Scope]
		if c == nil {
			c = &ScopeCount{Name: t.Scope}
			by[t.Scope] = c
		}
		c.Total++
		if t.Status != Closed {
			c.Open++
		}
	}
	var out []ScopeCount
	for _, c := range by {
		out = append(out, *c)
	}
	slices.SortFunc(out, func(x, y ScopeCount) int { return compareScopes(x.Name, y.Name) })
	return out
}

// ValidateScope checks a scope name: letters, digits, dot, dash, underscore and slash.
func ValidateScope(name string) error {
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsFunc(name, func(r rune) bool {
		return !(r == '.' || r == '-' || r == '_' || r == '/' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	}) {
		return fmt.Errorf("invalid scope %q (letters, digits, . - _ /)", name)
	}
	return nil
}
