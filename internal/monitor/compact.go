package monitor

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/ticket"
)

// The tabbed layout is for phones and small terminals: a two-line summary, a tab bar with the
// primary panels and a "More" menu for the others, one panel at full height, rows as cards.

// compactHeader is the summary in two short lines.
func (d *data) compactHeader(width int) string {
	a := d.a
	sync := ""
	switch {
	case !d.s.Git:
		sync = sDim.Render("plain")
	case !d.sync.Remote:
		sync = sDim.Render("no remote")
	case !d.sync.Tracking:
		sync = sWarn.Render("unsynced")
	default:
		sync = fmt.Sprintf("↑%d↓%d", d.sync.Ahead, d.sync.Behind)
		if d.sync.Ahead+d.sync.Behind > 0 {
			sync = sWarn.Render(sync)
		}
	}
	if u := d.uncommitted(); u != "" {
		sync += " " + u
	}
	if d.syncMsg != "" {
		sync += " " + d.syncMsg
	}
	clock := sDim.Render(d.now.Local().Format("15:04"))
	line1 := sTitle.Render("gtix") + " " + sync
	if sc := d.scopeLabel(true); sc != "" {
		line1 = sTitle.Render("gtix") + " " + sc + " " + sync
	}
	if gap := width - lipgloss.Width(line1) - lipgloss.Width(clock); gap > 0 {
		line1 += strings.Repeat(" ", gap) + clock
	}
	closed := a.Counts[ticket.Closed]
	pct := 0
	if a.Total > 0 {
		pct = closed * 100 / a.Total
	}
	line2 := fmt.Sprintf("%s%d %s%d %s%d %s%d %s%d %s%d %s %d%%",
		statusMark(ticket.Open), a.Counts[ticket.Open], statusMark(ticket.InProgress), a.Counts[ticket.InProgress],
		statusMark(ticket.InReview), a.Counts[ticket.InReview], statusMark(ticket.Closed), closed,
		sTitle.Render("▶"), len(a.Ready), sBad.Render("⟵"), len(a.Blocked), progressBar(pct, 8), pct)
	return ansi.Truncate(line1, width, "…") + "\n" + ansi.Truncate(line2, width, "…")
}

// card renders a row as lines of the given width: lead and suffix, then the wrapped title.
func card(r row, width, titleLines int, selected bool) []string {
	head := r.lead
	if r.suffix != "" {
		head += "  " + r.suffix
	}
	lines := []string{ansi.Truncate(head, width, "…")}
	if r.title != "" {
		wrapped := strings.Split(ansi.Wrap(r.title, width-2, ""), "\n")
		if len(wrapped) > titleLines {
			wrapped = wrapped[:titleLines]
			wrapped[titleLines-1] = ansi.Truncate(wrapped[titleLines-1]+" …", width-2, "…")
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

func (m *model) tabbedView() string {
	ps, order := m.screen()
	p := ps[order[m.focusIndex(ps, order)]]
	w := m.w
	head := m.d.compactHeader(w)

	// Tab bar: primary panels, then More (or the secondary panel being shown).
	var labels []string
	var keys []tea.KeyMsg
	active := -1
	for _, k := range tabbedKeys {
		for _, q := range ps {
			if q.key == k {
				if q.key == p.key {
					active = len(labels)
				}
				labels = append(labels, fmt.Sprintf("%s %d", q.short, q.n))
				keys = append(keys, focusKey(q.key))
			}
		}
	}
	more := "More ▾"
	if !slices.Contains(tabbedKeys, p.key) && p.key != "more" {
		more = p.short + " ▾"
	}
	if slices.ContainsFunc(ps, func(q panel) bool { return q.key == "warnings" }) {
		more = sBad.Render("!") + more
	}
	if !slices.Contains(tabbedKeys, p.key) {
		active = len(labels)
	}
	labels = append(labels, more)
	keys = append(keys, focusKey("more"))
	tabs := m.buttonBar(2, labels, keys, "", active)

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

	footLabels := []string{"/ find", "s sync", "i stats", "? help", "q"}
	footKeys := []tea.KeyMsg{runeKey('/'), runeKey('s'), runeKey('i'), runeKey('?'), runeKey('q')}
	tail := m.tail("tap: open · swipe: scroll")
	if m.filter != "" {
		footLabels = append([]string{"✕ " + m.filter}, footLabels...)
		footKeys = append([]tea.KeyMsg{{Type: tea.KeyEsc}}, footKeys...)
	}
	if m.filtering {
		tail = ""
	}
	foot := m.buttonBar(bodyTop+bodyH, footLabels, footKeys, tail)
	if m.filtering {
		foot = sTitle.Render("find: ") + m.filter + "█" + sDim.Render("  enter ok · esc clear")
	}
	if m.err != nil {
		foot = ansi.Truncate(sBad.Render(m.err.Error()), w, "…")
	}
	return strings.Join(append([]string{head, tabs, ansi.Truncate(title, w, "…")}, append(body, foot)...), "\n")
}

// focusKey is a synthetic key that focuses a panel; key() understands "focus:<key>".
func focusKey(panelKey string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("\x00focus:" + panelKey)}
}
