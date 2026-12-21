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
// sight; the others, and the primary ones on a screen too short for three, show one at a
// time at full height, rows as cards.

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
	head := r.lead
	if r.suffix != "" {
		head += "  " + r.suffix
	}
	lines := []string{trunc(head, width)}
	if r.title != "" {
		wrapped := strings.Split(ansi.Wrap(r.title, width-2, ""), "\n")
		if len(wrapped) > titleLines {
			wrapped = wrapped[:titleLines]
			wrapped[titleLines-1] = trunc(wrapped[titleLines-1]+" …", width-2)
		}
		for _, w := range wrapped {
			lines = append(lines, "  "+w)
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
	w := m.w
	head := m.d.compactHeader(w)

	// Tab bar: primary panels, then More (or the secondary panel being shown); with their
	// full names when the whole bar fits.
	var labels, long, panels []string
	active := -1
	for _, k := range tabbedKeys {
		for _, q := range ps {
			if q.key == k {
				if q.key == p.key {
					active = len(labels)
				}
				labels = append(labels, fmt.Sprintf("%s %d", q.short, q.n))
				long = append(long, fmt.Sprintf("%s %d", cmp.Or(tabNames[q.key], q.short), q.n))
				panels = append(panels, q.key)
			}
		}
	}
	more, moreLong := "More ▾", "More panels ▾"
	if !slices.Contains(tabbedKeys, p.key) && p.key != "more" {
		more, moreLong = p.short+" ▾", p.short+" ▾"
	}
	if slices.ContainsFunc(ps, func(q panel) bool { return q.key == "warnings" }) {
		more, moreLong = sBad.Render("!")+more, sBad.Render("! ")+moreLong
	}
	if !slices.Contains(tabbedKeys, p.key) {
		active = len(labels)
	}
	labels, long = append(labels, more), append(long, moreLong)
	panels = append(panels, "more")
	if barWidth(long) <= w {
		labels = long
	}
	tabs := m.tabBar(2, labels, panels, active)
	if band := m.stacked(ps, p); band != nil {
		return m.stackedView(head, tabs, band)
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
		if len(body)+len(cards[i]) > bodyH {
			if rest := len(cards) - i; len(body) < bodyH {
				body = append(body, sDim.Render(fmt.Sprintf("… +%d more · swipe or j/k", rest)))
				m.hits = append(m.hits, hit{y0: bodyTop + len(body) - 1, y1: bodyTop + len(body), idx: i})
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

	foot := m.compactFooter(bodyTop + bodyH)
	return strings.Join(append([]string{head, tabs, trunc(title, w)}, append(body, foot)...), "\n")
}

// stacked returns the primary panels to stack when p is one of them and the screen has room
// for each with a row; nil for one panel at a time.
func (m *model) stacked(ps []panel, p panel) []panel {
	if !slices.Contains(tabbedKeys, p.key) {
		return nil
	}
	var band []panel
	for _, k := range tabbedKeys {
		for _, q := range ps {
			if q.key == k {
				band = append(band, q)
			}
		}
	}
	if 3+4*len(band)+1 > m.h { // the header and tabs, a border, title and row each, the footer
		return nil
	}
	return band
}

// stackedView draws the primary panels one below the other, full width, as the dashboard
// draws a column: each as tall as its rows need while they fit, tapped and scrolled the same
// way (by their rectangles).
func (m *model) stackedView(head, tabs string, band []panel) string {
	top := 3
	hs := share(band, m.h-top-1, 4)
	lines := []string{head, tabs}
	y := top
	for i, p := range band {
		lines = append(lines, m.box(p, m.w, hs[i]))
		m.rects = append(m.rects, rect{key: p.key, x: 0, y: y, w: m.w, h: hs[i]})
		y += hs[i]
	}
	for ; y < m.h-1; y++ {
		lines = append(lines, "")
	}
	return strings.Join(append(lines, m.compactFooter(y)), "\n")
}

// compactFooter is the tabbed layout's last line: its buttons, the filter being typed, or an
// error.
func (m *model) compactFooter(y int) string {
	if m.err != nil {
		return trunc(sBad.Render(m.err.Error()), m.w)
	}
	if m.scopeTyping {
		return m.scopeFindLine()
	}
	if m.filtering {
		return sTitle.Render("find: ") + m.filter + "█" + sDim.Render("  enter ok · esc clear")
	}
	// on a panel from the More menu, and on the menu, the last button goes back
	last := "quit"
	if !slices.Contains(tabbedKeys, m.focus) {
		last = "back"
	}
	labels, keys := m.screenButtons(true, "i stats", last)
	if m.filter != "" {
		labels = append([]string{"✕ " + m.filter}, labels...)
		keys = append([]tea.KeyMsg{clearFilterKey}, keys...)
	}
	return m.buttonBar(y, labels, keys, m.tail("tap: open · swipe: scroll"))
}
