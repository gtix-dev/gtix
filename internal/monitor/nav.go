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

// move moves the selection of a panel by d items, clamped.
func (m *model) move(p panel, d int) {
	m.sel[p.key] = max(0, min(m.sel[p.key]+d, len(p.rows)-1))
}

// page is the number of items a full page moves.
func (m *model) page(p panel) int { return max(1, m.span[p.key]) }

// scroll moves a panel's viewport by d items and keeps the selection inside it, outside the
// margin when possible, so the next keyboard move does not jump the view back.
func (m *model) scroll(p panel, d int) {
	span := max(m.span[p.key], 1)
	off := max(0, min(m.off[p.key]+d, len(p.rows)-span))
	mg := m.margin(span)
	lo, hi := off+mg, off+span-1-mg
	if off == 0 {
		lo = 0
	}
	if off+span >= len(p.rows) {
		hi = len(p.rows) - 1
	}
	m.off[p.key] = off
	m.sel[p.key] = max(lo, min(m.sel[p.key], hi))
}

// listKey handles the navigation keys of a list panel; it reports whether it used the key.
func (m *model) listKey(p panel, key string) bool {
	switch key {
	case "j", "down":
		m.move(p, 1)
	case "k", "up":
		m.move(p, -1)
	case "ctrl+d", "d":
		m.move(p, max(1, m.page(p)/2))
	case "ctrl+u", "u":
		m.move(p, -max(1, m.page(p)/2))
	case "pgdown", "f", " ":
		m.move(p, m.page(p))
	case "pgup", "b":
		m.move(p, -m.page(p))
	case "g", "home":
		m.sel[p.key] = 0
	case "G", "end":
		m.sel[p.key] = max(0, len(p.rows)-1)
	default:
		return false
	}
	return true
}

// detailKey handles the navigation keys of the open ticket; it reports whether it used the key.
func (m *model) detailKey(key string) bool {
	if scrollKey(&m.detailOff, key, max(1, m.h-2)) {
		m.detailSecOff = -1 // scrolled: tab goes on from the section at the top
		return true
	}
	return false
}

// scrollKey applies a navigation key to a line offset of a scrollable page.
func scrollKey(off *int, key string, page int) bool {
	switch key {
	case "j", "down":
		*off++
	case "k", "up":
		*off--
	case "ctrl+d", "d":
		*off += page / 2
	case "ctrl+u", "u":
		*off -= page / 2
	case "pgdown", "f", " ":
		*off += page
	case "pgup", "b":
		*off -= page
	case "g", "home":
		*off = 0
	case "G", "end":
		*off = 1 << 30 // clamped when drawn
	default:
		return false
	}
	*off = max(0, *off)
	return true
}
