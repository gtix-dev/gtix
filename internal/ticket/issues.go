package ticket

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// An Issue is something in the tickets that wants fixing: a warning with the tickets it is
// about and commands that would fix it (alternatives: one is enough; <ticket> stands for
// each of the tickets after the first). Safe issues can be fixed without asking anyone; the
// rest need a decision of whoever owns the work.
type Issue struct {
	Kind    string   `json:"kind"`
	Tickets []string `json:"tickets"`
	Message string   `json:"message"`
	Fixes   []string `json:"fixes,omitempty"`
	Safe    bool     `json:"safe"`
}

// Kinds of Issue.
const (
	IssueMissingDep    = "missing-dep"
	IssueMissingParent = "missing-parent"
	IssueStale         = "stale"
	IssueClosedEpic    = "closed-epic"
	IssueWaitsOnLater  = "waits-on-later"
	IssuePriority      = "priority-inversion"
	IssueCycle         = "cycle"
)

// warn records an issue, and its message among the warnings.
func (a *Analysis) warn(is Issue) {
	a.Issues = append(a.Issues, is)
	a.Warnings = append(a.Warnings, is.Message)
}

// quote makes s one shell word.
func quote(s string) string {
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !(r == '-' || r == '_' || r == '.' || r == ',' || r == ':' || r == '/' || r == '#' || r == '@' ||
			r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	}) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func cmdLine(args ...string) string {
	q := make([]string, len(args))
	for i, s := range args {
		switch { // a placeholder for the one running it to fill in
		case strings.HasPrefix(s, "<") && strings.Contains(s, " "):
			q[i] = `"` + s + `"`
		case strings.HasPrefix(s, "<"):
			q[i] = s
		default:
			q[i] = quote(s)
		}
	}
	return "gtix.dev " + strings.Join(q, " ")
}

// takeUp is the fix for a put-off ticket that wanted work waits on: drop the "not now"
// labels where they are (on it or on the epic above it that put it off).
func (a *Analysis) takeUp(t *Ticket) string {
	at := t
	if !IsLater(t) {
		a.ancestors(t, func(p *Ticket) bool {
			if IsLater(p) {
				at = p
				return true
			}
			return false
		})
	}
	keep := slices.DeleteFunc(slices.Clone(at.Labels), func(l string) bool { return IsLater(&Ticket{Labels: []string{l}}) })
	return cmdLine("update", at.ID, "-l", strings.Join(keep, ","))
}

// cycleIssue describes a ticket in a dependency cycle: dropping one of its dependencies on
// the cycle breaks it.
func (a *Analysis) cycleIssue(msg string) Issue {
	id, _, _ := strings.Cut(msg, " ")
	is := Issue{Kind: IssueCycle, Tickets: []string{id}, Message: msg}
	if t := a.ByID[id]; t != nil {
		for _, d := range t.Deps {
			if dt := a.ByID[d]; dt != nil && dt.Status != Closed {
				is.Fixes = append(is.Fixes, cmdLine("dep", "rm", id, d))
			}
		}
	}
	return is
}

func prio(p int) string { return "P" + strconv.Itoa(p) }

func issueStale(t *Ticket, idle string) Issue {
	return Issue{Kind: IssueStale, Tickets: []string{t.ID},
		Message: fmt.Sprintf("%s in progress with no activity for %s", t.ID, idle),
		Fixes: []string{
			cmdLine("handoff", t.ID, "--done", "<what is done>", "--remaining", "<what remains>") + " && " + cmdLine("stop", t.ID, "-r", "<why>"),
			cmdLine("review", t.ID),
			cmdLine("log", t.ID, "<progress>"),
		}}
}
