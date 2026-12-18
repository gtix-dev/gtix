package monitor

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/rrusinov/rrplan/internal/store"
	"github.com/rrusinov/rrplan/internal/ticket"
)

// Options configure the monitor.
type Options struct {
	Interval  time.Duration // reload period
	SyncEvery time.Duration // 0: sync only on demand
	Stale     time.Duration // in_progress without activity for longer is warned
	// InvertScroll flips the wheel direction, for terminals whose swipe sends the opposite.
	InvertScroll bool
}

func load(s *store.Store, l *store.Loader, o Options, prev *data) (*data, error) {
	sn, err := l.Load()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	last := sn.LastActivity()
	d := &data{s: s, sn: sn, a: ticket.Analyze(sn.Tickets, last, o.Stale, now), last: last, sync: s.Status(), now: now}
	if prev != nil {
		d.syncedAt, d.syncMsg = prev.syncedAt, prev.syncMsg
	}
	return d, nil
}

// Snapshot renders the dashboard once, without interaction, rows per panel at most.
func Snapshot(s *store.Store, o Options, width, rows int) (string, error) {
	d, err := load(s, &store.Loader{S: s}, o, nil)
	if err != nil {
		return "", err
	}
	ps := d.panels("")
	lay := makeLayout(ps, width)
	height := func(p panel) int { return min(want(p), rows+3) }
	var b strings.Builder
	b.WriteString(d.header(width) + "\n")
	colW := width / len(lay.cols)
	var cols []string
	for ci, c := range lay.cols {
		w := colW
		if ci == len(lay.cols)-1 {
			w = width - colW*(len(lay.cols)-1)
		}
		var boxes []string
		for _, i := range c {
			boxes = append(boxes, box(ps[i], w, height(ps[i]), -1, 0, false))
		}
		cols = append(cols, lipgloss.JoinVertical(lipgloss.Left, boxes...))
	}
	b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, cols...) + "\n")
	for _, i := range lay.bottom {
		b.WriteString(box(ps[i], width, height(ps[i]), -1, 0, false) + "\n")
	}
	return b.String(), nil
}

// Frame renders one screen of the interactive monitor at the given size, as the TUI would
// show it, with the given panel focused ("" for the first).
func Frame(s *store.Store, o Options, width, height int, focus string) (string, error) {
	m := newModel(s, o)
	m.w, m.h, m.focus = width, height, focus
	d, err := load(s, m.l, o, nil)
	if err != nil {
		return "", err
	}
	m.d = d
	if d.a.ByID[focus] != nil {
		m.focus, m.detail = "", focus
	}
	return m.View(), nil
}

func newModel(s *store.Store, o Options) *model {
	return &model{s: s, l: &store.Loader{S: s}, o: o, sel: map[string]int{}, off: map[string]int{}, span: map[string]int{}}
}

// Run starts the interactive monitor.
func Run(s *store.Store, o Options) error {
	m := newModel(s, o)
	d, err := load(s, m.l, o, nil)
	if err != nil {
		return err
	}
	m.d = d
	_, err = tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
	return err
}

type (
	tickMsg     time.Time
	syncTickMsg time.Time
	syncDoneMsg struct {
		res store.SyncResult
		err error
	}
)

type model struct {
	s    *store.Store
	l    *store.Loader
	o    Options
	d    *data
	w, h int

	focus     string         // key of the focused panel
	sel, off  map[string]int // cursor and scroll per panel key
	filter    string
	filtering bool
	help      bool
	syncing   bool
	err       error

	detail    string // ticket id shown full screen, "" for the dashboard
	detailOff int

	rects   []rect         // panel areas of the last frame (dashboard)
	hits    []hit          // card areas of the last frame (tabbed)
	buttons []button       // clickable labels of the last frame
	layout  int            // 0 auto, 1 tabbed, 2 dashboard; "v" cycles
	links   []link         // tappable lines of the open ticket, relative to the screen
	span    map[string]int // rows of each panel visible in the last frame
	stack   []opened       // tickets opened before the current one, for back
}

type opened struct {
	id  string
	off int
}

// back closes the open ticket, returning to the previous one if there is one.
func (m *model) back() {
	m.detail = ""
	if n := len(m.stack); n > 0 {
		m.detail, m.detailOff = m.stack[n-1].id, m.stack[n-1].off
		m.stack = m.stack[:n-1]
	}
}

// show opens a ticket; from an open ticket it remembers where to go back to.
func (m *model) show(id string) {
	if m.detail != "" && m.detail != id {
		m.stack = append(m.stack, opened{m.detail, m.detailOff})
	}
	m.detail, m.detailOff = id, 0
}

// hit is where a card of the focused panel was drawn in the tabbed layout.
type hit struct{ y0, y1, idx int }

// tabbed reports whether the small-screen layout is in use: one panel at a time.
func (m *model) tabbed() bool {
	switch m.layout {
	case 1:
		return true
	case 2:
		return false
	}
	return m.w < 110 || m.h < 30
}

// screen returns the panels and their focus order for the current layout. The tabbed
// layout adds the "more" menu after the primary panels.
func (m *model) screen() ([]panel, []int) {
	ps := m.d.panels(m.filter)
	if !m.tabbed() {
		return ps, makeLayout(ps, m.w).order()
	}
	menu := panel{key: "more", short: "More", n: -1, title: "More panels", empty: ""}
	for _, p := range ps {
		if slices.Contains(primary, p.key) {
			continue
		}
		count := ""
		if p.n >= 0 {
			count = fmt.Sprintf("%d", p.n)
		}
		menu.rows = append(menu.rows, row{lead: sBold.Render(p.short), suffix: sDim.Render(count), title: sDim.Render(hints[p.key]), open: p.key})
	}
	ps = append(ps, menu)
	var order []int
	for _, k := range append(append([]string{}, primary...), "more", "blocked", "critical", "epics", "activity", "warnings") {
		for i, p := range ps {
			if p.key == k {
				order = append(order, i)
			}
		}
	}
	return ps, order
}

var hints = map[string]string{
	"blocked":  "tickets waiting on unresolved dependencies",
	"critical": "longest dependency chain, and what unblocks most",
	"epics":    "progress of open epics and parent tickets",
	"activity": "newest log entries from every clone",
	"warnings": "missing references, cycles, stale work",
}

// open acts on a row: a menu entry opens its panel, a ticket row opens the ticket.
func (m *model) open(r row) {
	switch {
	case r.open != "":
		m.focus = r.open
	case r.id != "" && m.d.a.ByID[r.id] != nil:
		m.show(r.id)
	}
}

func (m *model) Init() tea.Cmd {
	cmds := []tea.Cmd{tick(m.o.Interval)}
	if m.o.SyncEvery > 0 {
		cmds = append(cmds, m.syncNow())
	}
	return tea.Batch(cmds...)
}

func tick(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *model) syncNow() tea.Cmd {
	if !m.s.Git || m.syncing {
		return nil
	}
	m.syncing = true
	m.d.syncMsg = sDim.Render("syncing…")
	return func() tea.Msg {
		res, err := m.s.Sync()
		return syncDoneMsg{res, err}
	}
}

func (m *model) reload() {
	d, err := load(m.s, m.l, m.o, m.d)
	m.err = err
	if err == nil {
		m.d = d
	}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case tickMsg:
		m.reload()
		return m, tick(m.o.Interval)
	case syncTickMsg:
		return m, m.syncNow()
	case syncDoneMsg:
		m.syncing = false
		m.reload()
		if msg.err != nil {
			m.d.syncMsg = sBad.Render("sync failed: " + firstLine(msg.err.Error()))
		} else {
			m.d.syncedAt, m.d.syncMsg = time.Now(), ""
			if msg.res.Pulled+msg.res.Pushed > 0 || len(msg.res.Resolved) > 0 {
				m.d.syncMsg = sOK.Render(msg.res.String())
			}
		}
		if m.o.SyncEvery > 0 {
			return m, tea.Tick(m.o.SyncEvery, func(t time.Time) tea.Msg { return syncTickMsg(t) })
		}
	case tea.KeyMsg:
		return m, m.key(msg)
	case tea.MouseMsg:
		return m, m.mouse(msg)
	}
	return m, nil
}

func firstLine(s string) string { return strings.SplitN(s, "\n", 2)[0] }

func (m *model) key(k tea.KeyMsg) tea.Cmd {
	key := k.String()
	if k, ok := strings.CutPrefix(string(k.Runes), "\x00focus:"); ok && k != "" { // tab bar
		m.help, m.detail, m.filtering, m.stack = false, "", false, nil
		m.focus = k
		return nil
	}
	if m.filtering {
		switch k.Type {
		case tea.KeyEnter:
			m.filtering = false
		case tea.KeyEsc:
			m.filtering, m.filter = false, ""
		case tea.KeyBackspace:
			if r := []rune(m.filter); len(r) > 0 {
				m.filter = string(r[:len(r)-1])
			}
		case tea.KeyRunes, tea.KeySpace:
			m.filter += string(k.Runes)
		}
		m.sel, m.off = map[string]int{}, map[string]int{}
		return nil
	}
	if key == "ctrl+c" {
		return tea.Quit
	}
	if m.help {
		m.help = false
		return nil
	}
	if m.detail != "" {
		switch {
		case key == "q" || key == "esc" || key == "backspace" || key == "enter":
			m.back()
		default:
			m.detailKey(key)
		}
		return nil
	}
	ps, order := m.screen()
	cur := m.focusIndex(ps, order)
	p := ps[order[cur]]
	switch key {
	case "q":
		return tea.Quit
	case "?":
		m.help = true
	case "/":
		m.filtering = true
	case "esc":
		if m.filter == "" && m.tabbed() && !slices.Contains(primary, m.focus) {
			m.focus = "more"
		}
		m.filter = ""
	case "m":
		if m.tabbed() {
			m.focus = "more"
		}
	case "v":
		m.layout = (m.layout + 1) % 3
	case "r":
		m.reload()
	case "s":
		return m.syncNow()
	case "tab", "l", "right", "]":
		m.focus = ps[order[(cur+1)%len(order)]].key
	case "shift+tab", "h", "left", "[":
		m.focus = ps[order[(cur+len(order)-1)%len(order)]].key
	case "enter":
		if i := m.sel[p.key]; i < len(p.rows) {
			m.open(p.rows[i])
		}
	default:
		if m.listKey(p, key) {
			return nil
		}
		if len(key) == 1 && key[0] >= '1' && key[0] <= '9' && int(key[0]-'1') < len(order) {
			m.focus = ps[order[key[0]-'1']].key
		}
	}
	return nil
}

func (m *model) focusIndex(ps []panel, order []int) int {
	for i, pi := range order {
		if ps[pi].key == m.focus {
			return i
		}
	}
	m.focus = ps[order[0]].key
	return 0
}

const helpText = `rrplan monitor

  tab / shift+tab, [ / ]   move between panels      1..9   jump to panel
  j / k, ↑ / ↓             one row                   g / G     first / last
  ctrl+d / ctrl+u (d / u)  half page                 pgdn / pgup, f / b, space   page
  enter                    open the ticket          esc / q   back
  /                        filter all panels         esc       clear filter
  s                        sync with origin now      r         reload now
  v                        layout: auto / tabs / dashboard   m   "More" menu (tabs)
  ?                        this help                 q         quit
  mouse / touch            tap a row, tab, menu entry or button to open it; swipe or
                           wheel scrolls; in a ticket, tap a related ticket to open
                           it and [◀ …] to go back; --invert-scroll flips swiping

Panels
  Ready          open, dependencies closed; first row is the next pick
                 (priority, then how many tickets it unblocks, then age)
  In progress    who works on what, on which branch, last activity
  In review      waiting for a reviewer other than the implementer
  Critical path  the longest chain of unresolved dependencies, first step first
  Blocked        tickets and the unresolved tickets they wait on
  Epics          progress of every open container ticket (all descendants)
  Activity       newest log entries across all tickets and clones
  Warnings       missing references, cycles, stale work, unreadable files

Small screens (under 110x30) show one panel at a time: tabs Now, Review, Next, and
More for the rest. Rows become cards with the title wrapped.

Underlined ids changed in the last two minutes. Press any key to close.`

func (m *model) View() string {
	m.rects, m.buttons, m.hits = nil, nil, nil
	if m.w == 0 {
		return "loading…"
	}
	if m.help {
		return helpText
	}
	if m.detail != "" {
		return m.detailView()
	}
	if m.tabbed() {
		return m.tabbedView()
	}
	ps := m.d.panels(m.filter)
	lay := makeLayout(ps, m.w)
	order := lay.order()
	m.focusIndex(ps, order)

	head := m.d.header(m.w)
	headH := lipgloss.Height(head)
	bodyH := max(m.h-headH-1, 6)
	bottomH := 0
	if len(lay.bottom) > 0 {
		bottomH = min(max(bodyH/4, 6), 12)
	}
	colH := bodyH - bottomH
	colW := m.w / len(lay.cols)
	var cols []string
	tallest := 0
	for ci, c := range lay.cols {
		w := colW
		if ci == len(lay.cols)-1 {
			w = m.w - colW*(len(lay.cols)-1)
		}
		var sub []panel
		for _, i := range c {
			sub = append(sub, ps[i])
		}
		hs := share(sub, colH, 4)
		var boxes []string
		y := headH
		for j, p := range sub {
			boxes = append(boxes, m.box(p, w, hs[j]))
			m.rects = append(m.rects, rect{key: p.key, x: ci * colW, y: y, w: w, h: hs[j]})
			y += hs[j]
		}
		tallest = max(tallest, y-headH)
		cols = append(cols, lipgloss.JoinVertical(lipgloss.Left, boxes...))
	}
	parts := []string{head, lipgloss.JoinHorizontal(lipgloss.Top, cols...)}
	y := headH + tallest
	for _, i := range lay.bottom {
		parts = append(parts, m.box(ps[i], m.w, bottomH))
		m.rects = append(m.rects, rect{key: ps[i].key, x: 0, y: y, w: m.w, h: bottomH})
		y += bottomH
	}
	parts = append(parts, m.footer(y))
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

// rect is where a panel was drawn, for mouse hit testing.
type rect struct {
	key        string
	x, y, w, h int
}

// button is a clickable footer label that acts like a key press.
type button struct {
	x0, x1, y int
	key       tea.KeyMsg
}

func runeKey(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

// buttonBar renders labels left to right on line y and records their click areas. The
// label at index active (if any) is drawn as the selected tab.
func (m *model) buttonBar(y int, labels []string, keys []tea.KeyMsg, tail string, active ...int) string {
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
		b.WriteString(st.Render(text) + " ")
		m.buttons = append(m.buttons, button{x0: x, x1: x + w, y: y, key: keys[i]})
		x += w + 1
	}
	return ansi.Truncate(b.String()+sDim.Render(tail), m.w, "…")
}

func (m *model) footer(y int) string {
	if m.filtering {
		return sTitle.Render("filter: ") + m.filter + "█" + sDim.Render("  enter apply · esc clear")
	}
	labels := []string{"/ filter", "s sync", "r reload", "? help", "q quit"}
	keys := []tea.KeyMsg{runeKey('/'), runeKey('s'), runeKey('r'), runeKey('?'), runeKey('q')}
	tail := "tap: open · wheel: scroll · tab/j/k/enter"
	if m.filter != "" {
		labels = append([]string{"✕ " + m.filter}, labels...)
		keys = append([]tea.KeyMsg{{Type: tea.KeyEsc}}, keys...)
	}
	if m.err != nil {
		tail = m.err.Error()
	}
	return m.buttonBar(y, labels, keys, tail)
}

// mouse handles taps and wheel events. A tap opens what it hits (a ticket, a menu entry, a
// related ticket in the detail view, a button). The wheel, and a swipe on touch terminals,
// scrolls the content under the pointer, keeping the selection inside the visible part.
func (m *model) mouse(e tea.MouseMsg) tea.Cmd {
	if e.Action != tea.MouseActionPress {
		return nil
	}
	wheel := 0
	switch e.Button {
	case tea.MouseButtonWheelUp:
		wheel = -1
	case tea.MouseButtonWheelDown:
		wheel = 1
	case tea.MouseButtonLeft:
	default:
		return nil
	}
	if m.o.InvertScroll {
		wheel = -wheel
	}
	if m.help {
		m.help = false
		return nil
	}
	for _, b := range m.buttons {
		if wheel == 0 && e.Y == b.y && e.X >= b.x0 && e.X < b.x1 {
			return m.key(b.key)
		}
	}
	if m.detail != "" {
		if wheel != 0 {
			m.detailOff = max(0, m.detailOff+wheelLines*wheel)
			return nil
		}
		for _, l := range m.links {
			if e.Y == l.line {
				m.show(l.id)
			}
		}
		return nil
	}
	if m.tabbed() {
		ps, order := m.screen()
		p := ps[order[m.focusIndex(ps, order)]]
		if wheel != 0 {
			m.scroll(p, wheel*wheelCards)
			return nil
		}
		for _, h := range m.hits {
			if e.Y >= h.y0 && e.Y < h.y1 && h.idx < len(p.rows) {
				m.sel[p.key] = h.idx
				m.open(p.rows[h.idx])
				return nil
			}
		}
		return nil
	}
	for _, r := range m.rects {
		if e.X < r.x || e.X >= r.x+r.w || e.Y < r.y || e.Y >= r.y+r.h {
			continue
		}
		ps := m.d.panels(m.filter)
		var p *panel
		for i := range ps {
			if ps[i].key == r.key {
				p = &ps[i]
			}
		}
		m.focus = r.key
		if p == nil || len(p.rows) == 0 {
			return nil
		}
		if wheel != 0 {
			m.scroll(*p, wheel*wheelRows)
			return nil
		}
		line := e.Y - r.y - 2 // below the border and the title
		if idx := m.off[r.key] + line; line >= 0 && line < r.h-3 && idx < len(p.rows) {
			if line == r.h-4 && idx < len(p.rows)-1 { // the "+N more" line scrolls
				m.scroll(*p, r.h-4)
				return nil
			}
			m.sel[r.key] = idx
			m.open(p.rows[idx])
		}
		return nil
	}
	return nil
}

// box renders a panel, keeping its cursor visible.
func (m *model) box(p panel, w, h int) string {
	focused := p.key == m.focus
	sel := min(m.sel[p.key], max(0, len(p.rows)-1))
	visible := max(h-3, 1)
	span := visible
	if len(p.rows) > visible {
		span = visible - 1 // the last line says how much is hidden
	}
	off := m.off[p.key]
	if focused {
		off = follow(off, sel, span, len(p.rows), m.margin(span))
	}
	off = max(0, min(off, len(p.rows)-span))
	m.off[p.key], m.span[p.key] = off, span
	if !focused {
		sel = -1
	}
	return box(p, w, h, sel, off, focused)
}
