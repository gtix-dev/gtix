package monitor

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/render"
	"gtix.dev/internal/ticket"
)

var (
	sCode  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "30", Dark: "116"})
	sHead  = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	sLabel = lipgloss.NewStyle().Foreground(cReview)
	sBlack = lipgloss.NewStyle().Foreground(lipgloss.Color("0")).Bold(true)
)

// badge is the status as a coloured block: " IN PROGRESS ".
func badge(st ticket.Status) string {
	bg := map[ticket.Status]lipgloss.TerminalColor{ticket.Open: cDim, ticket.InProgress: cWarn, ticket.InReview: cReview, ticket.Closed: cOK}[st]
	return sBlack.Background(bg).Render(" " + strings.ToUpper(st.Label()) + " ")
}

// idBadge is the ticket id at the top of its page, on a bright background, so the eye finds
// it before the status next to it.
func idBadge(id string) string {
	return sBlack.Background(cAccent).Render(" " + id + " ")
}

// section is a full-width rule with a title: "── Depends on (2) ─────".
func section(title string, width int) string {
	t := trunc("── "+title+" ", width) // a narrow screen cuts the title
	return sHead.Render(t) + sDim.Render(strings.Repeat("─", max(0, width-lipgloss.Width(t))))
}

var (
	reCode   = regexp.MustCompile("`([^`]+)`")
	reBold   = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	reBullet = regexp.MustCompile(`^(\s*)([-*+]|\d+[.)])\s+(.*)$`)
	reHead   = regexp.MustCompile(`^#{1,6}\s+(.*)$`)
)

// inline renders code spans and bold. Code is verbatim: bold applies only between the spans,
// so the ** of `f(**kw)` stays.
func inline(s string) string {
	bold := func(t string) string {
		return reBold.ReplaceAllStringFunc(t, func(m string) string { return sBold.Render(strings.Trim(m, "*")) })
	}
	var b strings.Builder
	last := 0
	for _, loc := range reCode.FindAllStringSubmatchIndex(s, -1) {
		b.WriteString(bold(s[last:loc[0]]))
		b.WriteString(sCode.Render(s[loc[2]:loc[3]]))
		last = loc[1]
	}
	b.WriteString(bold(s[last:]))
	return b.String()
}

// markdown renders the common subset of markdown found in tickets: headings, bullets with
// hanging indent, fenced code, inline code and bold. Everything else is wrapped text.
func markdown(text string, width int, indent string) []string {
	var out []string
	code := false
	for raw := range strings.SplitSeq(strings.ReplaceAll(text, "\t", "    "), "\n") {
		l := strings.TrimRight(raw, " ")
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			code = !code
			continue
		}
		switch {
		case code:
			for c := range strings.SplitSeq(ansi.Hardwrap(l, max(width-len(indent)-2, 8), true), "\n") {
				out = append(out, indent+sCode.Render("│ "+c))
			}
		case l == "":
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
		case reHead.MatchString(l):
			out = append(out, wrapIndent(sHead.Render(reHead.FindStringSubmatch(l)[1]), width, indent, indent)...)
		case reBullet.MatchString(l):
			m := reBullet.FindStringSubmatch(l)
			lead := indent + m[1]
			mark := "• "
			if m[2][0] >= '0' && m[2][0] <= '9' {
				mark = m[2] + " "
			}
			out = append(out, wrapIndent(inline(m[3]), width, lead+sAccent.Render(mark), lead+strings.Repeat(" ", lipgloss.Width(mark)))...)
		default:
			out = append(out, wrapIndent(inline(strings.TrimSpace(l)), width, indent, indent)...)
		}
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

var sAccent = lipgloss.NewStyle().Foreground(cAccent)

// sLink marks text that opens something when tapped.
var sLink = lipgloss.NewStyle().Foreground(cAccent).Underline(true)

// link marks a detail line that opens a ticket when tapped.
type link struct {
	line int
	id   string
}

// ticketDoc renders ticket id of d at width w: identity and state, relations (tappable), the
// last handoff, acceptance criteria, description, and the log newest first; with its related
// tickets (links) and where its sections start. Nil when d has no such ticket. It depends on
// nothing else: the model keeps it while d, id and w stay (ticketPage).
func ticketDoc(d *data, id string, w int) *detailBuf {
	t := d.a.ByID[id]
	if t == nil {
		return nil
	}
	l := &detailBuf{w: w}
	log := d.sn.Logs[t.ID]
	detailIdentity(d, l, t)
	detailRelations(d, l, t)
	detailHandoff(d, l, log) // the current working state: before the long texts
	detailTexts(l, t)
	detailLog(d, l, log)
	return l
}

// docKey is what a ticket's page is drawn from.
type docKey struct {
	d  *data
	id string
	w  int
}

// ticketPage is the open ticket's page, nil when it is gone; drawn again only when the store was
// reloaded, another ticket opened or the width changed. Read only: copy before marking.
func (m *model) ticketPage() *detailBuf {
	if k := (docKey{m.d, m.ticket.id, m.w}); k != m.ticket.docKey {
		m.ticket.doc, m.ticket.docKey = ticketDoc(m.d, m.ticket.id, m.w), k
	}
	return m.ticket.doc
}

// detailBuf collects the lines of the detail view and the ticket each tappable line opens.
type detailBuf struct {
	w     int
	out   []string
	links []link
	heads []int // the lines of the section headings: what tab moves between
}

func (l *detailBuf) add(ls ...string) { l.out = append(l.out, ls...) }

// heading starts a section: its title rule, remembered as a stop for tab.
func (l *detailBuf) heading(title string) {
	l.heads = append(l.heads, len(l.out))
	l.add(section(title, l.w))
}

// blank separates sections: one empty line, none at the top.
func (l *detailBuf) blank() {
	if len(l.out) > 0 && l.out[len(l.out)-1] != "" {
		l.add("")
	}
}

// detailIdentity is the id, status, priority, type and scope, the title, labels, people and dates.
func detailIdentity(d *data, l *detailBuf, t *ticket.Ticket) {
	w := l.w
	if path := ancestors(d, t); len(path) > 0 { // where it is in the tree: a tap goes up one level
		var parts []string
		for _, a := range path {
			parts = append(parts, sDim.Render(a.ID+" "+a.Title))
		}
		l.links = append(l.links, link{len(l.out), t.Parent})
		l.add(trunc(sDim.Render("↑ ")+strings.Join(parts, sDim.Render(" › ")), w))
	}
	scope := ""
	if t.Scope != "" {
		scope = "  " + sScope.Faint(false).Render("◇"+t.Scope)
	}
	l.add(trunc(idBadge(t.ID)+"  "+badge(t.Status)+"  "+prio(t)+sDim.Render(" · "+string(t.Type))+scope, w))
	l.add(wrapIndent(sBold.Render(t.Title), w, "", "")...)
	if len(t.Labels) > 0 {
		var ls []string
		for _, l := range t.Labels {
			ls = append(ls, sLabel.Render("#"+l))
		}
		l.add(wrapIndent(strings.Join(ls, " "), w, "", "")...)
	}
	var who []string
	if t.Assignee != "" {
		who = append(who, sDim.Render("@")+t.Assignee)
	}
	if t.Branch != "" {
		who = append(who, sDim.Render("⎇ ")+t.Branch)
	}
	if t.Reviewer != "" {
		who = append(who, sDim.Render("reviewer ")+t.Reviewer)
	}
	if len(who) > 0 {
		l.add(wrapIndent(strings.Join(who, sDim.Render(" · ")), w, "", "")...)
	}
	when := fmt.Sprintf("created %s · updated %s ago", t.Created.Local().Format(time.DateOnly), ticket.Age(d.now.Sub(d.last[t.ID])))
	if !t.ClosedAt.IsZero() {
		when += " · closed " + t.ClosedAt.Local().Format(time.DateOnly)
	}
	l.add(trunc(sDim.Render(when), w))
}

// detailRelations lists parent, dependencies both ways and children; each line opens the
// ticket it names.
func detailRelations(d *data, l *detailBuf, t *ticket.Ticket) {
	w, a := l.w, d.a
	rel := func(label string, id string) {
		r := a.ByID[id]
		text := sDim.Render(label) + " "
		if r == nil {
			l.add(trunc(text+sBad.Render(id+" (missing)"), w))
			return
		}
		l.links = append(l.links, link{len(l.out), id})
		title := r.Title
		if d.foreign(r) {
			title = d.tag(r) + " " + sDim.Render(r.Title)
		}
		if ks := d.children(id); len(ks) > 0 { // a parent itself: how far its children are, before the title cut
			closed := closedOf(ks)
			title = sDim.Render(fmt.Sprintf("▸%d/%d ", closed, len(ks))) + title
		}
		l.add(trunc(text+statusMark(r.Status)+" "+sBold.Render(id)+" "+title, w))
	}
	children := a.Children(t.ID)
	dependents := a.Dependents(t.ID)
	if t.Parent != "" || len(t.Deps) > 0 || len(dependents) > 0 || len(children) > 0 {
		l.blank()
		l.heading("Relations · ↑↓ select, enter or tap opens")
		if t.Parent != "" {
			rel("parent  ", t.Parent)
		}
		for _, dep := range t.Deps {
			rel("waits on", dep)
		}
		for _, dep := range dependents {
			rel("blocks  ", dep.ID)
		}
		if len(children) > 0 {
			closed := closedOf(children)
			l.add(trunc(sDim.Render(fmt.Sprintf("children %d/%d closed ", closed, len(children)))+progressBar(ticket.Percent(closed, len(children)), max(10, min(40, (w-30)/2))), w)) // longer on a wide screen, cut on a narrow one
			sortChildren(children)
			for _, c := range children {
				rel("  child ", c.ID)
			}
		}
	}
}

// ancestors are the parents of t up to the root, root first; a cycle stops it.
func ancestors(d *data, t *ticket.Ticket) []*ticket.Ticket {
	var path []*ticket.Ticket
	seen := map[string]bool{t.ID: true}
	for p := d.full.ByID[t.Parent]; p != nil && !seen[p.ID]; p = d.full.ByID[p.Parent] {
		seen[p.ID] = true
		path = append([]*ticket.Ticket{p}, path...)
	}
	return path
}

// detailHandoff is the last handoff of log.
func detailHandoff(d *data, l *detailBuf, log []ticket.Entry) {
	w := l.w
	if h := ticket.LastHandoff(log); h != nil {
		l.blank()
		l.heading(fmt.Sprintf("Handoff · %s · %s ago", h.Actor, ticket.Age(d.now.Sub(h.TS))))
		marks := []string{sOK.Render("✓ "), sWarn.Render("○ "), sReview.Render("◆ "), sBad.Render("? ")} // in the order of Sections
		for i, sec := range h.Handoff.Sections() {
			for _, it := range sec.Items {
				l.add(wrapIndent(inline(strings.Join(strings.Fields(it), " ")), w, marks[i], "  ")...)
			}
		}
	}
}

// detailTexts are the acceptance criteria and the description.
func detailTexts(l *detailBuf, t *ticket.Ticket) {
	w := l.w
	if t.Acceptance != "" {
		l.blank()
		l.heading("Acceptance criteria")
		l.add(markdown(t.Acceptance, w, "")...)
	}
	if t.Description != "" {
		l.blank()
		l.heading("Description")
		l.add(markdown(t.Description, w, "")...)
	}
}

// detailLog is the log, newest first, at most 30 entries.
func detailLog(d *data, l *detailBuf, log []ticket.Entry) {
	w := l.w
	if len(log) > 0 {
		l.blank()
		shown := min(len(log), 30)
		l.heading(fmt.Sprintf("Log · newest first · %d of %d", shown, len(log)))
		for i := len(log) - 1; i >= len(log)-shown; i-- {
			e := log[i]
			r := d.activityRow(e)
			head := sDim.Render(fmt.Sprintf("%s ago", ticket.Age(d.now.Sub(e.TS)))) + " " + r.suffix
			l.add(trunc(head, w))
			switch {
			case e.To != "":
				l.add(wrapIndent(sWarn.Render(fmt.Sprintf("%s → %s", e.From, e.To))+" "+inline(strings.Join(strings.Fields(e.Msg), " ")), w, "  ", "  ")...)
			case e.Kind == ticket.KindHandoff:
				l.add("  " + sDim.Render(render.EntryMsg(e)))
			case e.Msg != "":
				l.add(markdown(e.Msg, w, "  ")...)
			}
		}
	}
}

// relatedHint tells, after the line counter, how to walk to the related tickets.
func relatedHint(n int) string {
	if n == 0 {
		return ""
	}
	return " · ↑↓: related · tab: section · enter: open"
}

// nearest is the link to id nearest to index i, or -1.
func nearest(links []link, id string, i int) int {
	best := -1
	for j, l := range links {
		if l.id == id && (best < 0 || abs(j-i) < abs(best-i)) {
			best = j
		}
	}
	return best
}

func abs(x int) int { return max(x, -x) }

// detailView shows the open ticket with a footer of buttons.
func (m *model) detailView() string {
	f, ok := m.settleTicket()
	if !ok {
		return "ticket disappeared"
	}
	back := "◀ back"
	if len(m.ticket.stack) > 0 {
		back = "◀ " + m.ticket.stack[len(m.ticket.stack)-1].id
	}
	bs := append([]footButton{keyButton(back, tea.KeyMsg{Type: tea.KeyEsc}), keyButton("▲", tea.KeyMsg{Type: tea.KeyPgUp}),
		keyButton("▼", tea.KeyMsg{Type: tea.KeyPgDown})}, m.actionButtons(f.t)...)
	foot := m.buttonBar(f.view, bs,
		m.tail(fmt.Sprintf("%d-%d/%d%s", f.off+1, f.end, len(f.doc.out), relatedHint(len(f.doc.links)))))
	if m.act.ask != nil {
		foot = trunc(m.askLine(), m.w)
	}
	return ticketBody(f, m.w) + "\n" + foot
}

// ticketFrame is the ticket screen as settled: the page, what of it is on screen and the
// lines marked (the selected related ticket, the heading tab moved to; -1 for none).
type ticketFrame struct {
	t                 *ticket.Ticket
	doc               *detailBuf // read only
	off, end, view    int
	selLine, headLine int
}

// settleTicket fits the open ticket's state to its page as it is now (a reload or a resize
// changes it): the selection, the offset, the section mark, the links that taps find. Not
// ok when the ticket is gone: then back to the board.
func (m *model) settleTicket() (ticketFrame, bool) {
	t, doc := m.d.a.ByID[m.ticket.id], m.ticketPage()
	if doc == nil {
		m.ticket.id, m.ticket.stack, m.ticket.sel = "", nil, -1 // nothing to go back through: the board
		return ticketFrame{}, false
	}
	lines, links := doc.out, doc.links
	view := m.pageView()
	moved := m.ticket.sel >= 0 && m.ticket.sel < len(links) && (m.ticket.back || m.ticket.line >= 0 && links[m.ticket.sel].line != m.ticket.line)
	m.ticket.back = false
	if m.ticket.sel >= 0 && m.ticket.at != "" && (moved || m.ticket.sel >= len(links) || links[m.ticket.sel].id != m.ticket.at) {
		// the links or their lines changed (a reload): the same ticket, or none; scrolled into
		// sight if it moved out. The page scrolled away from it (its line unchanged): none.
		if m.ticket.sel = nearest(links, m.ticket.at, m.ticket.sel); m.ticket.sel >= 0 {
			if l := links[m.ticket.sel].line; l < m.ticket.off || l >= m.ticket.off+view {
				m.ticket.off = revealAt(l, view)
			}
		}
	}
	if m.ticket.sel >= len(links) {
		m.ticket.sel = -1
	}
	m.ticket.off = max(0, min(m.ticket.off, len(lines)-view))
	if m.ticket.sel >= 0 && (links[m.ticket.sel].line < m.ticket.off || links[m.ticket.sel].line >= m.ticket.off+view) {
		m.ticket.sel = -1 // scrolled out of sight: nothing selected, as on Insights
	}
	f := ticketFrame{t: t, doc: doc, off: m.ticket.off, view: view, selLine: -1, headLine: -1}
	if m.ticket.head && (m.ticket.sec > len(doc.heads) || m.ticket.sec > 0 && doc.heads[m.ticket.sec-1] != m.ticket.secLine) {
		m.ticket.head = false // a reload moved the sections: no heading is the one tab moved to
	}
	if m.ticket.head && m.ticket.sec > 0 { // the section tab moved to
		f.headLine = doc.heads[m.ticket.sec-1]
	}
	m.ticket.line = -1
	if m.ticket.sel >= 0 { // the selected related ticket, highlighted
		f.selLine = links[m.ticket.sel].line
		m.ticket.line = f.selLine
	}
	f.end = min(len(lines), m.ticket.off+view)
	m.ticket.links = nil
	for _, l := range links {
		if l.line >= m.ticket.off && l.line < f.end {
			m.ticket.links = append(m.ticket.links, link{line: l.line - m.ticket.off, id: l.id})
		}
	}
	return f, true
}

// ticketBody draws the page lines on screen in w columns, the marked lines highlighted.
func ticketBody(f ticketFrame, w int) string {
	lines := slices.Clone(f.doc.out) // the page is kept: marked on a copy
	for _, l := range []int{f.headLine, f.selLine} {
		if l >= 0 {
			lines[l] = cursorPad(lines[l], w)
		}
	}
	return strings.Join(lines[f.off:f.end], "\n") + strings.Repeat("\n", f.view-(f.end-f.off))
}

// closedOf counts the closed tickets among ts.
func closedOf(ts []*ticket.Ticket) int {
	n := 0
	for _, t := range ts {
		if t.Status == ticket.Closed {
			n++
		}
	}
	return n
}

// related are the tickets the open one links to, by line: what tab walks and enter opens.
func (m *model) related() []link {
	if doc := m.ticketPage(); doc != nil {
		return doc.links
	}
	return nil
}

// relatedStep is j and k in a ticket, as on Insights: the next (previous) related ticket,
// scrolled into sight; past the first or the last, or with none, a line of the page. With
// none selected (it scrolled away) j takes the first one on screen, k the last one.
func (m *model) relatedStep(dir int) {
	links, view := m.related(), m.pageView()
	on := func(l link) bool { return l.line >= m.ticket.off && l.line < m.ticket.off+view }
	switch {
	case m.ticket.sel >= 0 && m.ticket.sel+dir >= 0 && m.ticket.sel+dir < len(links):
		m.ticket.sel += dir
	case m.ticket.sel < 0 && dir > 0 && slices.ContainsFunc(links, on):
		m.ticket.sel = slices.IndexFunc(links, on)
	case m.ticket.sel < 0 && dir < 0 && slices.ContainsFunc(links, on):
		for i := len(links) - 1; i >= 0; i-- {
			if on(links[i]) {
				m.ticket.sel = i
				break
			}
		}
	default:
		m.ticket.off, m.ticket.secOff = max(0, m.ticket.off+dir), -1 // clamped when drawn; scrolled
		return
	}
	m.ticket.at = links[m.ticket.sel].id
	if line := links[m.ticket.sel].line; !on(links[m.ticket.sel]) {
		m.ticket.off, m.ticket.secOff = revealAt(line, view), -1
	}
}

// sectionsOf is where the open ticket's sections start (its top, then each heading), its
// related tickets and how many lines it has.
func (m *model) sectionsOf() ([]int, []link, int) {
	l := m.ticketPage()
	if l == nil {
		return []int{0}, nil, 0
	}
	return append([]int{0}, l.heads...), l.links, len(l.out)
}

// sectionStep is tab in a ticket, as between the boxes of Insights: the next (previous)
// section at the top of the screen, around; its first related ticket is selected.
func (m *model) sectionStep(dir int) {
	secs, _, _ := m.sectionsOf()
	cur := m.ticket.sec
	if cur >= len(secs) || m.ticket.off != m.ticket.secOff || secs[cur] != m.ticket.secLine {
		cur = 0 // scrolled since: the section at the top of the screen
		for i, l := range secs {
			if l <= m.ticket.off {
				cur = i
			}
		}
	}
	m.sectionJump((cur + dir + len(secs)) % len(secs))
}

// sectionJump shows section i (1..9 is i+1) at the top and selects its first related ticket.
func (m *model) sectionJump(i int) {
	secs, links, n := m.sectionsOf()
	if i < 0 || i >= len(secs) {
		return
	}
	off := min(secs[i], max(0, n-m.pageView())) // as the page is drawn: the last ones below the top
	m.ticket.sec, m.ticket.off, m.ticket.secOff, m.ticket.secLine, m.ticket.sel, m.ticket.head = i, off, off, secs[i], -1, i > 0
	end := offEnd
	if i+1 < len(secs) {
		end = secs[i+1]
	}
	if j := slices.IndexFunc(links, func(l link) bool { return l.line >= secs[i] && l.line < end }); j >= 0 {
		m.ticket.sel, m.ticket.at = j, links[j].id
	}
}

// detailModeKey handles a key while a ticket is open.
func (m *model) detailModeKey(key string) tea.Cmd {
	if cmd, ok := m.actionKey(key); ok {
		return cmd
	}
	n := navOf(key)
	d, isDigit := digit(key)
	switch {
	case key == "enter" && m.ticket.sel >= 0 && m.ticket.sel < len(m.related()): // into the related ticket
		m.show(m.related()[m.ticket.sel].id)
	case isBack(key) || key == "enter":
		m.back()
	case n == navDown: // as on Insights: the items, the related tickets
		m.ticket.head = false
		m.relatedStep(1)
	case n == navUp:
		m.ticket.head = false
		m.relatedStep(-1)
	case n == navNext: // the boxes, its sections
		m.sectionStep(1)
	case n == navPrev:
		m.sectionStep(-1)
	case isDigit:
		m.sectionJump(d - 1)
	case key == "?":
		m.chrome.help = true
	default:
		m.ticket.head = false
		m.detailKey(key)
	}
	return nil
}
