package monitor

import (
	"context"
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
	// HideFinishedScopes takes a scope whose tickets are all closed out of the Scopes panel
	// this long after its last activity (0: never); a search there still finds it.
	HideFinishedScopes time.Duration
	// Layout is the board's layout at the start: auto (or ""), tabs or dashboard.
	Layout string
	// Save keeps a setting changed on the Settings screen (git config gtix.monitor.<key>);
	// nil: for the session only.
	Save func(key, value string) error
	// Scope returns the scope worked in and how it was chosen, on every reload, so switching
	// branches switches the scope; nil means no scope. All shows every ticket (the Scopes panel's All tickets).
	Scope func() Origin
	All   bool
	// Act runs a gtix command (approve, reject, review, close, reopen, with its arguments)
	// and returns its output; Edit gives the command that edits a ticket in $EDITOR. Without
	// them the monitor only shows.
	Act func(args ...string) (ActResult, error)
	// Version is the program's version, shown on the help page: a monitor left running
	// across an upgrade says which build it is.
	Version string
	// Newer is the newer release the update check knows of ("" for none, nil: no check); it
	// reads a cache, and is asked at most once a minute.
	Newer func() string
	// Upgrade runs gtix upgrade (U, then U again, when Newer names a release) and says what it
	// did; nil: U only says how to upgrade.
	Upgrade func(ctx context.Context) (string, error)
	// Check asks for the latest release now (U, then U again, when none newer is known): the
	// newer release, or "" when this is the latest; nil: no update check (a development build).
	Check func(ctx context.Context) (string, error)
	// NoUpdateCheck switches the daily update check off (Settings; git config gtix.updateCheck):
	// no ⬆ button for what it finds.
	NoUpdateCheck bool
	// NoSquash: sync pushes each change's commit rather than one (Settings; git config
	// gtix.squash, which store.Sync reads on every sync)
	NoSquash bool
	Edit     func(id string) *exec.Cmd

	clock func() time.Time // the time now; nil is time.Now (tests pin it)
}

// prefs is what the user chose in this session, kept across reloads: the board shows it.
// Snapshot and Frame show none of it.
type prefs struct {
	pick *string // scope chosen in the scopes panel for this session; nil follows the branch
	// kept is the scope the branch last gave: kept when the branch changes to one without a
	// binding (an agent's new branch, a detached HEAD), until one with a binding comes
	kept string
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

func load(b backend, o Options, p prefs) (*data, error) {
	sn, err := b.Load()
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
		if (how.How == coderepo.HowUnbound || how.How == coderepo.HowDetached) && p.kept != "" {
			how = Origin{Name: p.kept, How: howKept, Text: string(how.How)} // Text: why (unbound, detached)
		}
		v.Scope = how.Name
		bound, branch = coderepo.ScopeBranches(), coderepo.Branch()
	}
	branchScope, branchHow := v.Scope, how.How
	if p.pick != nil {
		v.Scope, how = *p.pick, Origin{Name: *p.pick, How: howPicked, Text: string(howPicked)}
	}
	full := ticket.Analyze(sn.Tickets, last, o.Stale, now)
	d := &data{hideFinished: o.HideFinishedScopes, at: b.Place(), sn: sn, full: full, a: full.In(v), how: how, branchScope: branchScope, branchHow: branchHow, bound: bound, branch: branch,
		last: last, sync: b.Status(), now: now}
	return d, nil
}

// Snapshot renders the dashboard once, without interaction, rows per panel at most.
func Snapshot(s *store.Store, o Options, width, rows int) (string, error) {
	d, err := load(newBackend(s), o, prefs{})
	if err != nil {
		return "", err
	}
	ps := d.panels("", prefs{})
	lay := makeLayout(ps, width)
	height := func(p panel) int { return min(want(p), rows+3) }
	var b strings.Builder
	b.WriteString(d.header(width, synced{}) + "\n")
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
	return frame(s, o, prefs{}, width, height, focus)
}

// frame is Frame with the session's choices p.
func frame(s *store.Store, o Options, p prefs, width, height int, focus string) (string, error) {
	m := newModel(s, o)
	m.prefs = p
	m.w, m.h, m.board.focus = width, height, panelID(focus)
	d, err := load(m.b, o, p)
	if err != nil {
		return "", err
	}
	m.d = d
	switch {
	case focus == "insights":
		m.board.focus, m.ins.on = "", true
	case d.a.ByID[focus] != nil:
		m.board.focus, m.ticket.id = "", focus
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
	return &model{b: newBackend(s), o: o, ins: insightState{sel: -1}, ticket: ticketState{sel: -1}, board: boardState{lists: map[panelID]*listState{}, layout: layoutOf(o.Layout)}}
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
	d, err := load(m.b, o, prefs{})
	if err != nil {
		return err
	}
	m.d = d
	m.prefs.kept = d.keep("")
	if o.Newer != nil { // known at once, then asked again on reloads
		m.chrome.newer, m.chrome.newerAt = o.Newer(), o.now()
	}
	_, err = tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
	return err
}

type model struct {
	notes *noteBox // nil: nothing collects the store's notes
	b     backend  // the store
	o     Options
	prefs prefs // the session's choices: picked scope, scope search, expanded rows
	d     *data
	w, h  int
	err   error

	board  boardState   // the panels: focus, lists, search, layout
	ticket ticketState  // the open ticket
	ins    insightState // the Insights page
	set    settingsState
	sync   syncState   // the background sync and what it brought
	act    actState    // an action asked for or running
	chrome chromeState // what is around and over the screens: notes, popup, help, tap areas
}

// boardState is the board of panels.
type boardState struct {
	focus       panelID                // the focused panel
	moreFrom    panelID                // where back from More returns while it has a tab (Update)
	lists       map[panelID]*listState // cursor, scroll and rows shown per panel: list(k)
	filter      string
	filtering   bool
	scopeTyping bool    // the scope search is typed: keys edit it
	layout      int     // 0 auto, 1 tabbed, 2 dashboard; "v" switches to the one not shown
	zoom        panelID // the panel zoomed to fill the screen (z, its digit again, S): zoomed()
}

// ticketState is the ticket shown full screen.
type ticketState struct {
	id      string     // the ticket shown, "" for none
	off     int        // its scroll offset
	sel     int        // the related ticket selected in the open one (-1: none)
	sec     int        // the section of the open ticket tab moved to
	head    bool       // tab moved to the section: its heading is highlighted
	secOff  int        // where sectionJump left the page: scrolled since when it differs
	doc     *detailBuf // the open ticket's page, for docKey (ticketPage)
	docKey  docKey
	secLine int      // where that section began then: a reload that moved it means scrolled
	back    bool     // back just restored the selection: scroll it into sight once
	at      string   // the id of the selected related ticket, found again after a reload
	line    int      // the line the selected related ticket was drawn on (-1: none)
	links   []link   // tappable lines of the open ticket, relative to the screen
	stack   []opened // tickets opened before the current one, for back
}

// insightState is the Insights page.
type insightState struct {
	on      bool      // the Insights page is shown ("i")
	targets []itarget // tappable parts of the Insights page, in screen lines
	all     []itarget // all of them, in page lines, for tab / enter
	sel     int       // selected one (tab), -1 for none
	view    int       // lines of the page on screen
	lines   int       // lines of the whole page
	off     int       // its scroll offset
}

// syncState is the background sync.
type syncState struct {
	running bool
	shown   synced // the last sync's time and what it said, for the header
	err     string // the error of the last sync, if it failed
	gen     int    // generation of the periodic sync timer
	// news is what the syncs since the last s brought for the user, newsAll the rest
	news, newsAll []digest.Change
}

// actState is an action on a ticket.
type actState struct {
	ask     *ask     // an action waiting for confirmation in the footer
	running string   // the action whose command runs, "" for none: no other starts meanwhile
	picked  []string // the ids Y collected for the clipboard; y starts the list over
}

// chromeState is what is drawn around and over the screens, and where a tap lands.
type chromeState struct {
	newer   string    // a newer release (Options.Newer), shown in the footer
	newerAt time.Time // when Newer was asked
	upAt    time.Time // a first U: a second within quitWindow upgrades
	upState int       // upIdle, upRunning, upDone
	help    bool
	pop     *popup // a message over the screen until a key or a tap closes it
	note    string // short confirmation shown in the footer for a few seconds
	noteAt  time.Time
	quitAt  time.Time       // the first q: a second one within quitWindow quits
	rects   []rect          // panel areas of the last frame (dashboard)
	hits    []hit           // card areas of the last frame (tabbed)
	buttons []button        // clickable labels of the last frame
	nums    map[panelID]int // the digit that focuses each panel, drawn in its frame (1..9)
}

// tabbed reports whether the small-screen layout is in use: one panel at a time.
func (m *model) tabbed() bool {
	switch m.board.layout {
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
	ps := m.d.panels(m.board.filter, m.prefs)
	if !m.tabbed() {
		return ps, makeLayout(ps, m.w).order()
	}
	menu := panel{key: pMore, short: "More", n: -1, title: "More panels", empty: ""}
	bar := m.tabLayout(ps)
	for _, k := range secondaryTabs { // in the order of the tab bar and the digits
		i := ps.index(k)
		if i < 0 || slices.Contains(bar.keys, k) { // not shown, or it has a tab: not in the menu
			continue
		}
		p := ps[i]
		count := ""
		if p.n >= 0 {
			count = fmt.Sprintf("%d", p.n)
		}
		menu.rows = append(menu.rows, row{lead: sBold.Render(p.short), suffix: sDim.Render(count), title: sDim.Render(panelSpecs[p.key].hint), act: focusOn(p.key)})
	}
	menu.rows = append(menu.rows, row{lead: sBold.Render("Insights"), title: sDim.Render("burn-down, throughput, forecast, flow, cycle time"), act: intent{kind: doInsights}},
		row{lead: sBold.Render("Settings"), title: sDim.Render("hide finished scopes, stale, sync, layout, scroll (,)"), act: intent{kind: doSettings}})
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
	if m.chrome.pop != nil && m.w > 0 {
		v = m.overlay(v)
	}
	if ls := strings.Split(v, "\n"); m.h > 0 && len(ls) > m.h { // a screen too short for the layout's least: its top
		v = strings.Join(ls[:m.h], "\n")
	}
	return v
}

func (m *model) screenView() string {
	m.chrome.rects, m.chrome.buttons, m.chrome.hits = nil, nil, nil
	if m.board.zoom != "" && !m.zoomed() { // the focus moved on (a tap, a search, a reload): no zoom left behind
		m.board.zoom = ""
	}
	if m.w == 0 {
		return "loading…"
	}
	if m.chrome.help {
		return m.helpPage()
	}
	switch m.mode() {
	case modeTicket:
		return m.detailView()
	case modeInsights:
		return m.insightsView()
	case modeSettings:
		return m.settingsView()
	}
	if m.tabbed() {
		return m.tabbedView()
	}
	f := m.settleDashboard()
	return lipgloss.JoinVertical(lipgloss.Left, f.head, dashboardBody(f), m.footer(f.footY))
}

// dashFrame is the dashboard as settled: its header, the boxes of each column and those
// across the bottom, and the line the footer goes on.
type dashFrame struct {
	head   string
	cols   [][]boxFrame
	bottom []boxFrame
	footY  int
}

// settleDashboard lays the panels out and fits the board state to them: the focus, the
// panels' digits, each list's cursor and offset, and the rects that taps find.
func (m *model) settleDashboard() dashFrame {
	ps := m.d.panels(m.board.filter, m.prefs)
	lay := makeLayout(ps, m.w)
	order := lay.order()
	m.focusIndex(ps, order)
	m.numbers(ps)

	head := m.d.header(m.w, m.sync.shown)
	headH := lipgloss.Height(head)
	bodyH := max(m.h-headH-1, 6)
	if i := ps.index(m.board.focus); m.zoomed() && i >= 0 { // the focused panel alone, all of the body
		ps[i].title += zoomHint
		lay = layout{cols: [][]int{{i}}}
	}
	bottomH := 0
	if len(lay.bottom) > 0 {
		bottomH = min(max(bodyH/4, 6), 12)
	}
	colH := bodyH - bottomH
	ws := colWidths(m.w, len(lay.cols))
	colW := ws[0]
	f := dashFrame{head: head}
	tallest := 0
	for ci, c := range lay.cols {
		w := ws[ci]
		var sub []panel
		for _, i := range c {
			sub = append(sub, ps[i])
		}
		hs := share(sub, colH, 4)
		if len(sub) == 1 && len(lay.cols) == 1 { // zoomed: at full height
			hs[0] = colH
		}
		var boxes []boxFrame
		y := headH
		for j, p := range sub {
			boxes = append(boxes, m.settleBox(p, w, hs[j]))
			m.chrome.rects = append(m.chrome.rects, rect{key: p.key, x: ci * colW, y: y, w: w, h: hs[j]})
			y += hs[j]
		}
		tallest = max(tallest, y-headH)
		f.cols = append(f.cols, boxes)
	}
	y := headH + tallest
	for _, i := range lay.bottom {
		f.bottom = append(f.bottom, m.settleBox(ps[i], m.w, bottomH))
		m.chrome.rects = append(m.chrome.rects, rect{key: ps[i].key, x: 0, y: y, w: m.w, h: bottomH})
		y += bottomH
	}
	f.footY = y
	return f
}

// dashboardBody draws the settled columns side by side and the bottom boxes under them.
func dashboardBody(f dashFrame) string {
	var cols []string
	for _, c := range f.cols {
		var boxes []string
		for _, b := range c {
			boxes = append(boxes, drawBox(b))
		}
		cols = append(cols, lipgloss.JoinVertical(lipgloss.Left, boxes...))
	}
	parts := []string{lipgloss.JoinHorizontal(lipgloss.Top, cols...)}
	for _, b := range f.bottom {
		parts = append(parts, drawBox(b))
	}
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

// boxFrame is a panel as settled in a box of w by h: its cursor (-1: none) and offset.
type boxFrame struct {
	p              panel
	w, h, sel, off int
	focused        bool
	num            int // the digit that focuses it, 0 for none
}

// settleBox fits the panel's list to a box of w by h: the cursor on a row that is still
// there (a reload), in sight when focused; the offset and the rows in sight noted for keys.
func (m *model) settleBox(p panel, w, h int) boxFrame {
	focused := p.key == m.board.focus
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
	return boxFrame{p: p, w: w, h: h, sel: sel, off: off, focused: focused, num: m.chrome.nums[p.key]}
}

// drawBox draws a settled panel with its digit in the border.
func drawBox(b boxFrame) string {
	return numbered(box(b.p, b.w, b.h, b.sel, b.off, b.focused), b.num)
}

// numbers notes the digit that focuses each panel of the screen, for its border.
func (m *model) numbers(ps panelList) {
	m.chrome.nums = map[panelID]int{}
	for i, k := range digitPanels {
		if ps.has(k) {
			m.chrome.nums[k] = i + 1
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
