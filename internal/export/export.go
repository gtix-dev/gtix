// Package export writes tickets out of gtix: JSON that gtix import reads back, and Markdown
// and a static HTML page for people who do not use the terminal. Every format is a pure function of the tickets, their logs and the
// analysis, so the output depends on nothing but its input (and the time it is given).
package export

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"gtix.dev/internal/ticket"
)

// Formats are the names --format accepts.
var Formats = []string{"json", "md", "html"}

// Data is what an export is made of.
type Data struct {
	Project   string                    // the name in the title of the md and html documents
	Generated time.Time                 // when the export was made, shown in md and html
	Tickets   []*ticket.Ticket          // the tickets to export, in any order
	Logs      map[string][]ticket.Entry // each ticket's log, oldest first
	// Analysis is the analysis of the whole plan (restricted to the view, as loadView gives
	// it): readiness, blocking, the critical path and epic progress come from it, so a
	// ticket waiting on work that is not exported is still shown as blocked. Nil analyses
	// the exported tickets alone.
	Analysis *ticket.Analysis
}

func (d *Data) analysis() *ticket.Analysis {
	if d.Analysis == nil {
		d.Analysis = ticket.Analyze(d.Tickets, nil, 0, d.Generated)
	}
	return d.Analysis
}

// Write writes d in format (one of Formats).
func Write(w io.Writer, format string, d Data) error {
	switch format {
	case "json":
		return JSON(w, d)
	case "md", "markdown":
		return Markdown(w, d)
	case "html":
		return HTML(w, d)
	}
	return fmt.Errorf("unknown format %q (want one of %s)", format, strings.Join(Formats, ", "))
}

// byCreated is the order of the data formats: oldest first, so a re-export of the same
// store gives the same file.
func byCreated(ts []*ticket.Ticket) []*ticket.Ticket {
	out := slices.Clone(ts)
	slices.SortStableFunc(out, func(x, y *ticket.Ticket) int {
		return cmp.Or(x.Created.Compare(y.Created), cmp.Compare(x.ID, y.ID))
	})
	return out
}

// Record is one ticket of the JSON export: every field as --json prints it, and its whole
// log. It is the shape gtix import reads. (It embeds ticket.JSON, not ticket.Ticket, whose
// MarshalJSON would be promoted and drop the log.)
type Record struct {
	ticket.JSON
	Log []ticket.Entry `json:"log"`
}

// JSON writes an indented array of Records, oldest ticket first.
func JSON(w io.Writer, d Data) error {
	out := []Record{}
	for _, t := range byCreated(d.Tickets) {
		log := d.Logs[t.ID]
		if log == nil {
			log = []ticket.Entry{}
		}
		out = append(out, Record{JSON: t.JSON(), Log: log})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false) // a title with < or & stays readable
	return enc.Encode(out)
}

// group is one section of the md and html documents. Count is how many tickets of the view
// have its status, listed or not: closed tickets left out of the export still count.
type group struct {
	Key, Title string
	Tickets    []*ticket.Ticket
	Count      int
}

// Unlisted is how many tickets the section counts but the export leaves out.
func (g group) Unlisted() int { return g.Count - len(g.Tickets) }

// total is how many tickets the sections count.
func total(gs []group) int {
	n := 0
	for _, g := range gs {
		n += g.Count
	}
	return n
}

// groupKeys are the sections in the order they are shown.
var groupKeys = []struct{ key, title string }{
	{"in_progress", "In progress"}, {"in_review", "In review"}, {"open", "Open"},
	{"blocked", "Blocked"}, {"closed", "Closed"},
}

// waitsOn lists the unresolved dependencies of t (from the whole plan), by priority.
func waitsOn(a *ticket.Analysis, t *ticket.Ticket) []*ticket.Ticket {
	var out []*ticket.Ticket
	for _, id := range t.Deps {
		if d := a.ByID[id]; d != nil && d.Status != ticket.Closed {
			out = append(out, d)
		}
	}
	return out
}

// groups puts each ticket in exactly one section: in progress, in review and closed by
// status; an open ticket waiting on unfinished work is blocked, any other open ticket
// (ready work first, best first, then epics and the rest) is open. Empty sections are kept,
// so the documents always have the same outline.
func groups(d *Data) []group {
	a := d.analysis()
	rank := map[string]int{}
	for i, t := range a.Ready {
		rank[t.ID] = i
	}
	by := map[string][]*ticket.Ticket{}
	for _, t := range d.Tickets {
		key := string(t.Status)
		if t.Status == ticket.Open && len(waitsOn(a, t)) > 0 {
			key = "blocked"
		}
		by[key] = append(by[key], t)
	}
	prio := func(x, y *ticket.Ticket) int {
		return cmp.Or(cmp.Compare(x.Priority, y.Priority), x.Created.Compare(y.Created), cmp.Compare(x.ID, y.ID))
	}
	var out []group
	for _, k := range groupKeys {
		ts := by[k.key]
		switch k.key {
		case "open":
			slices.SortStableFunc(ts, func(x, y *ticket.Ticket) int {
				rx, okx := rank[x.ID]
				ry, oky := rank[y.ID]
				switch {
				case okx && oky:
					return cmp.Compare(rx, ry)
				case okx != oky: // ready work first
					if okx {
						return -1
					}
					return 1
				}
				return prio(x, y)
			})
		case "closed": // the newest first
			slices.SortStableFunc(ts, func(x, y *ticket.Ticket) int {
				return cmp.Or(y.ClosedAt.Compare(x.ClosedAt), cmp.Compare(x.ID, y.ID))
			})
		default:
			slices.SortStableFunc(ts, prio)
		}
		n := len(ts)
		if k.key == "closed" { // the analysis counts the closed tickets of the view, listed or not
			n = max(n, a.Counts[ticket.Closed])
		}
		out = append(out, group{Key: k.key, Title: k.title, Tickets: ts, Count: n})
	}
	return out
}

// isReady reports whether t is in the analysis' ready list.
func isReady(a *ticket.Analysis, t *ticket.Ticket) bool {
	return slices.ContainsFunc(a.Ready, func(r *ticket.Ticket) bool { return r.ID == t.ID })
}
