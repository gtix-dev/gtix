package monitor

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// The tabbed layout is for phones and small terminals: a two-line summary, a tab bar with the
// primary panels and a "More" menu for the others. The primary panels (in progress, in
// review, next) are stacked, full width, each as tall as its rows need (Next at most readyRows
// while others want room), so all three are in sight, and the other panels with a tab below
// them in the room they leave; any other panel
// is shown alone at full height, in the same box. Only the More menu lists its entries as
// cards.

// compactHeader is the summary in two lines: as much of the full one as the width takes,
// down to the short form on a phone.
func (d *data) compactHeader(width int, sy synced) string {
	short := sTitle.Render("gtix") + " " + d.syncState(true, sy)
	if sc := d.scopeLabel(true); sc != "" {
		short = sTitle.Render("gtix") + " " + sc + " " + d.syncState(true, sy)
	}
	medium := sTitle.Render("gtix")
	if sc := d.scopeLabel(false); sc != "" {
		medium += " " + sc
	}
	medium += "  " + d.syncState(false, sy)
	line1 := firstFit(width-6, d.fullTitle(sy), medium, short) // room for the clock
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
		wrapped := wrapLines(r.title, tw, "")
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
			lines[i] = cursorPad(l, width)
		}
	}
	return lines
}

// tabs is what the tab bar holds before More: the panels with a tab, in order, and their
// labels; primary counts the primary ones, full says they have their long names.
type tabs struct {
	keys    []panelID
	labels  []string
	primary int
	full    bool
	tiny    bool // the shortest names: More is only ▾
}

// tinyNames are the primary tabs' names on the narrowest screens, where only those differ.
var tinyNames = map[panelID]string{pReview: "Rev", pFound: "Fnd"}

// tabLayout decides which panels have a tab at this width: the primary ones (named in full
// when the bar fits), then the others in order while they fit, leaving room for More. The
// tab bar, the More menu (the rest), the focus order, how a panel is drawn and where back
// goes all follow it. It does not depend on the focus.
func (m *model) tabLayout(ps panelList) tabs {
	var t tabs
	var long []string
	for _, k := range tabbedKeys {
		if i := ps.index(k); i >= 0 {
			q := ps[i]
			t.keys = append(t.keys, q.key)
			t.labels = append(t.labels, fmt.Sprintf("%s %d", q.short, q.n))
			long = append(long, fmt.Sprintf("%s %d", cmp.Or(panelSpecs[q.key].long, q.short), q.n))
		}
	}
	t.primary = len(t.keys)
	warned := "" // More carries a "!" while Warnings have no tab
	if ps.has(pWarnings) {
		warned = "!"
	}
	// narrow: the counts go first (each panel's title has them), then the longer names, so
	// that More keeps its room
	bare := false // no counts on any tab
	if barWidth(append(slices.Clone(t.labels), warned+"More ▾")) > m.w {
		bare = true
		for i, k := range t.keys {
			t.labels[i] = ps[ps.index(k)].short
		}
		if barWidth(append(slices.Clone(t.labels), warned+"More ▾")) > m.w {
			for i, k := range t.keys {
				t.labels[i] = cmp.Or(tinyNames[k], t.labels[i])
			}
			t.tiny = true
		}
	}
	if barWidth(append(slices.Clone(long), warned+"More panels ▾")) <= m.w {
		t.labels, t.full = long, true
	}
	for j, k := range secondaryTabs {
		if i := ps.index(k); i >= 0 {
			q := ps[i]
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
				if r.key == pWarnings {
					warn = "!"
				}
			}
			more = warn + more
			l := q.short
			if q.n >= 0 && !bare {
				l = fmt.Sprintf("%s %d", q.short, q.n)
			}
			if k == pWarnings {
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
func (m *model) hasTab(key panelID) bool {
	if !m.tabbed() {
		return true
	}
	return slices.Contains(m.tabLayout(m.d.panels(m.board.filter, m.prefs)).keys, key)
}

func (m *model) tabbedView() string {
	ps, order := m.screen()
	p := ps[order[m.focusIndex(ps, order)]]
	m.numbers(ps)
	w := m.w
	head := m.d.compactHeader(w, m.sync.shown)

	// Tab bar: the panels with a tab, then More (named after the panel shown when it has none).
	bar := m.tabLayout(ps)
	labels, panels := slices.Clone(bar.labels), slices.Clone(bar.keys)
	more := "More ▾"
	warn := ps.has(pWarnings) && !slices.Contains(panels, pWarnings)
	if !slices.Contains(panels, p.key) && p.key != pMore {
		more = p.short + " ▾"
	} else if bar.full && len(labels) == bar.primary {
		more = "More panels ▾" // the long names, and no other tab took the room
	}
	if warn {
		more = sBad.Render("!") + more
	}
	if barWidth(append(slices.Clone(labels), more)) > w { // a long panel name does not fit: More
		more = "More ▾"
		if bar.tiny {
			more = "▾"
		}
		if warn {
			more = sBad.Render("!") + more
		}
	}
	active := slices.Index(panels, p.key)
	if active < 0 {
		active = len(labels)
	}
	labels = append(labels, more)
	panels = append(panels, pMore)
	tabs := m.tabBar(2, labels, panels, active)
	if band := m.stacked(ps, p); band != nil {
		if m.zoomed() { // the focused one of the stack alone, at full height
			p.title += zoomHint
			band = []panel{p}
		}
		return m.stackedView(head, tabs, band, bar.keys)
	}

	// Panel title line, then cards.
	title := sTitle.Render(p.title)
	if m.board.filter != "" {
		title += sWarn.Render(" · filter \"" + m.board.filter + "\"")
	}
	bodyTop := 4
	bodyH := max(m.h-bodyTop-1, 3)
	titleLines := 2
	if p.key == pMore || w >= 90 {
		titleLines = 1
	}
	f := m.settleCards(p, bodyTop, bodyH, titleLines)
	foot := m.compactFooter(bodyTop+bodyH, bar.keys)
	return strings.Join(append([]string{head, tabs, trunc(title, w)}, append(cardsBody(f, w), foot)...), "\n")
}

// cardsFrame is a panel drawn as cards (the More menu) as settled: its cards, those shown in
// full from off, and how many follow behind a "+N more" line (0: none, or no room for it).
type cardsFrame struct {
	p                panel
	cards            [][]string
	off, shown, rest int
	bodyH            int
}

// settleCards fits the panel's list to bodyH lines of cards starting at line top: the
// cursor on a row still there, with a card of context in sight; the offset, the cards in
// sight noted for the keys, the hits taps find. The cards are drawn to measure them.
func (m *model) settleCards(p panel, top, bodyH, titleLines int) cardsFrame {
	w := m.w
	sel := min(m.list(p.key).sel, max(0, len(p.rows)-1))
	m.list(p.key).sel = sel
	cards := make([][]string, len(p.rows))
	for i, r := range p.rows {
		cards[i] = card(r, w, titleLines, i == sel)
	}
	// Keep the selected card and one card of context visible, leaving a line for "+N more".
	mg := m.margin(max(m.list(p.key).span, 3))
	off := min(m.list(p.key).off, max(0, sel-mg))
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
	m.list(p.key).off = off
	f := cardsFrame{p: p, cards: cards, off: off, bodyH: bodyH}
	lines := 0 // of the body so far
	if len(p.rows) == 0 {
		lines++ // what the empty panel says
	}
	for i := off; i < len(cards); i++ {
		need := len(cards[i])
		if i < len(cards)-1 && (f.shown > 0 || need < bodyH) {
			need++ // more after it: the "+N more" line must fit too (a first card that fills the body shows anyway)
		}
		if lines+need > bodyH {
			if rest := len(cards) - i; lines < bodyH {
				f.rest = rest
				lines++
				m.chrome.hits = append(m.chrome.hits, hit{y0: top + lines - 1, y1: top + lines, idx: i, more: true})
			}
			break
		}
		m.chrome.hits = append(m.chrome.hits, hit{y0: top + lines, y1: top + lines + len(cards[i]), idx: i})
		lines += len(cards[i])
		f.shown++
	}
	m.list(p.key).span = max(f.shown, 1)
	return f
}

// cardsBody draws the settled cards in w columns, bodyH lines.
func cardsBody(f cardsFrame, w int) []string {
	var body []string
	if len(f.p.rows) == 0 {
		body = append(body, sDim.Render(f.p.empty))
	}
	for _, c := range f.cards[f.off : f.off+f.shown] {
		body = append(body, c...)
	}
	if f.rest > 0 {
		body = append(body, trunc(sDim.Render(fmt.Sprintf("… +%d more · swipe or j/k", f.rest)), w))
	}
	for len(body) < f.bodyH {
		body = append(body, "")
	}
	return body
}

// stacked returns the panels to stack when p is one of them: the primary ones when the screen
// has room for each with a row, then, in the room they leave, the other panels with a tab in
// the bar's order, each in full or, the last one, with a few rows at least. Any other panel is
// drawn alone, in a box all the same; nil for the More menu, whose entries are cards.
func (m *model) stacked(ps panelList, p panel) []panel {
	var band panelList
	for _, k := range tabbedKeys {
		if i := ps.index(k); i >= 0 {
			band = append(band, ps[i])
		}
	}
	room := m.h - 4 // the header, counts and tabs, the footer
	if i := band.index(pFound); 4*len(band) > room && p.key != pFound && i >= 0 {
		band = slices.Delete(band, i, i+1) // no room for the search results too: Now, Review and Next without them
	}
	if 4*len(band) > room { // a border, title and row each
		band = nil
	}
	if band != nil {
		used := 0
		for _, q := range band {
			used += fits(q) // a long Ready list scrolls: the others get the room
		}
		for _, k := range m.tabLayout(ps).keys {
			if slices.Contains(tabbedKeys, k) {
				continue // a primary panel: stacked above, or left out for want of room
			}
			i := ps.index(k) // there: the bar is made of ps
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
	case band.has(p.key):
		return band
	case p.key != pMore:
		return []panel{p} // any other panel, from a tab or the More menu: a box of its own
	}
	return nil // the More menu: its entries as cards
}

// stackedView draws the primary panels one below the other, full width, as the dashboard
// draws a column: each as tall as its rows need while they fit, tapped and scrolled the same
// way (by their rectangles).
func (m *model) stackedView(head, tabs string, band []panel, tabKeys []panelID) string {
	top := 3
	hs := share(band, m.h-top-1, 4)
	if len(band) == 1 { // alone: at full height, as the docs say (never below what share gave)
		hs[0] = max(hs[0], m.h-top-1)
	}
	if n := len(band); n > 1 && !slices.Contains(tabbedKeys, band[n-1].key) {
		// the stack took others in its room (stacked): each in full, the last one the rest
		rest := m.h - top - 1
		for i, p := range band[:n-1] {
			hs[i] = fits(p)
			rest -= hs[i]
		}
		hs[n-1] = min(rest, want(band[n-1]))
	}
	var boxes []boxFrame
	y := top
	for i, p := range band {
		if m.board.filter != "" && len(band) == 1 { // alone: its title names the search, as the cards did
			p.title += sWarn.Render(" · filter \"" + m.board.filter + "\"")
		}
		boxes = append(boxes, m.settleBox(p, m.w, hs[i]))
		m.chrome.rects = append(m.chrome.rects, rect{key: p.key, x: 0, y: y, w: m.w, h: hs[i]})
		y += hs[i]
	}
	lines := []string{head, tabs}
	for _, b := range boxes {
		lines = append(lines, drawBox(b))
	}
	for ; y < m.h-1; y++ {
		lines = append(lines, "")
	}
	return strings.Join(append(lines, m.compactFooter(y, tabKeys)), "\n")
}

// compactFooter is the tabbed layout's last line: its buttons, the filter being typed, or an
// error.
func (m *model) compactFooter(y int, tabs []panelID) string {
	switch m.prompt(askFirst) { // what is being typed, before an error: as on the dashboard
	case promptAsk:
		return trunc(m.askLine(), m.w)
	case promptScope:
		return m.scopeFindLine()
	case promptFilter:
		return typing(sTitle.Render("find: "), m.board.filter, "  enter ok · esc clear", m.w)
	}
	if m.err != nil {
		return trunc(sBad.Render(m.err.Error()), m.w)
	}
	// on a panel from the More menu, and on the menu, the last button goes back
	last := lastQuit
	if !slices.Contains(tabs, m.board.focus) {
		last = lastBack
	}
	bs := m.screenButtons(true, "i stats", last)
	if m.board.filter != "" {
		bs = append([]footButton{m.filterChip()}, bs...)
	}
	return m.buttonBar(y, bs, m.tail("tap: open · swipe: scroll"))
}
