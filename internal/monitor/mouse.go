package monitor

import (
	"slices"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// hit is where a card of the focused panel was drawn in the tabbed layout.
type hit struct {
	y0, y1, idx int
	more        bool // the "+N more" line: a tap selects the entry it hides, opening nothing
}

// rect is where a panel was drawn, for mouse hit testing.
type rect struct {
	key        panelID
	x, y, w, h int
}

// mouse handles taps and wheel events. A tap opens what it hits (a ticket, a menu entry, a
// related ticket in the detail view, a button). The wheel, and a swipe on touch terminals,
// scrolls the content under the pointer, keeping the selection inside the visible part.
func (m *model) mouse(e tea.MouseMsg) tea.Cmd {
	if e.Action != tea.MouseActionPress {
		return nil
	}
	armed, upArmed := m.chrome.quitAt, m.chrome.upAt // a tap or swipe cancels a first back or U, but for their buttons
	defer func() {
		if m.chrome.quitAt.Equal(armed) {
			m.chrome.quitAt = time.Time{}
		}
		if m.chrome.upAt.Equal(upArmed) {
			m.chrome.upAt = time.Time{}
		}
	}()
	wheel := 0
	switch e.Button {
	case tea.MouseButtonWheelUp:
		wheel = -1
	case tea.MouseButtonWheelDown:
		wheel = 1
	case tea.MouseButtonLeft:
		m.board.scopeTyping = false // a tap ends typing a scope search (it stays, as after enter); a swipe scrolls its results
	default:
		return nil
	}
	if m.o.InvertScroll {
		wheel = -wheel
	}
	if m.chrome.pop != nil {
		if wheel == 0 {
			m.chrome.pop = nil
		}
		return nil
	}
	if m.chrome.help {
		m.chrome.help = false
		return nil
	}
	if wheel == 0 {
		for b := range zonesAt(m.chrome.buttons, e.X, e.Y) {
			switch {
			case b.do != nil:
				b.do(m)
				return nil
			case b.focus != "":
				m.focusPanel(b.focus)
				return nil
			}
			return m.key(b.key)
		}
	}
	switch {
	case m.mode() == modeSettings:
		return m.settingsMouse(e, wheel)
	case m.mode() == modeInsights:
		m.insightsMouse(e, wheel)
	case m.mode() == modeTicket:
		m.detailMouse(e, wheel)
	case m.tabbed() && m.chrome.rects == nil: // one panel at a time; stacked panels have rectangles
		m.tabbedMouse(e, wheel)
	default:
		m.panelMouse(e, wheel)
	}
	return nil
}

// insightsMouse scrolls the insights screen, or opens what a tap hits there.
func (m *model) insightsMouse(e tea.MouseMsg, wheel int) {
	if wheel == 0 {
		m.insightsTap(e.X, e.Y)
		return
	}
	m.ins.off = max(0, m.ins.off+wheelLines*wheel)
	m.insFollow(wheel > 0)
}

// detailMouse scrolls an open ticket, or opens the related ticket a tap hits.
func (m *model) detailMouse(e tea.MouseMsg, wheel int) {
	if wheel != 0 {
		m.ticket.off, m.ticket.head, m.ticket.secOff = max(0, m.ticket.off+wheelLines*wheel), false, -1 // scrolled: tab goes on from the top
		return
	}
	for l := range zonesAt(m.ticket.links, e.X, e.Y) { // selected, as with j and k, so that back returns to it
		if i := slices.IndexFunc(m.related(), func(r link) bool { return r.line == l.line+m.ticket.off }); i >= 0 {
			m.ticket.sel, m.ticket.at, m.ticket.line = i, l.id, l.line+m.ticket.off
		}
		m.show(l.id)
		return
	}
}

// tabbedMouse scrolls the cards of the focused panel, or opens the card a tap hits.
func (m *model) tabbedMouse(e tea.MouseMsg, wheel int) {
	ps, order := m.screen()
	p := ps[order[m.focusIndex(ps, order)]]
	if wheel != 0 {
		m.scroll(p, wheel*wheelCards)
		return
	}
	for h := range zonesAt(m.chrome.hits, e.X, e.Y) {
		if h.idx < len(p.rows) {
			m.board.filtering = false // as a tap on a panel
			m.list(p.key).sel = h.idx // cards are the More menu's entries only: no tree to fold
			if !h.more {
				m.open(p.rows[h.idx])
			}
			return
		}
	}
}

// panelMouse focuses the panel under the pointer and scrolls it, or opens the row a tap hits.
func (m *model) panelMouse(e tea.MouseMsg, wheel int) {
	for r := range zonesAt(m.chrome.rects, e.X, e.Y) {
		ps := m.d.panels(m.board.filter, m.prefs) // as built now, as the keys see them, after a reload too
		var p *panel
		if i := ps.index(r.key); i >= 0 {
			p = &ps[i]
		}
		m.board.focus = r.key
		if wheel == 0 { // a tap on a panel ends typing the filter, as enter does: it stays, and keys go to the board
			m.board.filtering = false
		}
		if p == nil || len(p.rows) == 0 {
			return
		}
		if wheel != 0 {
			m.scroll(*p, wheel*wheelRows)
			return
		}
		line := e.Y - r.y - 2 // below the border and the title
		if idx := m.list(r.key).off + line; line >= 0 && line < r.h-boxChrome && idx < len(p.rows) {
			if body := r.h - boxChrome; line == body-1 && body > 1 && idx < len(p.rows)-1 { // the "+N more" line scrolls
				m.scroll(*p, body-1)
				return
			}
			m.list(r.key).sel = idx
			if p.rows[idx].onMark(e.X - r.x - 1) { // the marker, inside the border: fold, not open
				m.fold(*p, foldToggle)
				return
			}
			m.open(p.rows[idx])
		}
		return
	}
}
