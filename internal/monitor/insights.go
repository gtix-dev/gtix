package monitor

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/ticket"
)

// The Insights page: flow charts and forecasts derived from the ticket history. It is one
// scrollable page; on wide screens the panels sit in two columns.

const (
	insightDays  = 90
	insightWeeks = 26
	chartHeight  = 8
)

func (d *data) insights() *ticket.Insights {
	if d.ins == nil {
		var ts []*ticket.Ticket
		for _, t := range d.sn.Tickets {
			if d.a.View.Shows(t) {
				ts = append(ts, t)
			}
		}
		d.ins = ticket.ComputeInsights(ts, d.sn.Logs, d.a, insightDays, insightWeeks, d.now)
	}
	return d.ins
}

func dur(d time.Duration) string {
	if d <= 0 {
		return "–"
	}
	return ticket.Age(d)
}

func stats(s ticket.Stats) string {
	if s.N == 0 {
		return sDim.Render("no data yet")
	}
	return fmt.Sprintf("p50 %s  p85 %s  p95 %s  %s", sBold.Render(dur(s.P50)), dur(s.P85), dur(s.P95), sDim.Render(fmt.Sprintf("n=%d", s.N)))
}

func parens(s string) string {
	if s == "" {
		return ""
	}
	return " (" + s + ")"
}

// dayLabel is the date of a day as month-day.
func dayLabel(d ticket.Day) string { return d.End.AddDate(0, 0, -1).Format("01-02") }

// lastN returns the last n elements of s.
func lastN[T any](s []T, n int) []T { return s[max(0, len(s)-max(n, 1)):] }

func (d *data) burndownPanel(w int) []string {
	in := d.insights()
	top := 0
	for _, day := range in.Days {
		top = max(top, day.Remaining())
	}
	lw := len(fmt.Sprint(top)) + 1
	days := lastN(in.Days, w-lw)
	vals := make([]float64, len(days))
	for i, day := range days {
		vals[i] = float64(day.Remaining())
	}
	lines := yaxis(vbars(vals, chartHeight, float64(top), sAccent), top)
	lines = append(lines, xaxis(w, lw, label{len(days) - 1, "today"}, label{0, dayLabel(days[0])}, label{len(days) / 2, dayLabel(days[len(days)/2])}))
	// Forecast from the net closing rate of the last 14 days.
	recent := lastN(in.Days, 14)
	created, closed := 0, 0
	for _, day := range recent {
		created += day.Created
		closed += day.Closed
	}
	remaining := in.Days[len(in.Days)-1].Remaining()
	rate := float64(closed-created) / float64(len(recent))
	forecast := sWarn.Render(fmt.Sprintf("backlog grows %.1f/day net", -rate))
	if rate == 0 {
		forecast = sDim.Render("flat: as many closed as created")
	}
	if rate > 0 {
		eta := in.Now.Add(time.Duration(float64(remaining)/rate*24) * time.Hour)
		forecast = sOK.Render(fmt.Sprintf("empty ~%s (%s)", eta.Format("2006-01-02"), dur(eta.Sub(in.Now))))
	}
	lines = append(lines, fmt.Sprintf("%s remaining · 14d %s created %s closed · %s", sBold.Render(fmt.Sprint(remaining)),
		sDim.Render(fmt.Sprint(created)), sDim.Render(fmt.Sprint(closed)), forecast))
	return lines
}

func (d *data) throughputPanel(w int) []string {
	in := d.insights()
	top := 0
	for _, wk := range in.Weeks {
		top = max(top, wk.Created, wk.Closed)
	}
	lw := len(fmt.Sprint(top)) + 1
	weeks := lastN(in.Weeks, (w-lw)/3)
	rows := make([]strings.Builder, chartHeight)
	for _, wk := range weeks {
		c := vbars([]float64{float64(wk.Created)}, chartHeight, float64(top), sDim)
		k := vbars([]float64{float64(wk.Closed)}, chartHeight, float64(top), sOK)
		for r := range rows {
			rows[r].WriteString(c[r] + k[r] + " ")
		}
	}
	lines := make([]string, chartHeight)
	for i := range rows {
		lines[i] = rows[i].String()
	}
	lines = yaxis(lines, top)
	lines = append(lines, xaxis(w, lw, label{(len(weeks) - 1) * 3, "this wk"}, label{1, weeks[0].Start.Format("01-02")}))
	avg := func(n int) (float64, float64) {
		var c, k int
		for _, wk := range lastN(in.Weeks, n) {
			c += wk.Created
			k += wk.Closed
		}
		return float64(c) / float64(n), float64(k) / float64(n)
	}
	c4, k4 := avg(4)
	lines = append(lines, legend(cDim, "created", cOK, "closed")+sDim.Render(fmt.Sprintf(" · 4-week avg %.1f created, %.1f closed per week", c4, k4)))
	return lines
}

func (d *data) ganttPanel(w int) ([]string, []string) {
	in := d.insights()
	if len(in.Schedule) == 0 {
		return []string{sDim.Render("no dependency chains among unresolved tickets")}, nil
	}
	var acts []string
	from := in.Now
	for _, s := range in.Schedule {
		from = minTime(from, s.Start)
	}
	to := in.Finish
	titleW := 0
	if w >= 110 {
		titleW = min(36, w/4)
	}
	idW := 0
	for _, s := range in.Schedule {
		idW = max(idW, len(s.T.ID))
	}
	labelW := 2 + idW + 1 + titleW
	cols := max(10, w-labelW)
	span := max(to.Sub(from), time.Hour)
	col := func(t time.Time) int { return int(float64(t.Sub(from)) / float64(span) * float64(cols-1)) }
	nowCol := col(in.Now)
	var lines []string
	maxRows := 14
	for i, s := range in.Schedule {
		if i == maxRows {
			lines = append(lines, sDim.Render(fmt.Sprintf("… +%d more chained tickets", len(in.Schedule)-i)))
			break
		}
		a, b := col(s.Start), max(col(s.End), col(s.Start))
		bar := []rune(strings.Repeat(" ", cols))
		for x := a; x <= b && x < cols; x++ {
			bar[x] = '█'
		}
		st := sAccent
		putOff := !d.a.Wanted(s.T) && !s.Critical // drawn dim, after the wanted work
		switch {
		case s.Critical:
			st = sWarn
		case putOff:
			st = sDim
		}
		var line strings.Builder
		for x, r := range bar {
			switch {
			case r == '█' && x < nowCol:
				line.WriteString(st.Faint(true).Render("▓")) // already under way
			case r == '█':
				line.WriteString(st.Render("█"))
			case x == nowCol:
				line.WriteString(sDim.Render("│"))
			default:
				line.WriteString(" ")
			}
		}
		label := statusMark(s.T.Status) + " " + sLink.Render(s.T.ID) + strings.Repeat(" ", idW-len(s.T.ID))
		if titleW > 0 && putOff && !d.foreign(s.T) {
			tag := "later "
			if d.a.Strays[s.T.ID] {
				tag = "parent closed "
			}
			rest := max(0, titleW-1-len(tag))
			label += " " + sDim.Render(tag+ansi.Truncate(fmt.Sprintf("%-*s", rest, s.T.Title), rest, "…"))
		} else if titleW > 0 {
			title := ansi.Truncate(fmt.Sprintf("%-*s", titleW-1, s.T.Title), titleW-1, "…")
			if d.foreign(s.T) {
				tag := ansi.Truncate("◇"+ticket.ScopeLabel(s.T), max(1, (titleW-1)/2), "…") + " "
				rest := max(0, titleW-1-lipgloss.Width(tag))
				title = sScope.Render(tag) + sDim.Render(ansi.Truncate(fmt.Sprintf("%-*s", rest, s.T.Title), rest, ""))
			}
			label += " " + title
		} else if d.foreign(s.T) {
			label = statusMark(s.T.Status) + " " + sLink.Faint(true).Render(s.T.ID) + strings.Repeat(" ", idW-len(s.T.ID))
		}
		lines = append(lines, label+" "+line.String())
		acts = append(acts, "t:"+s.T.ID)
	}
	lines = append(lines, xaxis(w, labelW, label{nowCol, "now"}, label{cols - 1, to.Format("01-02")}, label{0, from.Format("01-02")}))
	var by []string
	for _, typ := range ticket.Types {
		if s := in.LeadBy[typ]; s.N >= 3 {
			by = append(by, fmt.Sprintf("%s %s", typ, dur(s.P50)))
		}
	}
	lines = append(lines, fmt.Sprintf("%s critical chain (sets the finish) · earliest finish %s (%s) · %s",
		sWarn.Render("█"), sBold.Render(to.Format("2006-01-02")), dur(to.Sub(in.Now)),
		sDim.Render("estimate: "+in.Basis+parens(strings.Join(by, ", "))+", no capacity limit")))
	return lines, acts
}

func (d *data) cfdPanel(w int) []string {
	in := d.insights()
	top := 0
	for _, day := range in.Days {
		top = max(top, day.Done+day.Remaining())
	}
	lw := len(fmt.Sprint(top)) + 1
	days := lastN(in.Days, w-lw)
	cols := make([][]int, len(days))
	for i, day := range days {
		cols[i] = []int{day.Done, day.Review, day.Active, day.Open}
	}
	lines := yaxis(stacked(cols, []lipgloss.TerminalColor{cOK, cReview, cWarn, cDim}, chartHeight+2), top)
	lines = append(lines, xaxis(w, lw, label{len(days) - 1, "today"}, label{0, dayLabel(days[0])}))
	lines = append(lines, legend(cOK, "done in window", cReview, "review", cWarn, "in progress", cDim, "open"))
	return lines
}

func (d *data) timesPanel(w int) []string {
	in := d.insights()
	lines := []string{
		sDim.Render("lead  ") + stats(in.Lead),
		sDim.Render("cycle ") + stats(in.Cycle),
		sDim.Render("review") + " " + stats(in.InReview),
		"",
	}
	buckets := []struct {
		name string
		upto time.Duration
	}{{"< 1d", 24 * time.Hour}, {"1–3d", 72 * time.Hour}, {"3–7d", 7 * 24 * time.Hour}, {"1–2w", 14 * 24 * time.Hour}, {"2–4w", 28 * 24 * time.Hour}, {"> 4w", 1 << 62}}
	counts := make([]int, len(buckets))
	for _, l := range in.Leads {
		for i, b := range buckets {
			if l < b.upto {
				counts[i]++
				break
			}
		}
	}
	top := slices.Max(append(counts, 1))
	for i, b := range buckets {
		lines = append(lines, fmt.Sprintf("%s %s %s", sDim.Render(fmt.Sprintf("%-5s", b.name)), hbar(float64(counts[i]), float64(top), max(5, w-12), sAccent), sDim.Render(fmt.Sprint(counts[i]))))
	}
	lines = append(lines, sDim.Render("lead time of closed tickets · cycle starts at the first in_progress"))
	return lines
}

func (d *data) agingPanel(w int) ([]string, []string) {
	in := d.insights()
	if len(in.Aging) == 0 {
		return []string{sDim.Render("nothing in progress")}, nil
	}
	var acts []string
	ref := in.Cycle
	if ref.N == 0 {
		ref = in.Lead
	}
	top := time.Duration(0)
	for _, a := range in.Aging {
		top = max(top, in.Now.Sub(a.Since))
	}
	top = max(top, ref.P85)
	var lines []string
	idW := 0
	for _, a := range in.Aging {
		idW = max(idW, len(a.T.ID))
	}
	barW := max(6, w-29-idW)
	for _, a := range in.Aging {
		age := in.Now.Sub(a.Since)
		st := sOK
		switch {
		case ref.N > 0 && age > ref.P85:
			st = sBad
		case ref.N > 0 && age > ref.P50:
			st = sWarn
		}
		lines = append(lines, fmt.Sprintf("%s %s%s %s %4s %s", statusMark(a.T.Status), sLink.Render(a.T.ID), strings.Repeat(" ", idW-len(a.T.ID)), hbar(float64(age), float64(top), barW, st), dur(age), sDim.Render("@"+a.T.Assignee)))
		acts = append(acts, "t:"+a.T.ID)
	}
	if ref.N > 0 {
		lines = append(lines, sDim.Render(fmt.Sprintf("green < p50 %s · yellow < p85 %s · red beyond", dur(ref.P50), dur(ref.P85))))
	}
	return lines, acts
}

func (d *data) mixPanel(w int) ([]string, []string) {
	var acts []string // filters a tap applies to the board, aligned with lines
	a := d.a
	type kv struct {
		k    string
		n, m int // in progress, in review (workload) or count
	}
	work := map[string]*kv{}
	for _, t := range append(slices.Clone(a.Active), a.Review...) {
		who := cmp.Or(t.Assignee, "(nobody)")
		if work[who] == nil {
			work[who] = &kv{k: who}
		}
		if t.Status == ticket.InProgress {
			work[who].n++
		} else {
			work[who].m++
		}
	}
	var people []*kv
	for _, v := range work {
		people = append(people, v)
	}
	slices.SortFunc(people, func(x, y *kv) int { return cmp.Or(cmp.Compare(y.n+y.m, x.n+x.m), cmp.Compare(x.k, y.k)) })
	barW := max(5, w-22)
	var lines []string
	lines = append(lines, sHead.Render("workload")+" "+legend(cWarn, "in progress", cReview, "review"))
	acts = append(acts, "")
	top := 1
	for _, p := range people {
		top = max(top, p.n+p.m)
	}
	for _, p := range people[:min(6, len(people))] {
		bw := barW * (p.n + p.m) / top
		nW := 0
		if p.n+p.m > 0 {
			nW = bw * p.n / (p.n + p.m)
		}
		lines = append(lines, fmt.Sprintf("%-14s %s%s %d", ansi.Truncate(p.k, 14, "…"), sWarn.Render(strings.Repeat("█", nW)), sReview.Render(strings.Repeat("█", bw-nW)), p.n+p.m))
		act := ""
		if p.k != "(nobody)" && !strings.Contains(p.k, " ") {
			act = "f:@" + p.k
		}
		acts = append(acts, act)
	}
	open := func(key func(*ticket.Ticket) []string) []kv {
		counts := map[string]int{}
		for _, t := range a.ByID {
			if t.Status != ticket.Closed && a.View.Shows(t) {
				for _, k := range key(t) {
					counts[k]++
				}
			}
		}
		var out []kv
		for k, n := range counts {
			out = append(out, kv{k: k, n: n})
		}
		slices.SortFunc(out, func(x, y kv) int { return cmp.Or(cmp.Compare(y.n, x.n), cmp.Compare(x.k, y.k)) })
		return out
	}
	section := func(name string, rows []kv, limit int, filter func(string) string) {
		lines = append(lines, sHead.Render(name))
		acts = append(acts, "")
		top := 1
		for _, r := range rows {
			top = max(top, r.n)
		}
		for _, r := range rows[:min(limit, len(rows))] {
			lines = append(lines, fmt.Sprintf("%-14s %s %d", ansi.Truncate(r.k, 14, "…"), hbar(float64(r.n), float64(top), barW, sAccent), r.n))
			acts = append(acts, "f:"+filter(r.k))
		}
	}
	prios := open(func(t *ticket.Ticket) []string { return []string{t.PriorityLabel()} })
	slices.SortFunc(prios, func(x, y kv) int { return cmp.Compare(x.k, y.k) })
	section("open by priority", prios, 5, strings.ToLower)
	section("open by type", open(func(t *ticket.Ticket) []string { return []string{t.Type} }), 5, func(k string) string { return "type:" + k })
	section("open by label", open(func(t *ticket.Ticket) []string { return t.Labels }), 6, func(k string) string { return "#" + k })
	return lines, acts
}

// flowLine is the one-line summary at the top of the page.
func (d *data) flowLine() string {
	in := d.insights()
	return fmt.Sprintf("7d %s closed %s created · 30d %s closed %s created · reopened %d · rejected %d (30d) · WIP %d",
		sOK.Render(fmt.Sprint(in.Closed7)), sDim.Render(fmt.Sprint(in.Created7)), sOK.Render(fmt.Sprint(in.Closed30)), sDim.Render(fmt.Sprint(in.Created30)),
		in.Reopened, in.Rejected, len(d.a.Active)+len(d.a.Review))
}

// itarget is a tappable part of the Insights page: a line of it, between two columns. act
// is "t:<id>" (open the ticket) or "f:<filter>" (show the board filtered).
type itarget struct {
	line, x0, x1 int
	act          string
	box          int // which panel it is in
}

// plain adapts a panel without tappable lines.
func plain(f func(int) []string) func(int) ([]string, []string) {
	return func(w int) ([]string, []string) { return f(w), nil }
}

// insightsLines renders the whole page for width w, with what can be tapped on it.
func (d *data) insightsLines(w int) ([]string, []itarget) {
	type p struct {
		title string
		lines func(int) ([]string, []string)
	}
	burn := p{"Burn-down · remaining work per day", plain(d.burndownPanel)}
	thru := p{"Throughput · per week", plain(d.throughputPanel)}
	gantt := p{"Critical path · forecast · tap a ticket", d.ganttPanel}
	cfd := p{"Cumulative flow", plain(d.cfdPanel)}
	times := p{"Lead & cycle time", plain(d.timesPanel)}
	aging := p{"Aging work in progress · tap a ticket", d.agingPanel}
	mix := p{"Workload & open mix · tap to filter", d.mixPanel}
	out := strings.Split(ansi.Wrap(d.flowLine(), w, " "), "\n")
	var targets []itarget
	box := 0
	// a box draws its top border and title above the panel's lines
	mark := func(base, x0, x1 int, acts []string) {
		box++
		for i, a := range acts {
			if a != "" {
				targets = append(targets, itarget{line: base + 2 + i, x0: x0, x1: x1, act: a, box: box})
			}
		}
	}
	if w < 120 {
		for _, x := range []p{burn, gantt, aging, thru, times, cfd, mix} {
			ls, acts := x.lines(w - 2)
			mark(len(out), 0, w, acts)
			out = append(out, strings.Split(panelBox(x.title, ls, w, 0), "\n")...)
		}
		return out, targets
	}
	left := w / 2
	for _, row := range [][]p{{burn, thru}, {gantt}, {cfd, times}, {aging, mix}} {
		if len(row) == 1 {
			ls, acts := row[0].lines(w - 2)
			mark(len(out), 0, w, acts)
			out = append(out, strings.Split(panelBox(row[0].title, ls, w, 0), "\n")...)
			continue
		}
		la, aa := row[0].lines(left - 2)
		lb, ab := row[1].lines(w - left - 2)
		mark(len(out), 0, left, aa)
		mark(len(out), left, w, ab)
		h := max(len(la), len(lb))
		a, b := panelBox(row[0].title, la, left, h), panelBox(row[1].title, lb, w-left, h)
		out = append(out, strings.Split(lipgloss.JoinHorizontal(lipgloss.Top, a, b), "\n")...)
	}
	return out, targets
}

// insightsTap acts on a tap at screen position x, y of the Insights page.
func (m *model) insightsTap(x, y int) {
	for _, t := range m.insTargets {
		if y == t.line && x >= t.x0 && x < t.x1 {
			m.insightsAct(t.act)
			return
		}
	}
}

// insightsAct opens a ticket ("t:<id>") or shows the board filtered ("f:<filter>").
func (m *model) insightsAct(act string) {
	if id, ok := strings.CutPrefix(act, "t:"); ok {
		m.show(id)
		return
	}
	m.insights, m.filter = false, strings.TrimPrefix(act, "f:") // the board, filtered, with what it found in front
	m.followFilter()
}

// insightsBox moves the keyboard selection to the first tappable part of the next (+1) or
// previous (-1) panel that has one.
func (m *model) insightsBox(dir int) {
	n := len(m.insAll)
	if n == 0 {
		return
	}
	if m.insSel < 0 {
		m.insightsStep(dir) // the first one on screen, or the last one
	} else {
		cur, i := m.insAll[m.insSel].box, m.insSel
		for range n {
			if i = (i + dir + n) % n; m.insAll[i].box != cur {
				break
			}
		}
		m.insSel = i
	}
	for b := m.insAll[m.insSel].box; m.insSel > 0 && m.insAll[m.insSel-1].box == b; m.insSel-- { // its first
	}
	m.insReveal()
}

// insightsStep moves the keyboard selection to the next (+1) or previous (-1) tappable
// part of the page and scrolls it into view.
func (m *model) insightsStep(dir int) {
	n := len(m.insAll)
	if n == 0 {
		return
	}
	switch {
	case m.insSel < 0 && dir > 0:
		m.insSel = 0
		for i, t := range m.insAll { // start at the first one on screen
			if t.line >= m.insOff {
				m.insSel = i
				break
			}
		}
	case m.insSel < 0:
		m.insSel = n - 1
	default:
		m.insSel = (m.insSel + dir + n) % n
	}
	m.insReveal()
}

// insReveal scrolls the selection into view.
func (m *model) insReveal() {
	line, view := m.insAll[m.insSel].line, max(m.insView, 1)
	if line < m.insOff+1 || line >= m.insOff+view-1 {
		m.insOff = max(0, line-view/3)
	}
}

// highlight draws the columns x0..x1 of a styled line as the cursor.
func highlight(l string, x0, x1 int) string {
	return ansi.Truncate(l, x0, "") + sCursor.Render(ansi.Strip(ansi.Cut(l, x0, x1))) + ansi.TruncateLeft(l, x1, "")
}

func (m *model) insightsView() string {
	head := m.d.header(m.w)
	if m.tabbed() {
		head = m.d.compactHeader(m.w)
	}
	headH := lipgloss.Height(head)
	lines, targets := m.d.insightsLines(m.w)
	view := max(m.h-headH-1, 1)
	m.insOff = max(0, min(m.insOff, len(lines)-view))
	end := min(len(lines), m.insOff+view)
	m.insAll, m.insView = targets, view
	if m.insSel >= len(targets) {
		m.insSel = len(targets) - 1
	}
	m.insTargets = m.insTargets[:0]
	shown := slices.Clone(lines[m.insOff:end])
	for i, t := range targets { // to screen lines
		if t.line >= m.insOff && t.line < end {
			if i == m.insSel { // inside the box border
				shown[t.line-m.insOff] = highlight(shown[t.line-m.insOff], t.x0+1, t.x1-1)
			}
			t.line += headH - m.insOff
			m.insTargets = append(m.insTargets, t)
		}
	}
	body := strings.Join(shown, "\n") + strings.Repeat("\n", view-(end-m.insOff))
	foot := m.buttonBar(headH+view, []string{"◀ board", "▲", "▼"}, []tea.KeyMsg{runeKey('i'), {Type: tea.KeyPgUp}, {Type: tea.KeyPgDown}},
		fmt.Sprintf("insights · %d-%d/%d · tab: next box · ←→: item · enter or tap: a ticket opens, a person, type or label filters", m.insOff+1, end, len(lines)))
	return head + "\n" + body + "\n" + foot
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
