// Package render formats tickets, log entries and analyses as terminal text, shared by the
// CLI and the monitor.
package render

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"gtix.dev/internal/ticket"
)

// DetailOpts says how much of the log Detail shows.
type DetailOpts struct {
	LogN  int  // newest entries to show, 0 = all
	Full  bool // whole entries, not cut after a few lines
	Width int  // wrap width, 0 = 100
	// Since counts the commits on the current branch after a commit (-1: not on it); nil
	// leaves the count out.
	Since func(sha string) int
}

// clock is the time the log's ages count from: time.Now, pinned by the tests.
var clock = time.Now

// at describes the code commit an entry recorded: "at 1a2b3c4d5e6f, 2 uncommitted files".
func at(e ticket.Entry, since func(string) int) string {
	if len(e.Commit) < 12 {
		return ""
	}
	s := "at " + e.Commit[:12]
	if e.Dirty > 0 {
		s += fmt.Sprintf(", %d uncommitted file(s)", e.Dirty)
	}
	if since != nil {
		switch n := since(e.Commit); {
		case n == 1:
			s += ", 1 commit since"
		case n > 1:
			s += fmt.Sprintf(", %d commits since", n)
		}
	}
	return s
}

// entryLines is how many wrapped lines of one log entry show unless Full.
const entryLines = 6

// Detail renders a ticket for reading in a terminal.
func Detail(t *ticket.Ticket, a *ticket.Analysis, log []ticket.Entry, o DetailOpts) string {
	width := o.Width
	if width <= 0 {
		width = 100
	}
	var b strings.Builder
	w := func(format string, v ...any) { fmt.Fprintf(&b, format, v...) }
	detailHeader(w, t)
	detailRelations(w, t, a)
	detailText(w, t, log, o)
	detailLinks(w, log)
	detailHandoff(w, log, o, width)
	detailLog(w, t, log, o, width)
	return b.String()
}

// detailHeader writes the id and title, the fields and the dates.
func detailHeader(w func(format string, v ...any), t *ticket.Ticket) {
	w("%s  %s\n", t.ID, t.Title)
	w("%s · %s · %s", t.Status, t.PriorityLabel(), t.Type)
	if t.Assignee != "" {
		w(" · @%s", t.Assignee)
	}
	if t.Branch != "" {
		w(" · ⎇ %s", t.Branch)
	}
	if t.Reviewer != "" {
		w(" · reviewer %s", t.Reviewer)
	}
	w("\ncreated %s · updated %s", t.Created.Local().Format(ticket.TimeLayout), t.Updated.Local().Format(ticket.TimeLayout))
	if !t.ClosedAt.IsZero() {
		w(" · closed %s", t.ClosedAt.Local().Format(ticket.TimeLayout))
	}
	w("\n")
	if t.Scope != "" {
		w("scope: %s\n", t.Scope)
	}
	if len(t.Labels) > 0 {
		w("labels: %s\n", strings.Join(t.Labels, ", "))
	}
}

// detailRelations writes the parent, the dependencies both ways and the children.
func detailRelations(w func(format string, v ...any), t *ticket.Ticket, a *ticket.Analysis) {
	ref := func(id string) string {
		if r, ok := a.ByID[id]; ok {
			return fmt.Sprintf("%s [%s] %s%s", id, r.Status, r.Title, ScopeTag(r, a.View))
		}
		return id + " (missing)"
	}
	if t.Parent != "" {
		w("parent: %s\n", ref(t.Parent))
	}
	if len(t.Deps) > 0 {
		w("depends on:\n")
		for _, d := range t.Deps {
			w("  %s\n", ref(d))
		}
	}
	if deps := a.Dependents(t.ID); len(deps) > 0 {
		w("blocks:\n")
		for _, d := range deps {
			w("  %s\n", ref(d.ID))
		}
	}
	if kids := a.Children(t.ID); len(kids) > 0 {
		w("children:\n")
		for _, k := range kids {
			w("  %s\n", ref(k.ID))
		}
	}
}

// detailText writes the description, the acceptance criteria and where the work started.
func detailText(w func(format string, v ...any), t *ticket.Ticket, log []ticket.Entry, o DetailOpts) {
	if t.Description != "" {
		w("\n%s\n", t.Description)
	}
	if t.Acceptance != "" {
		w("\nAcceptance criteria:\n%s\n", strings.TrimRight(t.Acceptance, "\n"))
	}
	if s := ticket.Started(log); s != nil && t.Status != ticket.Closed && t.Status != ticket.Open {
		if where := at(*s, o.Since); where != "" {
			w("started %s by %s, %s\n", s.TS.Local().Format(ticket.TimeLayout), s.Actor, where)
		}
	}
}

// detailLinks writes the linked commits, PRs and URLs.
func detailLinks(w func(format string, v ...any), log []ticket.Entry) {
	if links := Links(log); len(links) > 0 {
		w("\nLinks:\n")
		for _, l := range links {
			w("  %s\n", l)
		}
	}
}

// detailHandoff writes the last handoff, every item whole.
func detailHandoff(w func(format string, v ...any), log []ticket.Entry, o DetailOpts, width int) {
	if h := LastHandoff(log); h != nil {
		where := at(*h, o.Since)
		if where != "" {
			where = ", " + where
		}
		w("\nLast handoff (%s, %s%s):\n", h.Actor, h.TS.Local().Format(ticket.TimeLayout), where)
		for _, sec := range h.Handoff.Sections() {
			for _, it := range sec.Items {
				lines := wrap(it, max(30, width-12)) // whole: it is what the next session reads
				for i, l := range lines {
					name := sec.Name
					if i > 0 {
						name = ""
					}
					w("  %-9s %s\n", name, l)
				}
			}
		}
	}
}

// detailLog writes the log, the newest o.LogN entries, long ones cut unless o.Full.
func detailLog(w func(format string, v ...any), t *ticket.Ticket, log []ticket.Entry, o DetailOpts, width int) {
	if len(log) > 0 {
		shown := log
		if o.LogN > 0 && len(shown) > o.LogN {
			shown = shown[len(shown)-o.LogN:]
		}
		if len(shown) < len(log) {
			w("\nLog (newest %d of %d; show %s -n 0 for all):\n", len(shown), len(log), t.ID)
		} else {
			w("\nLog (%d):\n", len(log))
		}
		cut := false
		for _, e := range shown {
			head := entryHead(e, clock())
			lines := wrap(EntryMsg(e), max(30, width-2-len([]rune(head))))
			if !o.Full && len(lines) > entryLines {
				lines = append(lines[:entryLines-1], fmt.Sprintf("… %d more lines", len(lines)-entryLines+1))
				cut = true
			}
			pad := strings.Repeat(" ", len([]rune(head)))
			for i, l := range lines {
				if i == 0 {
					w("  %s%s\n", head, l)
				} else {
					w("  %s%s\n", pad, l)
				}
			}
		}
		if cut {
			w("  (long entries are cut: show %s --full)\n", t.ID)
		}
	}
}

// Links are the commits, PRs and URLs linked to a ticket (gtix link), oldest first.
func Links(log []ticket.Entry) []string {
	var out []string
	for _, e := range log {
		if e.Kind == ticket.KindLink && e.Msg != "" && !slices.Contains(out, e.Msg) {
			out = append(out, e.Msg)
		}
	}
	return out
}

// wrap breaks text into lines of at most n runes, at spaces where it can.
func wrap(s string, n int) []string {
	var out []string
	for para := range strings.SplitSeq(s, "\n") {
		line := ""
		for word := range strings.FieldsSeq(para) {
			for len([]rune(word)) > n { // a word longer than the line
				if line != "" {
					out, line = append(out, line), ""
				}
				out, word = append(out, string([]rune(word)[:n])), string([]rune(word)[n:])
			}
			switch {
			case line == "":
				line = word
			case len([]rune(line))+1+len([]rune(word)) <= n:
				line += " " + word
			default:
				out, line = append(out, line), word
			}
		}
		if line != "" {
			out = append(out, line)
		}
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}

// LastHandoff returns the newest handoff entry of a log, or nil.
func LastHandoff(log []ticket.Entry) *ticket.Entry {
	for i := len(log) - 1; i >= 0; i-- {
		if log[i].Kind == ticket.KindHandoff && log[i].Handoff != nil {
			return &log[i]
		}
	}
	return nil
}

// EntryMsg is the one-line message of a log entry: status moves, handoff counts, or text.
func EntryMsg(e ticket.Entry) string {
	msg := e.Msg
	switch {
	case e.Kind == ticket.KindStatus || (e.Kind == ticket.KindReview && e.To != ""):
		msg = strings.TrimSpace(fmt.Sprintf("%s → %s  %s", e.From, e.To, msg))
	case e.Kind == ticket.KindHandoff && e.Handoff != nil:
		var counts []string
		for _, sec := range e.Handoff.Sections() {
			counts = append(counts, fmt.Sprintf("%s %d", sec.Name, len(sec.Items)))
		}
		msg = strings.Join(counts, " · ")
	}
	return strings.Join(strings.Fields(msg), " ")
}

// entryHead is what precedes a log entry's message: its age, the actor in ten columns and
// the kind in eight.
func entryHead(e ticket.Entry, now time.Time) string {
	return fmt.Sprintf("%4s ago  %-10s %-8s ", ticket.Age(now.Sub(e.TS)), ticket.Shorten(e.Actor, 10), e.Kind)
}

// Bottlenecks lists up to n unresolved tickets that unblock the most others.
func Bottlenecks(a *ticket.Analysis, n int) []string {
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

// ScopeTag marks a ticket's scope after its line: always for a ticket outside an active
// view (another team's work), and for scoped tickets when every scope is shown.
func ScopeTag(t *ticket.Ticket, v ticket.View) string {
	switch {
	case v.Active() && !v.Shows(t):
		return "  ◇" + ticket.ScopeLabel(t)
	case !v.Active() && t.Scope != "":
		return "  ◇" + t.Scope
	}
	return ""
}

// Line renders a ticket as one line: P1 gt-1a2b3c [in_progress] title  @actor #labels
func Line(t *ticket.Ticket) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s [%s] %s", t.PriorityLabel(), t.ID, t.Status, t.Title)
	if t.Type != ticket.TypeTask {
		fmt.Fprintf(&b, "  (%s)", t.Type)
	}
	if t.Assignee != "" {
		fmt.Fprintf(&b, "  @%s", t.Assignee)
	}
	if len(t.Labels) > 0 {
		fmt.Fprintf(&b, "  #%s", strings.Join(t.Labels, " #"))
	}
	return b.String()
}
