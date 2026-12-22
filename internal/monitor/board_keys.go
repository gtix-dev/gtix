package monitor

import (
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// fold expands (+) or collapses (-) the selected row's children; - on a child collapses its
// parent and selects it; * expands every row of the panel that has children, or collapses
// them all when each is open.
func (m *model) fold(p panel, op foldOp) {
	if m.prefs.expanded == nil {
		m.prefs.expanded = map[string]bool{}
	}
	i := m.list(p.key).sel
	if i >= len(p.rows) {
		return
	}
	r := p.rows[i]
	// the panels share the trees (a panel may list a ticket twice, too): each keeps its
	// cursor on the row it was on, found again after the rows moved
	keep := map[panelID]place{}
	before, _ := m.screen()
	for _, q := range before {
		if j := m.list(q.key).sel; j < len(q.rows) {
			keep[q.key] = placeOf(q.rows, j)
		}
	}
	defer func() {
		after, _ := m.screen()
		for _, q := range after {
			if at, ok := keep[q.key]; ok {
				if j := at.find(q.rows); j >= 0 {
					m.list(q.key).sel = j
				}
			}
		}
	}()
	if op == foldToggle { // a tap on the marker: the other way
		op = foldOpen
		if m.prefs.expanded[r.id] {
			op = foldClose
		}
	}
	switch {
	case op == foldOpen && r.kids:
		m.prefs.expanded[r.id] = true
	case op == foldOpen && r.id != "": // say why nothing opens
		m.flash(sDim.Render(r.id + " has no children to show (▸ marks the rows that have)"))
	case op == foldClose && r.kids && m.prefs.expanded[r.id]: // a tree row (not Activity's) that is open
		delete(m.prefs.expanded, r.id)
	case op == foldClose && r.under != "":
		delete(m.prefs.expanded, r.under)
		for j := i - 1; j >= 0; j-- { // the parent's row, above
			if p.rows[j].id == r.under {
				keep[p.key] = placeOf(p.rows, j)
				break
			}
		}
	case op == foldAll && slices.ContainsFunc(p.rows, func(q row) bool { return q.kids }):
		open := true // every level shown: * hides them all, else shows them all
		for _, q := range p.rows {
			open = open && (!q.kids || m.prefs.expanded[q.id])
		}
		var all func(id string, seen map[string]bool)
		all = func(id string, seen map[string]bool) { // id and its descendants with children
			if seen[id] {
				return
			}
			seen[id] = true
			if ks := m.d.visibleChildren(id, strings.ToLower(m.board.filter)); len(ks) > 0 {
				if open {
					delete(m.prefs.expanded, id)
				} else {
					m.prefs.expanded[id] = true
				}
				for _, k := range ks {
					all(k.ID, seen)
				}
			}
		}
		// the row under the cursor stays under it (folded away: its top row), found again as
		// the same ticket under the same parent, the n-th such row: headers have no ticket,
		// and a panel may list a ticket twice
		c := i
		for open && c > 0 && p.rows[c].depth > 0 {
			c--
		}
		keep[p.key] = placeOf(p.rows, c)
		seen := map[string]bool{}
		for _, q := range p.rows {
			if q.under == "" {
				all(q.id, seen)
			}
		}
	}
}

// place is where a row is in a panel, found again after its trees opened or closed: the
// same ticket under the same parents, the n-th such row (a panel may list a ticket twice).
type place struct {
	path []string
	nth  []int // for each ticket on the path, which of the rows with its path above it is its own
}

func placeOf(rows []row, i int) place {
	at := place{path: pathOf(rows, i)}
	rowsUp := []int{i} // the row of each ticket on the path, from the bottom
	for d, j := rows[i].depth, i-1; d > 0 && j >= 0; j-- {
		if rows[j].depth < d {
			rowsUp, d = append(rowsUp, j), rows[j].depth
		}
	}
	slices.Reverse(rowsUp)
	for n, k := range rowsUp {
		nth := 0
		for j := range k {
			if slices.Equal(pathOf(rows, j), at.path[:n+1]) {
				nth++
			}
		}
		at.nth = append(at.nth, nth)
	}
	return at
}

// find is the row at the place, or the nearest one above it that is still shown (its
// parent, folded); -1 when the panel no longer has it.
func (at place) find(rows []row) int {
	for n := len(at.path); n > 0; n-- {
		nth := at.nth[n-1]
		for j := range rows {
			if slices.Equal(pathOf(rows, j), at.path[:n]) {
				if nth == 0 {
					return j
				}
				nth--
			}
		}
	}
	return -1
}

// pathOf is row i's place in a panel's tree: the tickets from its top row down to it.
func pathOf(rows []row, i int) []string {
	path := []string{rows[i].id}
	for d, j := rows[i].depth, i-1; d > 0 && j >= 0; j-- {
		if rows[j].depth < d {
			path, d = append(path, rows[j].id), rows[j].depth
		}
	}
	slices.Reverse(path)
	return path
}

// crossKey moves on from the edge of a panel, as on Insights: down past its last row (or in
// an empty one) to the first row of the next panel, up past its first row to the last row of
// the one before, in the tab bar's order. It stops at the ends and at More: the panels with a
// tab stay among themselves.
func (m *model) crossKey(ps []panel, order []int, cur int, key string) bool {
	p := ps[order[cur]]
	if m.tabbed() && !slices.Contains(m.tabLayout(ps).keys, p.key) {
		return false // the More menu and its panels: their rows only
	}
	dir := 0
	switch n := navOf(key); {
	case n == navDown && m.list(p.key).sel >= len(p.rows)-1:
		dir = 1
	case n == navUp && m.list(p.key).sel <= 0:
		dir = -1
	default:
		return false
	}
	if i := cur + dir; i >= 0 && i < len(order) && ps[order[i]].key != pMore {
		q := ps[order[i]]
		m.board.focus = q.key
		if dir > 0 {
			m.list(q.key).sel = 0
		} else {
			m.list(q.key).sel = max(0, len(q.rows)-1)
		}
	}
	return true // at an end, or at the More menu: stay
}

// filterKey edits the filter while it is typed.
func (m *model) filterKey(k tea.KeyMsg) {
	switch k.Type {
	case tea.KeyEnter:
		m.board.filtering = false
	case tea.KeyEsc:
		m.board.filtering, m.board.filter = false, ""
	default:
		m.board.filter, _ = editText(m.board.filter, k)
	}
	m.resetLists()
	m.followFilter()
}

// boardKey handles a key on the board of panels.
func (m *model) boardKey(key string) tea.Cmd {
	zoomed := m.zoomed()
	ps, order := m.screen()
	cur := m.focusIndex(ps, order)
	p := ps[order[cur]]
	if i := m.list(p.key).sel; key == "b" && p.key == pScopes { // elsewhere b pages up
		if i < len(p.rows) && p.rows[i].act.bind {
			if m.bindScope(p.rows[i].act.text) { // a failure stays in the panel, with the error
				m.findScope("")
				m.backToBoard(false, time.Time{}) // bindScope says what it bound
			}
		}
		return nil
	}
	if cmd, ok := m.actionKey(key); ok {
		return cmd
	}
	if isBack(key) { // one step back: the search, a panel from the More menu, the menu
		switch {
		case m.board.filter != "":
		case m.board.focus == pMore:
			m.board.focus = pReady
			if m.board.moreFrom != "" && ps.has(m.board.moreFrom) && m.hasTab(m.board.moreFrom) { // where More was opened from
				m.board.focus = m.board.moreFrom
			}
		case !m.hasTab(m.board.focus):
			m.board.focus = pMore
		}
		m.board.filter = ""
		m.followFilter()
		return nil
	}
	switch key {
	case "i":
		m.ins.on, m.ins.off, m.ins.sel = true, 0, -1
	case ",":
		m.openSettings()
	case "S", "E": // Scopes, Epics zoomed, on every screen that has it
		if k := map[string]panelID{"S": pScopes, "E": pEpics}[key]; ps.has(k) {
			m.board.focus, m.board.zoom = k, k
		}
	case "z":
		m.board.zoom = ""
		if !zoomed && m.board.focus != pMore {
			m.board.zoom = m.board.focus
		}
	case "+":
		m.fold(p, foldOpen)
	case "-":
		m.fold(p, foldClose)
	case "*":
		m.fold(p, foldAll)
	case "?":
		m.chrome.help = true
	case "/":
		if m.board.focus == pScopes { // in the scopes panel: find a scope by its name
			m.board.scopeTyping = true
			return nil
		}
		m.board.filtering = true
	case "m":
		if m.tabbed() {
			m.board.focus, m.board.zoom = pMore, ""
		}
	case "v": // the other layout, whichever the screen chose at first
		m.board.zoom = ""
		if m.tabbed() {
			m.board.layout = 2
		} else {
			m.board.layout = 1
		}
	case "r":
		m.reload()
	case "s":
		return m.syncNow(true)
	case "enter":
		if i := m.list(p.key).sel; i < len(p.rows) {
			m.open(p.rows[i])
		}
	default:
		switch navOf(key) {
		case navNext:
			m.board.focus = ps[order[(cur+1)%len(order)]].key
			return nil
		case navPrev:
			m.board.focus = ps[order[(cur+len(order)-1)%len(order)]].key
			return nil
		}
		if m.crossKey(ps, order, cur, key) {
			return nil
		}
		if m.listKey(p, key) {
			return nil
		}
		if d, ok := digit(key); ok {
			if k := digitPanels[d-1]; ps.has(k) { // not on this screen: nothing
				if k == m.board.focus { // again: zoomed (while zoomed, key() carries it to k)
					m.board.zoom = k
				}
				m.board.focus = k
			}
		}
	}
	return nil
}

func (m *model) focusIndex(ps []panel, order []int) int {
	for i, pi := range order {
		if ps[pi].key == m.board.focus {
			return i
		}
	}
	m.board.focus = ps[order[0]].key
	return 0
}

// zoomHint ends a zoomed panel's title.
const zoomHint = " · z - back"

// zoomed says the focused panel fills the screen: zoom is on and it changes what is drawn
// (on the small board only a panel of the stack is not already alone).
func (m *model) zoomed() bool {
	if m.board.zoom == "" || m.board.zoom != m.board.focus || m.board.focus == pMore {
		return false
	}
	ps, _ := m.screen()
	i := ps.index(m.board.focus)
	if i < 0 { // not on this screen
		return false
	}
	return !m.tabbed() || len(m.stacked(ps, ps[i])) > 1
}
