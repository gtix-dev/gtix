package monitor

import (
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// tail is the footer's right part: a fresh note, else the given hint.
func (m *model) tail(hint string) string {
	if m.chrome.note != "" && m.o.now().Sub(m.chrome.noteAt) < noteTTL {
		return m.chrome.note
	}
	return hint
}

// screenButtons are the footer buttons of the board and of Insights, the same on both but
// for the other screen's (i) and the last: "quit" (q, tapped twice), "back" (esc) or none.
// A phone gets the short set, with the other screen's button in the same place.
func (m *model) screenButtons(compact bool, other string, last lastButton) []footButton {
	bs := []footButton{keyButton(other, runeKey('i')), keyButton("/ filter", runeKey('/')), keyButton("s sync", runeKey('s')),
		keyButton("r reload", runeKey('r')), keyButton("? help", runeKey('?'))}
	if compact {
		bs = []footButton{keyButton("/ find", runeKey('/')), keyButton("s sync", runeKey('s')), keyButton(other, runeKey('i')), keyButton("? help", runeKey('?'))}
	}
	if m.chrome.newer != "" && !m.o.NoUpdateCheck && !compact { // first: a newer release (a phone keeps its buttons)
		bs = append([]footButton{keyButton("⬆ "+m.chrome.newer, runeKey('U'))}, bs...)
	}
	if last == lastQuit && (m.zoomed() || m.board.filter != "" || m.board.focus == pScopes && m.prefs.scopeFind != "") {
		last = lastBack // q would unzoom or clear the search first: the button says so
	}
	switch {
	case last == lastBack:
		bs = append(bs, keyButton("◀ back", tea.KeyMsg{Type: tea.KeyEsc}))
	case last == lastQuit && m.quitting(): // after a first q: the note may be cut on a phone
		bs = append(bs, keyButton("q again", runeKey('q')))
	case last == lastQuit && compact:
		bs = append(bs, keyButton("q", runeKey('q')))
	case last == lastQuit:
		bs = append(bs, keyButton("q quit", runeKey('q')))
	}
	return bs
}

// lastButton is what the last of a screen's footer buttons does.
type lastButton int

const (
	lastNone lastButton = iota // no last button (Insights: its back button comes first)
	lastQuit                   // quit, or "back" while a search would be cleared first
	lastBack                   // back to the board
)

// navHint is the footer's reminder of the navigation keys, the same on both screens.
func navHint(box, item string) string {
	return "tab/←→: " + box + " · j/k: " + item
}

// button is a clickable label: a footer button acts like a key press, a tab focuses its panel.
type button struct {
	x0, x1, y int
	key       tea.KeyMsg
	focus     panelID      // a tab's panel; "" for a key
	do        func(*model) // instead of a key
}

// footButton is a footer button: its label, and the key it sends or, instead, what it does.
type footButton struct {
	label string
	key   tea.KeyMsg
	do    func(*model)
}

func keyButton(label string, k tea.KeyMsg) footButton { return footButton{label: label, key: k} }

// filterChip is the footer's [✕ filter] chip: it clears the ticket search itself, where esc
// would clear whatever is nearer first (the scope search).
func (m *model) filterChip() footButton {
	return footButton{label: "✕ " + m.board.filter, do: func(m *model) { m.board.filter = ""; m.followFilter() }}
}

func runeKey(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

// buttonBar renders labels left to right on line y and records their click areas. The
// label at index active (if any) is drawn as the selected tab.
func (m *model) buttonBar(y int, bs []footButton, tail string) string {
	labels := make([]string, len(bs))
	for i, b := range bs {
		labels[i] = b.label
	}
	return m.bar(y, labels, tail, nil, func(i int) button {
		if bs[i].do != nil {
			return button{do: bs[i].do}
		}
		return button{key: bs[i].key}
	})
}

// tabBar renders the tabs of panels on line y, the one at index active selected.
func (m *model) tabBar(y int, labels []string, panels []panelID, active int) string {
	return m.bar(y, labels, "", []int{active}, func(i int) button { return button{focus: panels[i]} })
}

// bar renders labels as buttons on line y; act says what the one at index i does.
func (m *model) bar(y int, labels []string, tail string, active []int, act func(i int) button) string {
	var b strings.Builder
	x := 0
	for i, l := range labels {
		text := "[" + l + "]"
		w := lipgloss.Width(text)
		if x+w > m.w {
			break
		}
		st := sTitle
		if slices.Contains(active, i) {
			st = sCursor.Bold(true)
		}
		if i > 0 {
			b.WriteString(" ") // between the buttons: a last one that ends at the edge keeps its "]"
		}
		b.WriteString(st.Render(text))
		bt := act(i)
		bt.x0, bt.x1, bt.y = x, x+w, y
		m.chrome.buttons = append(m.chrome.buttons, bt)
		x += w + 1
	}
	if tail != "" && b.Len() > 0 {
		tail = " " + tail
	}
	room := m.w - lipgloss.Width(b.String()) // the tail is cut, never the last button's "]"
	if room < 2 {
		return b.String()
	}
	return b.String() + trunc(sDim.Render(tail), room)
}

func (m *model) footer(y int) string {
	switch m.prompt(searchFirst) {
	case promptFilter:
		return typing(sTitle.Render("filter: "), m.board.filter, "  enter apply · esc clear", m.w)
	case promptScope:
		return m.scopeFindLine()
	case promptAsk:
		return trunc(m.askLine(), m.w)
	}
	bs := m.screenButtons(false, "i insights", lastQuit)
	tail := m.tail(navHint("panel", "row") + " · enter/tap: open · a approve x reject C close (? all keys)")
	if m.board.filter != "" {
		bs = append([]footButton{m.filterChip()}, bs...)
	}
	if m.err != nil {
		tail = m.err.Error()
	}
	return m.buttonBar(y, bs, tail)
}
