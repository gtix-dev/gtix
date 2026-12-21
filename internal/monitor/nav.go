package monitor

// Navigation follows the conventions shared by lazygit, gh-dash, taskwarrior-tui and the
// Bubbles list, table and viewport components:
//
//	j/k ↑/↓ one row · ctrl+d/ctrl+u (d/u) half page · pgdn/pgup f/b space full page
//	g/G home/end first/last · [ ] tab/shift+tab panels · enter open · esc back · / filter
//
// The mouse wheel (a swipe on touch terminals) scrolls the content, not the selection, and
// the selection is dragged along only to stay visible. Keyboard moves keep a scroll-off
// margin of context around the selection, like lazygit's scrollOffMargin.
const (
	wheelRows  = 2 // dashboard rows per wheel tick (lazygit scrollHeight)
	wheelCards = 1 // phone cards per wheel tick (a card is 2-3 lines)
	wheelLines = 3 // detail lines per wheel tick (bubbles viewport MouseWheelDelta)
	scrollOff  = 2 // rows of context kept around the selection
)

// margin is the scroll-off margin for a viewport showing span items.
func (m *model) margin(span int) int {
	if m.tabbed() {
		return min(1, max(0, (span-1)/2)) // cards are tall: one card of context
	}
	return min(scrollOff, max(0, (span-1)/2))
}

// follow returns the viewport offset that shows sel with the margin, for n items of which
// span fit.
func follow(off, sel, span, n, mg int) int {
	if sel-mg < off {
		off = sel - mg
	}
	if sel+mg > off+span-1 {
		off = sel + mg - span + 1
	}
	return max(0, min(off, n-span))
}

// listState is a panel's list: its cursor, its scroll and how many rows its last frame
// showed. A panel not seen yet reads as zeros.
type listState struct{ sel, off, span int }

// list is the state of panel k, made at its first use.
func (m *model) list(k panelID) *listState {
	l := m.board.lists[k]
	if l == nil {
		l = &listState{}
		m.board.lists[k] = l
	}
	return l
}

// move moves the selection by d of n items, clamped.
func (l *listState) move(d, n int) { l.sel = max(0, min(l.sel+d, n-1)) }

// page is the number of items a full page moves.
func (l *listState) page() int { return max(1, l.span) }

// scroll moves the viewport by d of n items and keeps the selection inside it, outside the
// margin mg when possible, so the next keyboard move does not jump the view back.
func (l *listState) scroll(d, n, mg int) {
	span := max(l.span, 1)
	off := max(0, min(l.off+d, n-span))
	lo, hi := off+mg, off+span-1-mg
	if off == 0 {
		lo = 0
	}
	if off+span >= n {
		hi = n - 1
	}
	l.off = off
	l.sel = max(lo, min(l.sel, hi))
}

// move moves the selection of a panel by d items, clamped.
func (m *model) move(p panel, d int) { m.list(p.key).move(d, len(p.rows)) }

// page is the number of items a full page of a panel moves.
func (m *model) page(p panel) int { return m.list(p.key).page() }

// scroll moves a panel's viewport by d items (listState.scroll), with the margin of its span.
func (m *model) scroll(p panel, d int) {
	l := m.list(p.key)
	l.scroll(d, len(p.rows), m.margin(max(l.span, 1)))
}

// listKey handles the navigation keys of a list panel; it reports whether it used the key.
func (m *model) listKey(p panel, key string) bool {
	switch navOf(key) {
	case navDown:
		m.move(p, 1)
	case navUp:
		m.move(p, -1)
	case navHalfDown:
		m.move(p, max(1, m.page(p)/2))
	case navHalfUp:
		m.move(p, -max(1, m.page(p)/2))
	case navPageDown:
		m.move(p, m.page(p))
	case navPageUp:
		m.move(p, -m.page(p))
	case navTop:
		m.list(p.key).sel = 0
	case navEnd:
		m.list(p.key).sel = max(0, len(p.rows)-1)
	default:
		return false
	}
	return true
}

// detailKey handles the scroll keys of the open ticket.
func (m *model) detailKey(key string) {
	if scrollKey(&m.ticket.off, key, m.detailPage()) {
		m.ticket.secOff = -1 // scrolled: tab goes on from the section at the top
	}
}

// scrollKey applies a navigation key to a line offset of a scrollable page.
func scrollKey(off *int, key string, page int) bool {
	switch navOf(key) {
	case navDown:
		*off++
	case navUp:
		*off--
	case navHalfDown:
		*off += page / 2
	case navHalfUp:
		*off -= page / 2
	case navPageDown:
		*off += page
	case navPageUp:
		*off -= page
	case navTop:
		*off = 0
	case navEnd:
		*off = offEnd
	default:
		return false
	}
	*off = max(0, *off)
	return true
}
