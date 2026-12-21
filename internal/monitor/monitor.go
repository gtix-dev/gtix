package monitor

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/digest"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// Options configure the monitor.
type Options struct {
	Interval  time.Duration // reload period
	SyncEvery time.Duration // 0: sync only on demand
	Stale     time.Duration // in_progress without activity for longer is warned
	// InvertScroll flips the wheel direction, for terminals whose swipe sends the opposite.
	InvertScroll bool
	// Scope returns the scope worked in and how it was chosen, on every reload, so switching
	// branches switches the scope; nil means no scope. All shows every ticket ("A" toggles).
	Scope func() Origin
	All   bool
	// Act runs a gtix command (approve, reject, review, close, reopen, with its arguments)
	// and returns its output; Edit gives the command that edits a ticket in $EDITOR. Without
	// them the monitor only shows.
	Act func(args ...string) (string, error)
	// Version is the program's version, shown on the help page: a monitor left running
	// across an upgrade says which build it is.
	Version string
	Edit    func(id string) *exec.Cmd

	clock func() time.Time // the time now; nil is time.Now (tests pin it)

	closed bool    // the recently closed panel is shown ("c")
	pick   *string // scope chosen in the scopes panel for this session; nil follows the branch
	// scopeFind narrows the scopes panel to the scopes whose name contains it ("/" there)
	scopeFind string
	expanded  map[string]bool // tickets whose children the board shows under them (+, -, *)
}

// now is the monitor's time: the clock tests pin, else the wall clock.
func (o Options) now() time.Time {
	if o.clock != nil {
		return o.clock()
	}
	return time.Now()
}

func load(s *store.Store, l *store.Loader, o Options, prev *data) (*data, error) {
	sn, err := l.Load()
	if err != nil {
		return nil, err
	}
	now := o.now()
	last := sn.LastActivity()
	v, how := ticket.View{All: o.All}, Origin{}
	var bound map[string][]string
	branch := ""
	if o.Scope != nil {
		how = o.Scope()
		v.Scope = how.Name
		bound, branch = coderepo.ScopeBranches(), coderepo.Branch()
	}
	branchScope := v.Scope
	if o.pick != nil {
		v.Scope, how = *o.pick, Origin{Name: *o.pick, How: howPicked, Text: string(howPicked)}
	}
	full := ticket.Analyze(sn.Tickets, last, o.Stale, now)
	d := &data{showClosed: o.closed, scopeFind: o.scopeFind, expanded: o.expanded, s: s, sn: sn, full: full, a: full.In(v), how: how, branchScope: branchScope, bound: bound, branch: branch,
		last: last, sync: s.Status(), now: now}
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
	ws := colWidths(width, len(lay.cols))
	var cols []string
	for ci, c := range lay.cols {
		w := ws[ci]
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
	m.w, m.h, m.focus = width, height, panelID(focus)
	d, err := load(s, m.l, o, nil)
	if err != nil {
		return "", err
	}
	m.d = d
	switch {
	case focus == "insights":
		m.focus, m.insights = "", true
	case d.a.ByID[focus] != nil:
		m.focus, m.detail = "", focus
	}
	return m.View(), nil
}

// colWidths splits total columns into n: equal, the last taking what the division leaves.
func colWidths(total, n int) []int {
	ws := make([]int, n)
	for i := range ws {
		ws[i] = total / n
	}
	ws[n-1] = total - total/n*(n-1)
	return ws
}

func newModel(s *store.Store, o Options) *model {
	return &model{s: s, l: &store.Loader{S: s}, o: o, insSel: -1, detailSel: -1, lists: map[panelID]*listState{}}
}

// Run starts the interactive monitor.
func Run(s *store.Store, o Options) error {
	notes := &noteBox{}
	prev := store.SetNotify(notes.add)
	defer func() {
		store.SetNotify(prev)            // a sync still running reports to stderr from now on
		for _, n := range notes.take() { // not shown in the footer before quitting
			prev(n)
		}
	}()
	m := newModel(s, o)
	m.notes = notes
	d, err := load(s, m.l, o, nil)
	if err != nil {
		return err
	}
	m.d = d
	_, err = tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
	return err
}

type model struct {
	notes *noteBox // nil: nothing collects the store's notes
	s     *store.Store
	l     *store.Loader
	o     Options
	d     *data
	w, h  int

	focus         panelID                // the focused panel
	lists         map[panelID]*listState // cursor, scroll and rows shown per panel: list(k)
	filter        string
	filtering     bool
	help          bool
	syncing       bool
	syncErr       string    // the error of the last sync, if it failed
	quitAt        time.Time // the first q: a second one within quitWindow quits
	detailSel     int       // the related ticket selected in the open one (-1: none)
	detailSec     int       // the section of the open ticket tab moved to
	detailHead    bool      // tab moved to the section: its heading is highlighted
	detailSecOff  int       // where sectionJump left the page: scrolled since when it differs
	detailSecLine int       // where that section began then: a reload that moved it means scrolled
	detailBack    bool      // back just restored the selection: scroll it into sight once
	detailAt      string    // the id of the selected related ticket, found again after a reload
	detailLine    int       // the line the selected related ticket was drawn on (-1: none)
	scopeTyping   bool      // the scope search is typed: keys edit it
	err           error

	ask    *ask   // an action waiting for confirmation in the footer
	acting string // the action whose command runs, "" for none: no other starts meanwhile
	pop    *popup // a message over the screen until a key or a tap closes it
	note   string // short confirmation shown in the footer for a few seconds
	noteAt time.Time

	syncGen int // generation of the periodic sync timer

	// news is what the syncs since the last s brought for the user, newsAll the rest
	news, newsAll []digest.Change

	detail    string // ticket id shown full screen, "" for the dashboard
	detailOff int

	rects      []rect          // panel areas of the last frame (dashboard)
	hits       []hit           // card areas of the last frame (tabbed)
	buttons    []button        // clickable labels of the last frame
	layout     int             // 0 auto, 1 tabbed, 2 dashboard; "v" cycles
	insights   bool            // the Insights page is shown ("i")
	insTargets []itarget       // tappable parts of the Insights page, in screen lines
	insAll     []itarget       // all of them, in page lines, for tab / enter
	insSel     int             // selected one (tab), -1 for none
	insView    int             // lines of the page on screen
	insLines   int             // lines of the whole page
	insOff     int             // its scroll offset
	links      []link          // tappable lines of the open ticket, relative to the screen
	nums       map[panelID]int // the digit that focuses each panel, drawn in its frame (1..9)
	stack      []opened        // tickets opened before the current one, for back
}

// tabbed reports whether the small-screen layout is in use: one panel at a time.
func (m *model) tabbed() bool {
	switch m.layout {
	case 1:
		return true
	case 2:
		return false
	}
	return m.w < wideMinW || m.h < tallMinH
}

// screen returns the panels and their focus order for the current layout. The tabbed
// layout adds the "more" menu after the primary panels.
func (m *model) screen() (panelList, []int) {
	ps := m.d.panels(m.filter)
	if !m.tabbed() {
		return ps, makeLayout(ps, m.w).order()
	}
	menu := panel{key: pMore, short: "More", n: -1, title: "More panels", empty: ""}
	bar := m.tabLayout(ps)
	for _, p := range ps {
		if slices.Contains(bar.keys, p.key) { // it has a tab: not in the menu
			continue
		}
		count := ""
		if p.n >= 0 {
			count = fmt.Sprintf("%d", p.n)
		}
		menu.rows = append(menu.rows, row{lead: sBold.Render(p.short), suffix: sDim.Render(count), title: sDim.Render(panelSpecs[p.key].hint), act: focusOn(p.key)})
	}
	menu.rows = append(menu.rows, row{lead: sBold.Render("Insights"), title: sDim.Render("burn-down, throughput, forecast, flow, cycle time"), act: intent{kind: doInsights}})
	if v := m.d.a.View; v.Scope != "" {
		label, hint := "All scopes", "show every ticket, not only "+v.Scope
		if v.All {
			label, hint = "Scope "+v.Scope, "back to the tickets of "+v.Scope
		}
		menu.rows = append(menu.rows, row{lead: sBold.Render(label), title: sDim.Render(hint), act: intent{kind: doAllScopes}})
	}
	ps = append(ps, menu)
	var order []int // as the tab bar: the panels with a tab, More, then those only in the menu
	keys := append(slices.Clone(bar.keys), pMore)
	for _, k := range secondaryTabs {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		if i := ps.index(k); i >= 0 {
			order = append(order, i)
		}
	}
	return ps, order
}

func (m *model) View() string {
	v := m.screenView()
	if m.pop != nil && m.w > 0 {
		v = m.overlay(v)
	}
	if ls := strings.Split(v, "\n"); m.h > 0 && len(ls) > m.h { // a screen too short for the layout's least: its top
		v = strings.Join(ls[:m.h], "\n")
	}
	return v
}

func (m *model) screenView() string {
	m.rects, m.buttons, m.hits = nil, nil, nil
	if m.w == 0 {
		return "loading…"
	}
	if m.help {
		return m.helpPage()
	}
	if m.detail != "" {
		return m.detailView()
	}
	if m.insights {
		return m.insightsView()
	}
	if m.tabbed() {
		return m.tabbedView()
	}
	ps := m.d.panels(m.filter)
	lay := makeLayout(ps, m.w)
	order := lay.order()
	m.focusIndex(ps, order)
	m.numbers(ps, order)

	head := m.d.header(m.w)
	headH := lipgloss.Height(head)
	bodyH := max(m.h-headH-1, 6)
	bottomH := 0
	if len(lay.bottom) > 0 {
		bottomH = min(max(bodyH/4, 6), 12)
	}
	colH := bodyH - bottomH
	ws := colWidths(m.w, len(lay.cols))
	colW := ws[0]
	var cols []string
	tallest := 0
	for ci, c := range lay.cols {
		w := ws[ci]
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

// box renders a panel, keeping its cursor visible.
func (m *model) box(p panel, w, h int) string {
	focused := p.key == m.focus
	sel := min(m.list(p.key).sel, max(0, len(p.rows)-1))
	m.list(p.key).sel = sel // fewer rows since (a reload): the cursor is on the last, for the keys too
	visible := max(h-boxChrome, 1)
	span := visible
	if len(p.rows) > visible && visible > 1 {
		span = visible - 1 // the last line says how much is hidden (one line: the row itself)
	}
	off := m.list(p.key).off
	if focused {
		off = follow(off, sel, span, len(p.rows), m.margin(span))
	}
	off = max(0, min(off, len(p.rows)-span))
	m.list(p.key).off, m.list(p.key).span = off, span
	if !focused {
		sel = -1
	}
	return numbered(box(p, w, h, sel, off, focused), m.nums[p.key])
}

// numbers notes the digit that focuses each panel of the screen: 1..9 in the focus order.
func (m *model) numbers(ps []panel, order []int) {
	m.nums = map[panelID]int{}
	for i, k := range order {
		if i < 9 {
			m.nums[ps[k].key] = i + 1
		}
	}
}

// numbered writes the digit n into a box's top border, after its corner: ╭─(1)───╮. Zero, or
// a box too narrow for it, stays as it is.
func numbered(box string, n int) string {
	if n < 1 || n > 9 {
		return box
	}
	return strings.Replace(box, "╭─────", fmt.Sprintf("╭─(%d)─", n), 1)
}
