package monitor

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The tabbed layout is for phones and small terminals: a two-line summary, a tab bar with the
// primary panels and a "More" menu for the others. The primary panels (in progress, in
// review, next) are stacked, full width, each as tall as its rows need, so all three are in
// sight, and the other panels with a tab below them in the room they leave; any other panel
// is shown alone at full height, in the same box. Only the More menu lists its entries as
// cards.

// compactHeader is the summary in two lines: as much of the full one as the width takes,
// down to the short form on a phone.
func (d *data) compactHeader(width int) string {
	short := sTitle.Render("gtix") + " " + d.syncState(true)
	if sc := d.scopeLabel(true); sc != "" {
		short = sTitle.Render("gtix") + " " + sc + " " + d.syncState(true)
	}
	medium := sTitle.Render("gtix")
	if sc := d.scopeLabel(false); sc != "" {
		medium += " " + sc
	}
	medium += "  " + d.syncState(false)
	line1 := firstFit(width-6, d.fullTitle(), medium, short) // room for the clock
	line1 = withClock(line1, sDim.Render(d.now.Local().Format("15:04")), width)
	return trunc(line1, width) + "\n" + trunc(d.countsLine(width), width)
}

// card renders a row as lines of the given width: lead and suffix, then the wrapped title.
func card(r row, width, titleLines int, selected bool) []string {
	r = r.fitted(width)
	head := r.pre + r.lead
	if r.suffix != "" {
		head += "  " + r.suffix
	}
	lines := []string{trunc(head, width)}
	if r.title != "" { // under its lead, deeper for an expanded child
		indent := strings.Repeat("  ", r.depth+1)
		tw := max(width-len(indent), 1)
		wrapped := strings.Split(ansi.Wrap(r.title, tw, ""), "\n")
		if len(wrapped) > titleLines {
			wrapped = wrapped[:titleLines]
			wrapped[titleLines-1] = trunc(wrapped[titleLines-1]+" …", tw)
		}
		for _, w := range wrapped {
			lines = append(lines, trunc(indent+w, width)) // a very narrow screen cuts the indent too
		}
	}
	if selected {
		for i, l := range lines {
			plain := ansi.Strip(l)
			lines[i] = sCursor.Render(plain + strings.Repeat(" ", max(0, width-lipgloss.Width(plain))))
		}
	}
	return lines
}

// tabs is what the tab bar holds before More: the panels with a tab, in order, and their
// labels; primary counts the primary ones, full says they have their long names.
type tabs struct {
	keys, labels []string
	primary      int
	full         bool
}

// tabLayout decides which panels have a tab at this width: the primary ones (named in full
// when the bar fits), then the others in order while they fit, leaving room for More. The
// tab bar, the More menu (the rest), the focus order, how a panel is drawn and where back
// goes all follow it. It does not depend on the focus.
func (m *model) tabLayout(ps []panel) tabs {
	var t tabs
	var long []string
	for _, k := range tabbedKeys {
		for _, q := range ps {
			if q.key == k {
				t.keys = append(t.keys, q.key)
				t.labels = append(t.labels, fmt.Sprintf("%s %d", q.short, q.n))
				long = append(long, fmt.Sprintf("%s %d", cmp.Or(tabNames[q.key], q.short), q.n))
			}
		}
	}
	t.primary = len(t.keys)
	warned := "" // More carries a "!" while Warnings have no tab
	if slices.ContainsFunc(ps, func(q panel) bool { return q.key == "warnings" }) {
		warned = "!"
	}
	if barWidth(append(slices.Clone(long), warned+"More panels ▾")) <= m.w {
		t.labels, t.full = long, true
	}
	for j, k := range secondaryTabs {
		for _, q := range ps {
			if q.key != k {
				continue
			}
			// the room More needs with this one a tab: named after a panel left to it when that
			// one is shown, marked when Warnings are left to it
			more, warn := "More ▾", ""
			for _, r := range ps {
				if !slices.Contains(secondaryTabs[j+1:], r.key) {
					continue
				}
				if lipgloss.Width(r.short+" ▾") > lipgloss.Width(more) {
					more = r.short + " ▾"
				}
				if r.key == "warnings" {
					warn = "!"
				}
			}
			more = warn + more
			l := q.short
			if q.n >= 0 {
				l = fmt.Sprintf("%s %d", q.short, q.n)
			}
			if k == "warnings" {
				l = sBad.Render("! ") + l
			}
			if barWidth(append(slices.Clone(t.labels), l, more)) > m.w {
				return t // no room: this one and the rest are in the More menu, in order
			}
			t.keys, t.labels = append(t.keys, k), append(t.labels, l)
		}
	}
	return t
}

// hasTab says the panel has a tab of its own: it is part of the board, not of the More menu.
func (m *model) hasTab(key string) bool {
	if !m.tabbed() {
		return true
	}
	return slices.Contains(m.tabLayout(m.d.panels(m.filter)).keys, key)
}

// tabNames are the tabs' full names, for a screen wide enough for all of them.
var tabNames = map[string]string{"active": "In progress", "review": "In review", "ready": "Ready · next"}

// barWidth is the width of labels drawn as buttons: "[label] " each.
func barWidth(labels []string) int {
	w := 0
	for _, l := range labels {
		w += lipgloss.Width(l) + 3
	}
	return w - 1
}

func (m *model) tabbedView() string {
	ps, order := m.screen()
	p := ps[order[m.focusIndex(ps, order)]]
	m.numbers(ps, order)
	w := m.w
	head := m.d.compactHeader(w)

	// Tab bar: the panels with a tab, then More (named after the panel shown when it has none).
	bar := m.tabLayout(ps)
	labels, panels := slices.Clone(bar.labels), slices.Clone(bar.keys)
	more := "More ▾"
	warn := slices.ContainsFunc(ps, func(q panel) bool { return q.key == "warnings" }) && !slices.Contains(panels, "warnings")
	if !slices.Contains(panels, p.key) && p.key != "more" {
		more = p.short + " ▾"
	} else if bar.full && len(labels) == bar.primary {
		more = "More panels ▾" // the long names, and no other tab took the room
	}
	if warn {
		more = sBad.Render("!") + more
	}
	if barWidth(append(slices.Clone(labels), more)) > w { // a long panel name does not fit: More
		more = "More ▾"
		if warn {
			more = sBad.Render("!") + more
		}
	}
	active := slices.Index(panels, p.key)
	if active < 0 {
		active = len(labels)
	}
	labels = append(labels, more)
	panels = append(panels, "more")
	tabs := m.tabBar(2, labels, panels, active)
	if band := m.stacked(ps, p); band != nil {
		return m.stackedView(head, tabs, band, bar.keys)
	}

	// Panel title line, then cards.
	title := sTitle.Render(p.title)
	if m.filter != "" {
		title += sWarn.Render(" · filter \"" + m.filter + "\"")
	}
	bodyTop := 4
	bodyH := max(m.h-bodyTop-1, 3)
	titleLines := 2
	if p.key == "more" || w >= 90 {
		titleLines = 1
	}
	sel := min(m.sel[p.key], max(0, len(p.rows)-1))
	m.sel[p.key] = sel
	cards := make([][]string, len(p.rows))
	for i, r := range p.rows {
		cards[i] = card(r, w, titleLines, i == sel)
	}
	// Keep the selected card and one card of context visible, leaving a line for "+N more".
	mg := m.margin(max(m.span[p.key], 3))
	off := min(m.off[p.key], max(0, sel-mg))
	need := min(sel+mg, len(cards)-1)
	for off < sel {
		used := 0
		for i := off; i <= need; i++ {
			used += len(cards[i])
		}
		if need < len(cards)-1 {
			used++ // the "+N more" line
		}
		if used <= bodyH {
			break
		}
		off++
	}
	m.off[p.key] = off
	shown := 0
	defer func() { m.span[p.key] = max(shown, 1) }()
	var body []string
	if len(p.rows) == 0 {
		body = append(body, sDim.Render(p.empty))
	}
	for i := off; i < len(cards); i++ {
		need := len(cards[i])
		if i < len(cards)-1 && (shown > 0 || need < bodyH) {
			need++ // more after it: the "+N more" line must fit too (a first card that fills the body shows anyway)
		}
		if len(body)+need > bodyH {
			if rest := len(cards) - i; len(body) < bodyH {
				body = append(body, trunc(sDim.Render(fmt.Sprintf("… +%d more · swipe or j/k", rest)), m.w))
				m.hits = append(m.hits, hit{y0: bodyTop + len(body) - 1, y1: bodyTop + len(body), idx: i, more: true})
			}
			break
		}
		m.hits = append(m.hits, hit{y0: bodyTop + len(body), y1: bodyTop + len(body) + len(cards[i]), idx: i})
		body = append(body, cards[i]...)
		shown++
	}
	for len(body) < bodyH {
		body = append(body, "")
	}

	foot := m.compactFooter(bodyTop+bodyH, bar.keys)
	return strings.Join(append([]string{head, tabs, trunc(title, w)}, append(body, foot)...), "\n")
}

// stacked returns the panels to stack when p is one of them: the primary ones when the screen
// has room for each with a row, then, in the room they leave, the other panels with a tab in
// the bar's order, each in full or, the last one, with a few rows at least. Any other panel is
// drawn alone, in a box all the same; nil for the More menu, whose entries are cards.
func (m *model) stacked(ps []panel, p panel) []panel {
	var band []panel
	for _, k := range tabbedKeys {
		for _, q := range ps {
			if q.key == k {
				band = append(band, q)
			}
		}
	}
	room := m.h - 4 // the header, counts and tabs, the footer
	if i := slices.IndexFunc(band, func(q panel) bool { return q.key == "found" }); 4*len(band) > room && p.key != "found" && i >= 0 {
		band = slices.Delete(band, i, i+1) // no room for the search results too: Now, Review and Next without them
	}
	if 4*len(band) > room { // a border, title and row each
		band = nil
	}
	if band != nil {
		used := 0
		for _, q := range band {
			used += want(q)
		}
		for _, k := range m.tabLayout(ps).keys {
			if slices.Contains(tabbedKeys, k) {
				continue // a primary panel: stacked above, or left out for want of room
			}
			i := slices.IndexFunc(ps, func(q panel) bool { return q.key == k }) // there: the bar is made of ps
			if need := want(ps[i]); used+need <= room {
				band, used = append(band, ps[i]), used+need
				continue
			}
			if room-used >= 7 { // the last one: a border, its title, three rows and "+N more"
				band = append(band, ps[i])
			}
			break
		}
	}
	switch {
	case slices.ContainsFunc(band, func(q panel) bool { return q.key == p.key }):
		return band
	case p.key != "more":
		return []panel{p} // any other panel, from a tab or the More menu: a box of its own
	}
	return nil // the More menu: its entries as cards
}

// stackedView draws the primary panels one below the other, full width, as the dashboard
// draws a column: each as tall as its rows need while they fit, tapped and scrolled the same
// way (by their rectangles).
func (m *model) stackedView(head, tabs string, band []panel, tabKeys []string) string {
	top := 3
	hs := share(band, m.h-top-1, 4)
	if len(band) == 1 { // alone: at full height, as the docs say (never below what share gave)
		hs[0] = max(hs[0], m.h-top-1)
	}
	if n := len(band); n > 1 && !slices.Contains(tabbedKeys, band[n-1].key) {
		// the stack took others in its room (stacked): each in full, the last one the rest
		rest := m.h - top - 1
		for i, p := range band[:n-1] {
			hs[i] = want(p)
			rest -= hs[i]
		}
		hs[n-1] = min(rest, want(band[n-1]))
	}
	lines := []string{head, tabs}
	y := top
	for i, p := range band {
		if m.filter != "" && len(band) == 1 { // alone: its title names the search, as the cards did
			p.title += sWarn.Render(" · filter \"" + m.filter + "\"")
		}
		lines = append(lines, m.box(p, m.w, hs[i]))
		m.rects = append(m.rects, rect{key: p.key, x: 0, y: y, w: m.w, h: hs[i]})
		y += hs[i]
	}
	for ; y < m.h-1; y++ {
		lines = append(lines, "")
	}
	return strings.Join(append(lines, m.compactFooter(y, tabKeys)), "\n")
}

// compactFooter is the tabbed layout's last line: its buttons, the filter being typed, or an
// error.
func (m *model) compactFooter(y int, tabs []string) string {
	if m.ask != nil { // an action waiting for its confirmation or reason, as on the dashboard: before an error
		return trunc(m.askLine(), m.w)
	}
	if m.scopeTyping { // what is being typed, before an error: as on the dashboard
		return m.scopeFindLine()
	}
	if m.filtering {
		return typing(sTitle.Render("find: "), m.filter, "  enter ok · esc clear", m.w)
	}
	if m.err != nil {
		return trunc(sBad.Render(m.err.Error()), m.w)
	}
	// on a panel from the More menu, and on the menu, the last button goes back
	last := "quit"
	if !slices.Contains(tabs, m.focus) {
		last = "back"
	}
	labels, keys := m.screenButtons(true, "i stats", last)
	if m.filter != "" {
		labels = append([]string{"✕ " + m.filter}, labels...)
		keys = append([]tea.KeyMsg{clearFilterKey}, keys...)
	}
	return m.buttonBar(y, labels, keys, m.tail("tap: open · swipe: scroll"))
}

// typing is a line where text is typed: the label, the text with its cursor, and the hint
// when it fits; text too long for the width keeps its end, where the cursor is, in sight.
func typing(label, text, hint string, w int) string {
	line := label + text + "█"
	if lipgloss.Width(line+hint) <= w {
		return line + sDim.Render(hint)
	}
	if lipgloss.Width(line) <= w {
		return line
	}
	if w < 3 { // too narrow for a character, "…" and the cursor: the cursor
		return strings.Repeat("█", max(0, min(w, 1)))
	}
	if lipgloss.Width(label) > w-3 { // a label too wide: cut it, so that a character and the cursor show
		label = trunc(label, max(0, w-3))
	}
	room := max(0, w-lipgloss.Width(label)-2) // "…" and the cursor
	r := []rune(text)
	for len(r) > 1 && lipgloss.Width(string(r)) > room {
		r = r[1:]
	}
	if len(r) == 1 && lipgloss.Width(string(r)) > room { // a wide last character: it, and the cursor
		return trunc(label, max(0, w-lipgloss.Width(string(r))-1)) + string(r) + "█"
	}
	return trunc(label+"…"+string(r)+"█", w)
}
