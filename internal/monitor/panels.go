// Package monitor is the rrplan dashboard: a live TUI and a plain one-shot snapshot that share
// the same panels.
package monitor

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/rrusinov/rrplan/internal/render"
	"github.com/rrusinov/rrplan/internal/store"
	"github.com/rrusinov/rrplan/internal/ticket"
)

var (
	cDim     = lipgloss.AdaptiveColor{Light: "245", Dark: "243"}
	cAccent  = lipgloss.AdaptiveColor{Light: "25", Dark: "75"}
	cOK      = lipgloss.AdaptiveColor{Light: "28", Dark: "78"}
	cWarn    = lipgloss.AdaptiveColor{Light: "130", Dark: "214"}
	cBad     = lipgloss.AdaptiveColor{Light: "160", Dark: "203"}
	cReview  = lipgloss.AdaptiveColor{Light: "90", Dark: "177"}
	sDim     = lipgloss.NewStyle().Foreground(cDim)
	sBold    = lipgloss.NewStyle().Bold(true)
	sTitle   = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	sWarn    = lipgloss.NewStyle().Foreground(cWarn)
	sBad     = lipgloss.NewStyle().Foreground(cBad)
	sOK      = lipgloss.NewStyle().Foreground(cOK)
	sReview  = lipgloss.NewStyle().Foreground(cReview)
	sRecent  = lipgloss.NewStyle().Bold(true).Underline(true)
	sCursor  = lipgloss.NewStyle().Reverse(true)
	boxStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(cDim)
	boxFocus = boxStyle.BorderForeground(cAccent)
)

// row is one selectable entry of a panel. The wide layout prints it on one line
// (lead title suffix, or lead suffix title when metaFirst); the compact layout prints a card:
// lead and suffix on the first line, the title word-wrapped below. id is the ticket it opens.
type row struct {
	id                  string
	lead, title, suffix string // styled
	metaFirst           bool
	open                string // panel key this row opens (menu entries)
}

func (r row) line() string {
	parts := []string{r.lead, r.title, r.suffix}
	if r.metaFirst {
		parts = []string{r.lead, r.suffix, r.title}
	}
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " ")
}

type panel struct {
	key, title string // title: "In progress (8)"
	short      string // tab label: "Now"
	n          int    // count for the tab label, -1 for none
	rows       []row
	empty      string // shown when rows is empty
}

// data is one loaded state of the store with everything the panels need.
type data struct {
	s        *store.Store
	sn       *store.Snapshot
	a        *ticket.Analysis
	last     map[string]time.Time
	sync     store.SyncStatus
	syncedAt time.Time
	syncMsg  string
	now      time.Time
}

func statusMark(st ticket.Status) string {
	switch st {
	case ticket.Open:
		return sDim.Render("○")
	case ticket.InProgress:
		return sWarn.Render("●")
	case ticket.InReview:
		return sReview.Render("◎")
	}
	return sOK.Render("✓")
}

func prio(t *ticket.Ticket) string {
	p := t.PriorityLabel()
	switch t.Priority {
	case 0:
		return sBad.Bold(true).Render(p)
	case 1:
		return sWarn.Render(p)
	case 2:
		return p
	}
	return sDim.Render(p)
}

// trow is a ticket row: "P1 ○ id" lead, the title, and a suffix; recently changed tickets
// are emphasized.
func (d *data) trow(t *ticket.Ticket, prefix, suffix string) row {
	id := sBold.Render(t.ID)
	if d.now.Sub(d.last[t.ID]) < 2*time.Minute {
		id = sRecent.Render(t.ID)
	}
	return row{id: t.ID, lead: prefix + fmt.Sprintf("%s %s %s", prio(t), statusMark(t.Status), id), title: t.Title, suffix: suffix}
}

func match(t *ticket.Ticket, f string) bool {
	if f == "" {
		return true
	}
	hay := strings.ToLower(t.ID + " " + t.Title + " " + strings.Join(t.Labels, " ") + " " + t.Assignee + " " + t.Branch + " " + t.Type)
	return strings.Contains(hay, f)
}

// primary panels get their own tab in the compact layout, the rest share "More".
var primary = []string{"active", "review", "ready"}

func (d *data) panels(filter string) []panel {
	f := strings.ToLower(filter)
	a := d.a

	active := panel{key: "active", short: "Now", n: len(a.Active), title: fmt.Sprintf("In progress (%d)", len(a.Active)), empty: "nobody is working"}
	for _, t := range a.Active {
		if match(t, f) {
			active.rows = append(active.rows, d.trow(t, "", d.who(t)))
		}
	}

	review := panel{key: "review", short: "Review", n: len(a.Review), title: fmt.Sprintf("In review (%d)", len(a.Review)), empty: "nothing awaits review"}
	for _, t := range a.Review {
		if match(t, f) {
			review.rows = append(review.rows, d.trow(t, "", d.who(t)))
		}
	}

	ready := panel{key: "ready", short: "Next", n: len(a.Ready), title: fmt.Sprintf("Ready (%d) · ▶ next", len(a.Ready)), empty: "nothing ready"}
	for i, t := range a.Ready {
		if !match(t, f) {
			continue
		}
		suffix := ""
		if u := a.Unblocks[t.ID]; u > 0 {
			suffix = sWarn.Render(fmt.Sprintf("unblocks %d", u))
		}
		mark := "  "
		if i == 0 {
			mark = sTitle.Render("▶ ")
		}
		ready.rows = append(ready.rows, d.trow(t, mark, suffix))
	}

	blocked := panel{key: "blocked", short: "Blocked", n: len(a.Blocked), title: fmt.Sprintf("Blocked (%d)", len(a.Blocked)), empty: "nothing blocked"}
	for _, b := range a.Blocked {
		if !match(b.T, f) {
			continue
		}
		var by []string
		for _, t := range b.By {
			by = append(by, t.ID)
		}
		blocked.rows = append(blocked.rows, d.trow(b.T, "", sBad.Render("⟵ "+strings.Join(by, " "))))
	}

	crit := panel{key: "critical", short: "Critical", n: len(a.Critical), title: fmt.Sprintf("Critical path (%d)", len(a.Critical)), empty: "no dependency chains"}
	for i, t := range a.Critical {
		crit.rows = append(crit.rows, d.trow(t, sDim.Render(fmt.Sprintf("%2d. ", i+1)), ""))
	}
	if bs := render.Bottlenecks(a, 5); len(bs) > 0 {
		crit.rows = append(crit.rows, row{lead: sDim.Render("most unblocking:")})
		for _, id := range bs {
			crit.rows = append(crit.rows, d.trow(a.ByID[id], "", sWarn.Render(fmt.Sprintf("unblocks %d", a.Unblocks[id]))))
		}
	}

	epics := panel{key: "epics", short: "Epics", n: len(a.Epics), title: fmt.Sprintf("Epics (%d)", len(a.Epics)), empty: "no open epics"}
	for _, e := range a.Epics {
		if !match(e.T, f) {
			continue
		}
		stats := sDim.Render(fmt.Sprintf("%d/%d", e.Closed, e.Total))
		if e.Active > 0 {
			stats += " " + sWarn.Render(fmt.Sprintf("●%d", e.Active))
		}
		if e.Rev > 0 {
			stats += " " + sReview.Render(fmt.Sprintf("◎%d", e.Rev))
		}
		lead := fmt.Sprintf("%s %3d%% %s %s", progressBar(e.Pct(), 10), e.Pct(), stats, sBold.Render(e.T.ID))
		epics.rows = append(epics.rows, row{id: e.T.ID, lead: lead, title: e.T.Title})
	}

	activity := panel{key: "activity", short: "Activity", n: -1, title: "Activity", empty: "no log entries"}
	for _, e := range d.sn.Recent(200) {
		if f != "" && !strings.Contains(strings.ToLower(e.Ticket+" "+e.Actor+" "+e.Msg), f) {
			continue
		}
		activity.rows = append(activity.rows, d.activityRow(e))
		if len(activity.rows) >= 50 {
			break
		}
	}

	ps := []panel{active, review, ready, blocked, crit, epics, activity}
	if warn := append(append([]string{}, a.Warnings...), d.sn.Errors...); len(warn) > 0 {
		w := panel{key: "warnings", short: "Warnings", n: len(warn), title: fmt.Sprintf("Warnings (%d)", len(warn))}
		for _, x := range warn {
			w.rows = append(w.rows, row{id: firstField(x), lead: sWarn.Render("!"), title: x})
		}
		ps = append(ps, w)
	}
	return ps
}

func (d *data) activityRow(e ticket.Entry) row {
	kind := e.Kind
	switch e.Kind {
	case ticket.KindStatus, ticket.KindReview:
		kind = sWarn.Render(kind)
	case "blocker":
		kind = sBad.Render(kind)
	case "decision", ticket.KindHandoff:
		kind = sReview.Render(kind)
	case ticket.KindCreate:
		kind = sOK.Render(kind)
	}
	msg := render.EntryMsg(e)
	if t := d.a.ByID[e.Ticket]; t != nil && e.Kind != ticket.KindCreate && msg == "" {
		msg = sDim.Render(t.Title)
	}
	return row{id: e.Ticket, lead: sDim.Render(fmt.Sprintf("%4s", ticket.Age(d.now.Sub(e.TS)))) + " " + sBold.Render(e.Ticket),
		suffix: sDim.Render("@"+e.Actor) + " " + kind, title: msg, metaFirst: true}
}

func firstField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return strings.TrimSuffix(f[0], ":")
	}
	return ""
}

// who is "28h @actor ⎇ branch": the age first, as it matters most and the branch is long.
func (d *data) who(t *ticket.Ticket) string {
	var parts []string
	if last, ok := d.last[t.ID]; ok {
		parts = append(parts, sDim.Render(ticket.Age(d.now.Sub(last))))
	}
	if t.Assignee != "" {
		parts = append(parts, sDim.Render("@")+t.Assignee)
	}
	if t.Branch != "" {
		parts = append(parts, sDim.Render("⎇ "+t.Branch))
	}
	return strings.Join(parts, " ")
}

func progressBar(pct, width int) string {
	full := pct * width / 100
	return sOK.Render(strings.Repeat("█", full)) + sDim.Render(strings.Repeat("░", width-full))
}

// header renders the two summary lines.
func (d *data) header(width int) string {
	a := d.a
	where := "plain store " + d.s.Root
	if d.s.Git {
		where = filepath.Base(d.s.Repo) + " · branch " + store.Branch
	}
	sync := ""
	switch {
	case !d.s.Git:
	case !d.sync.Remote:
		sync = sDim.Render("no remote")
	case !d.sync.Tracking:
		sync = sWarn.Render("never synced")
	default:
		sync = fmt.Sprintf("↑%d ↓%d", d.sync.Ahead, d.sync.Behind)
		if d.sync.Ahead+d.sync.Behind > 0 {
			sync = sWarn.Render(sync)
		}
	}
	if !d.syncedAt.IsZero() {
		sync += sDim.Render(" · synced " + ticket.Age(d.now.Sub(d.syncedAt)) + " ago")
	}
	if d.syncMsg != "" {
		sync += " " + d.syncMsg
	}
	line1 := sTitle.Render("rrplan") + " " + sDim.Render(where) + "  " + sync
	clock := sDim.Render(d.now.Local().Format("15:04:05"))
	if gap := width - lipgloss.Width(line1) - lipgloss.Width(clock); gap > 0 {
		line1 += strings.Repeat(" ", gap) + clock
	}

	closed := a.Counts[ticket.Closed]
	pct := 0
	if a.Total > 0 {
		pct = closed * 100 / a.Total
	}
	line2 := fmt.Sprintf("%s open %d  %s in progress %d  %s in review %d  %s closed %d   %s ready %d  %s blocked %d   %s %d%%",
		statusMark(ticket.Open), a.Counts[ticket.Open], statusMark(ticket.InProgress), a.Counts[ticket.InProgress],
		statusMark(ticket.InReview), a.Counts[ticket.InReview], statusMark(ticket.Closed), closed,
		sTitle.Render("▶"), len(a.Ready), sBad.Render("⟵"), len(a.Blocked), progressBar(pct, 20), pct)
	return ansi.Truncate(line1, width, "…") + "\n" + ansi.Truncate(line2, width, "…")
}

// box renders a panel into exactly w columns and h lines. sel < 0 means no cursor.
func box(p panel, w, h, sel, off int, focused bool) string {
	inner := w - 2
	lines := []string{ansi.Truncate(sTitle.Render(p.title), inner, "…")}
	body := h - 3
	if len(p.rows) == 0 {
		lines = append(lines, sDim.Render(p.empty))
	}
	for i := off; i < len(p.rows) && len(lines) <= body; i++ {
		text := p.rows[i].line()
		if i == sel {
			text = sCursor.Render(ansi.Truncate(ansi.Strip(text), inner, "…"))
		}
		if len(lines) == body && i < len(p.rows)-1 { // last visible line: say how much is hidden
			text = sDim.Render(fmt.Sprintf("… +%d more", len(p.rows)-i))
		}
		lines = append(lines, ansi.Truncate(text, inner, "…"))
	}
	for len(lines) < h-2 {
		lines = append(lines, "")
	}
	st := boxStyle
	if focused {
		st = boxFocus
	}
	return st.Width(inner).Render(strings.Join(lines[:h-2], "\n"))
}

// want is the height a panel needs to show every row.
func want(p panel) int { return max(len(p.rows), 1) + 3 }

// share splits total lines among panels, round-robin, never below minimum and never above
// what a panel wants, unless all are satisfied.
func share(ps []panel, total, minimum int) []int {
	hs := make([]int, len(ps))
	left := total
	for i := range ps {
		hs[i] = min(minimum, want(ps[i]))
		left -= hs[i]
	}
	for left > 0 {
		gave := false
		for i := range ps {
			if left > 0 && hs[i] < want(ps[i]) {
				hs[i]++
				left--
				gave = true
			}
		}
		if !gave {
			break
		}
	}
	return hs
}

// layout splits panels into columns for the given width.
type layout struct {
	cols   [][]int // panel indexes per column
	bottom []int   // full-width panels below the columns
}

func makeLayout(ps []panel, width int) layout {
	idx := map[string]int{}
	for i, p := range ps {
		idx[p.key] = i
	}
	pick := func(keys ...string) []int {
		var out []int
		for _, k := range keys {
			if i, ok := idx[k]; ok {
				out = append(out, i)
			}
		}
		return out
	}
	if width < 110 {
		return layout{cols: [][]int{pick("ready", "active", "review", "critical", "blocked", "epics", "warnings", "activity")}}
	}
	return layout{
		cols:   [][]int{pick("ready", "active", "review"), pick("critical", "blocked", "epics", "warnings")},
		bottom: pick("activity"),
	}
}

// order is the focus order of panels for tab navigation.
func (l layout) order() []int {
	var out []int
	for _, c := range l.cols {
		out = append(out, c...)
	}
	return append(out, l.bottom...)
}
