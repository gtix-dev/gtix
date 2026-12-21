package monitor

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/digest"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// Origin is the scope the monitor shows and where it comes from: How for the code, Text to
// show (the CLI's words, or an error).
type Origin struct {
	Name string
	How  coderepo.How
	Text string
}

// howPicked is a scope chosen in the Scopes panel for this session.
const howPicked coderepo.How = "picked"

// unbound reports whether the branch has no scope bound, so the header suggests one. An
// error that says so counts too (GTIX_SCOPE set to a scope that is "not bound"), as before.
func (o Origin) unbound() bool {
	return o.How == coderepo.HowUnbound || o.How == "" && strings.Contains(o.Text, "not bound")
}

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
	m.w, m.h, m.focus = width, height, focus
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
	return &model{s: s, l: &store.Loader{S: s}, o: o, insSel: -1, detailSel: -1, sel: map[string]int{}, off: map[string]int{}, span: map[string]int{}}
}

// noteBox collects what the store repaired while the TUI owns the terminal (sync runs in a
// command goroutine); reload shows the newest in the footer.
type noteBox struct {
	mu   sync.Mutex
	list []string
}

func (b *noteBox) add(msg string) { b.mu.Lock(); b.list = append(b.list, msg); b.mu.Unlock() }

// take empties the box and returns what it held; nil for no box.
func (b *noteBox) take() []string {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	l := b.list
	b.list = nil
	return l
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

type (
	tickMsg     time.Time
	syncTickMsg int // the timer's generation: only the newest one syncs
	syncDoneMsg struct {
		res       store.SyncResult
		err       error
		asked     bool // the user pressed s
		local     bool // there is no remote: the pending changes were only committed
		committed int  // how many, then
	}
)

type model struct {
	notes *noteBox // nil: nothing collects the store's notes
	s     *store.Store
	l     *store.Loader
	o     Options
	d     *data
	w, h  int

	focus         string         // key of the focused panel
	sel, off      map[string]int // cursor and scroll per panel key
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

	rects      []rect         // panel areas of the last frame (dashboard)
	hits       []hit          // card areas of the last frame (tabbed)
	buttons    []button       // clickable labels of the last frame
	layout     int            // 0 auto, 1 tabbed, 2 dashboard; "v" cycles
	insights   bool           // the Insights page is shown ("i")
	insTargets []itarget      // tappable parts of the Insights page, in screen lines
	insAll     []itarget      // all of them, in page lines, for tab / enter
	insSel     int            // selected one (tab), -1 for none
	insView    int            // lines of the page on screen
	insLines   int            // lines of the whole page
	insOff     int            // its scroll offset
	links      []link         // tappable lines of the open ticket, relative to the screen
	span       map[string]int // rows of each panel visible in the last frame
	nums       map[string]int // the digit that focuses each panel, drawn in its frame (1..9)
	stack      []opened       // tickets opened before the current one, for back
}

type opened struct {
	id   string
	off  int
	sel  int    // the related ticket selected in it (-1: none)
	at   string // its id, to find it again when the ticket's links changed
	line int    // the line it was drawn on, to follow it when a reload moved it
}

// back closes the open ticket, returning to the previous one if there is one.
func (m *model) back() {
	m.detail, m.detailSel, m.detailSec, m.detailHead, m.detailSecOff = "", -1, 0, false, -1
	if n := len(m.stack); n > 0 { // the ticket we came from, with what was selected in it
		o := m.stack[n-1]
		m.detail, m.detailOff, m.detailSel, m.detailAt, m.detailLine = o.id, o.off, o.sel, o.at, o.line
		m.detailBack = true // its selection is shown again, even if the screen shrank meanwhile
		m.stack = m.stack[:n-1]
	}
}

// followFilter shows the search results while there is a filter, and leaves them when it
// is cleared.
func (m *model) followFilter() {
	switch {
	case m.filter != "":
		m.focus = "found"
	case m.focus == "found":
		m.focus = "active" // the first panel, as when the monitor starts
	}
}

// show opens a ticket; from an open ticket it remembers where to go back to.
func (m *model) show(id string) {
	if m.detail != "" && m.detail != id {
		m.stack = append(m.stack, opened{m.detail, m.detailOff, m.detailSel, m.detailAt, m.detailLine})
	}
	m.detail, m.detailOff, m.detailSel, m.detailSec, m.detailHead, m.detailSecOff = id, 0, -1, 0, false, -1
}

// hit is where a card of the focused panel was drawn in the tabbed layout.
type hit struct {
	y0, y1, idx int
	more        bool // the "+N more" line: a tap selects the entry it hides, opening nothing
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
func (m *model) screen() ([]panel, []int) {
	ps := m.d.panels(m.filter)
	if !m.tabbed() {
		return ps, makeLayout(ps, m.w).order()
	}
	menu := panel{key: "more", short: "More", n: -1, title: "More panels", empty: ""}
	bar := m.tabLayout(ps)
	for _, p := range ps {
		if slices.Contains(bar.keys, p.key) { // it has a tab: not in the menu
			continue
		}
		count := ""
		if p.n >= 0 {
			count = fmt.Sprintf("%d", p.n)
		}
		menu.rows = append(menu.rows, row{lead: sBold.Render(p.short), suffix: sDim.Render(count), title: sDim.Render(hints[p.key]), open: p.key})
	}
	menu.rows = append(menu.rows, row{lead: sBold.Render("Insights"), title: sDim.Render("burn-down, throughput, forecast, flow, cycle time"), open: "insights"})
	if v := m.d.a.View; v.Scope != "" {
		label, hint := "All scopes", "show every ticket, not only "+v.Scope
		if v.All {
			label, hint = "Scope "+v.Scope, "back to the tickets of "+v.Scope
		}
		menu.rows = append(menu.rows, row{lead: sBold.Render(label), title: sDim.Render(hint), open: "all"})
	}
	ps = append(ps, menu)
	var order []int // as the tab bar: the panels with a tab, More, then those only in the menu
	keys := append(slices.Clone(bar.keys), "more")
	for _, k := range secondaryTabs {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		for i, p := range ps {
			if p.key == k {
				order = append(order, i)
			}
		}
	}
	return ps, order
}

// secondaryTabs are the panels after the primary ones in the tab bar, as many as fit.
var secondaryTabs = []string{"closed", "epics", "blocked", "critical", "scopes", "boundary", "activity", "warnings"}

var hints = map[string]string{
	"scopes":   "every feature: progress, switch the view, the branch's default",
	"boundary": "dependencies between this scope and others",
	"blocked":  "tickets waiting on unresolved dependencies",
	"critical": "longest dependency chain, and what unblocks most",
	"epics":    "progress of open epics and parent tickets",
	"activity": "newest log entries from every clone",
	"warnings": "missing references, cycles, stale work",
	"closed":   "recently closed tickets, newest first (c hides)",
}

// open acts on a row: a menu entry opens its panel, a ticket row opens the ticket.
func (m *model) open(r row) {
	switch {
	case r.do != nil:
		from, before := m.focus, m.noteAt
		r.do(m)
		if from == "scopes" { // a scope chosen: show it
			m.findScope("") // the cursor stays on the scope chosen
			m.backToBoard(true, before)
		}
	case r.open == "insights":
		m.insights, m.insOff, m.insSel = true, 0, -1
	case r.open == "all": // from the More menu: show the board in the new view
		before := m.noteAt
		m.toggleAll()
		m.backToBoard(true, before)
	case r.open != "":
		m.focus = r.open
	case r.id != "" && m.d.a.ByID[r.id] != nil:
		m.show(r.id)
	}
}

func (m *model) Init() tea.Cmd {
	cmds := []tea.Cmd{tick(m.o.Interval)}
	if m.o.SyncEvery > 0 {
		cmds = append(cmds, m.syncNow(false))
	}
	return tea.Batch(cmds...)
}

func tick(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// syncNow syncs in the background; asked is a sync the user started (s), whose failure always
// opens a popup. A periodic sync (--sync) opens one only when its error changes, so a remote
// that stays out of reach does not cover the screen every minute.
func (m *model) syncNow(asked bool) tea.Cmd {
	if !m.s.Git || m.syncing {
		return nil
	}
	m.syncing = true
	m.d.syncMsg = sDim.Render("syncing…")
	if !m.d.sync.Remote { // nothing to exchange: s still commits what the actions left
		m.d.syncMsg = sDim.Render("committing…")
		return func() tea.Msg {
			n, err := m.s.Commit()
			return syncDoneMsg{committed: n, local: true, err: err, asked: asked}
		}
	}
	return func() tea.Msg {
		res, err := m.s.Sync()
		return syncDoneMsg{res: res, err: err, asked: asked}
	}
}

// newsMax caps what the monitor keeps of the syncs since the last s.
const newsMax = 100

// addNews keeps what a sync brought until the user presses s.
func (m *model) addNews(res store.SyncResult) {
	keep := func(l []digest.Change) []digest.Change { return l[max(len(l)-newsMax, 0):] }
	m.news = keep(append(m.news, res.ForMe()...))
	m.newsAll = keep(append(m.newsAll, res.Others()...))
}

// showNews opens a popup with what the syncs since the last s brought for the user, and
// forgets it; without anything for the user it shows nothing (the header has the summary).
func (m *model) showNews() {
	if len(m.news) > 0 {
		var v ticket.View
		if m.d != nil && m.d.a != nil {
			v = m.d.a.View
		}
		// what is for the user, one line each so the popup fits a small screen; the rest is
		// counted only, the panels show it
		lines := digest.Lines(digest.InViewFirst(m.news, v), nil, 8)[1:]
		for i, l := range lines {
			lines[i] = trunc(l, max(min(m.w-4, popupMaxW)-4, 20))
		}
		if n := len(m.newsAll); n > 0 {
			lines = append(lines, "", sDim.Render(fmt.Sprintf("and %d other change(s), not for you", n)))
		}
		m.popup(sOK, fmt.Sprintf("for you, from the sync (%d)", len(m.news)), lines)
	}
	m.news, m.newsAll = nil, nil
}

// toggleAll switches between the scope and every ticket.
func (m *model) toggleAll() {
	if m.d.a.View.Scope == "" {
		return
	}
	m.o.All = !m.o.All
	m.resetLists()
	m.reload()
}

// resetLists moves every list but the scopes panel back to the top, after the view changed.
func (m *model) resetLists() {
	sel, off := m.sel["scopes"], m.off["scopes"]
	m.sel, m.off = map[string]int{"scopes": sel}, map[string]int{"scopes": off}
}

// backToBoard leaves a panel opened from the More menu, or the scopes panel after choosing a
// scope, for the board, focused on what is next; scope says to name the scope now in view,
// after what the reload of the new view said since before (a warning is not lost).
func (m *model) backToBoard(scope bool, before time.Time) {
	m.focus = "ready"
	if scope {
		label := m.d.scopeLabel(true)
		if label == "" {
			label = "all tickets"
		}
		note := sDim.Render("now viewing ") + label + sDim.Render(" · S to switch")
		if m.note != "" && m.noteAt.After(before) {
			note = m.note + sDim.Render(" · ") + note
		}
		m.flash(note)
	}
}

// pickScope shows a scope for this session without changing the branch binding; nil goes
// back to the branch's scope.
func (m *model) pickScope(name *string) {
	if name != nil && *name == m.d.branchScope {
		name = nil // the branch's own scope: back to following the branch
	}
	m.o.pick, m.o.All = name, false
	m.resetLists()
	m.reload()
	m.cursorOnScope(m.d.a.View.Scope)
}

// cursorOnScope keeps the scopes panel's cursor on a scope when rows come and go above it.
func (m *model) cursorOnScope(key string) {
	if sc, ok := m.d.scopes(); ok {
		for i, r := range sc.rows {
			if r.scope == key && key != "" {
				m.sel["scopes"] = i
			}
		}
	}
}

// bindScope binds the current code branch to a scope ("" for none), like a checkout.
// It reports whether it bound.
func (m *model) bindScope(name string) bool {
	branch := coderepo.Branch()
	if branch == "" {
		m.flash(sBad.Render("not on a branch: nothing to bind"))
		return false
	}
	if err := coderepo.BindScope(branch, name); err != nil {
		m.flash(sBad.Render(firstLine(err.Error())))
		return false
	}
	if name == "" {
		m.flash(sOK.Render("⎇" + branch + " has no default scope now: every ticket (gtix scope --clear)"))
	} else {
		m.flash(sOK.Render("◇" + ticket.ScopeTitle(name) + " is now the default on ⎇" + branch + " (gtix scope)"))
	}
	m.pickScope(nil)
	return true
}

func (m *model) flash(s string) { m.note, m.noteAt = s, m.o.now() }

// popup is a message drawn over whatever is on screen: what went wrong, in full. The screen
// under it keeps its place, and any key or tap closes it.
type popup struct {
	style lipgloss.Style
	title string
	lines []string
}

func (m *model) popup(st lipgloss.Style, title string, lines []string) {
	m.pop = &popup{style: st, title: title, lines: lines}
}

// overlay draws the popup over the middle of screen.
func (m *model) overlay(screen string) string {
	w := min(m.w-4, popupMaxW)
	if w < 20 {
		w = m.w
	}
	body := m.pop.style.Bold(true).Render(m.pop.title) + "\n\n" +
		strings.Join(m.pop.lines, "\n") + "\n\n" + sDim.Render("any key or tap closes this")
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(m.pop.style.GetForeground()).
		Padding(0, 1).Width(max(w-2, 1)).Render(body)
	boxLines := strings.Split(box, "\n")
	if len(boxLines) > m.h { // keep the end, where the key to close it is
		boxLines = boxLines[len(boxLines)-m.h:]
	}
	lines := strings.Split(screen, "\n")
	for len(lines) < m.h {
		lines = append(lines, "")
	}
	bw := lipgloss.Width(boxLines[0])
	x, y := max((m.w-bw)/2, 0), max((m.h-len(boxLines))/2, 0)
	for i, b := range boxLines {
		l := lines[y+i]
		left := ansi.Truncate(l, x, "")
		if pad := x - ansi.StringWidth(left); pad > 0 {
			left += strings.Repeat(" ", pad)
		}
		lines[y+i] = left + "\x1b[0m" + b + "\x1b[0m" + ansi.TruncateLeft(l, x+bw, "")
	}
	return strings.Join(lines, "\n")
}

// tail is the footer's right part: a fresh note, else the given hint.
func (m *model) tail(hint string) string {
	if m.note != "" && m.o.now().Sub(m.noteAt) < noteTTL {
		return m.note
	}
	return hint
}

func (m *model) reload() {
	if ns := m.notes.take(); len(ns) > 0 {
		m.flash(sWarn.Render(strings.Join(ns, " · ")))
	}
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
		if int(msg) != m.syncGen { // a timer from before a later sync: the newer one is running
			return m, nil
		}
		return m, m.syncNow(false)
	case syncDoneMsg:
		m.syncing = false
		m.reload()
		if msg.err != nil {
			m.addNews(msg.res) // a push that failed after pulling: what came in is kept
			m.d.syncMsg = sBad.Render("sync failed: " + firstLine(msg.err.Error()))
			if text := msg.err.Error(); msg.asked || text != m.syncErr {
				lines := strings.Split(text, "\n")
				if store.NeedsYou(msg.err) {
					lines = append(lines, "", "The monitor cannot ask for a passphrase or a password: unlock the key (ssh-add), or run `gtix sync` in a terminal.")
				}
				m.popup(sBad, "sync failed", lines)
			}
			m.syncErr = msg.err.Error()
		} else {
			m.syncErr = ""
			m.d.syncedAt, m.d.syncMsg = m.o.now(), ""
			switch {
			case msg.local && msg.committed > 0:
				m.d.syncedAt = time.Time{}
				m.flash(sOK.Render(fmt.Sprintf("committed %d change(s) · no remote to push to", msg.committed)))
			case msg.local:
				m.d.syncedAt = time.Time{}
				if msg.asked {
					m.flash(sDim.Render("nothing to commit · no remote to push to"))
				}
			case msg.res.Pulled+msg.res.Pushed > 0 || len(msg.res.Resolved) > 0:
				m.d.syncMsg = sOK.Render(msg.res.String())
				m.addNews(msg.res)
			}
			// what came in for the user opens a popup after s; a periodic sync must not cover
			// the screen, so its news waits in the header for the next s
			if msg.asked {
				m.showNews()
			} else if n := len(m.news); n > 0 {
				m.d.syncMsg = sOK.Render(fmt.Sprintf("%d for you, s lists them", n))
				if msg.res.Pulled+msg.res.Pushed > 0 {
					m.d.syncMsg = sOK.Render(msg.res.String()+" · ") + m.d.syncMsg
				}
			}
		}
		if m.o.SyncEvery > 0 { // every sync, also one s started, restarts the one timer
			m.syncGen++
			gen := m.syncGen
			return m, tea.Tick(m.o.SyncEvery, func(time.Time) tea.Msg { return syncTickMsg(gen) })
		}
	case actDoneMsg:
		m.done(msg)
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
	armed := m.quitting()
	m.quitAt = time.Time{} // any key but a second back on the board cancels a first one
	if key == "ctrl+c" {   // at once, whatever is open or typed
		return tea.Quit
	}
	if m.pop != nil {
		m.pop = nil
		return nil
	}
	switch { // the modes, innermost first
	case m.filtering:
		m.filterKey(k)
		return nil
	case m.scopeTyping:
		m.scopeFindKey(k)
		return nil
	case m.ask != nil:
		return m.askKey(k)
	case m.help:
		m.help = false
		return nil
	case m.detail != "":
		return m.detailModeKey(key)
	case m.insights:
		return m.insightsKey(key)
	case isBack(key) && m.focus == "scopes" && m.o.scopeFind != "": // back: the scope search first
		m.findScope("")
		return nil
	case isBack(key) && m.filter == "" && m.hasTab(m.focus): // on the board itself
		return m.quitKey(armed) // nothing left to go back from: twice quits
	}
	return m.boardKey(key)
}

// isBack says key goes one step back: esc, backspace and q, the same on every screen.
func isBack(key string) bool { return key == "esc" || key == "backspace" || key == "q" }

// quitWindow is how long a first back on the board waits for the second: as long as its
// note shows.
const quitWindow = noteTTL

// fold expands (+) or collapses (-) the selected row's children; - on a child collapses its
// parent and selects it; * expands every row of the panel that has children, or collapses
// them all when each is open.
func (m *model) fold(p panel, key string) {
	if m.o.expanded == nil {
		m.o.expanded = map[string]bool{}
		m.d.expanded = m.o.expanded
	}
	i := m.sel[p.key]
	if i >= len(p.rows) {
		return
	}
	r := p.rows[i]
	// the panels share the trees (a panel may list a ticket twice, too): each keeps its
	// cursor on the row it was on, found again after the rows moved
	keep := map[string]place{}
	before, _ := m.screen()
	for _, q := range before {
		if j := m.sel[q.key]; j < len(q.rows) {
			keep[q.key] = placeOf(q.rows, j)
		}
	}
	defer func() {
		after, _ := m.screen()
		for _, q := range after {
			if at, ok := keep[q.key]; ok {
				if j := at.find(q.rows); j >= 0 {
					m.sel[q.key] = j
				}
			}
		}
	}()
	if key == "±" { // a tap on the marker: the other way
		key = "+"
		if m.o.expanded[r.id] {
			key = "-"
		}
	}
	switch {
	case key == "+" && r.kids:
		m.o.expanded[r.id] = true
	case key == "+" && r.id != "": // say why nothing opens
		m.flash(sDim.Render(r.id + " has no children to show (▸ marks the rows that have)"))
	case key == "-" && r.kids && m.o.expanded[r.id]: // a tree row (not Activity's) that is open
		delete(m.o.expanded, r.id)
	case key == "-" && r.under != "":
		delete(m.o.expanded, r.under)
		for j := i - 1; j >= 0; j-- { // the parent's row, above
			if p.rows[j].id == r.under {
				keep[p.key] = placeOf(p.rows, j)
				break
			}
		}
	case key == "*" && slices.ContainsFunc(p.rows, func(q row) bool { return q.kids }):
		open := true // every level shown: * hides them all, else shows them all
		for _, q := range p.rows {
			open = open && (!q.kids || m.o.expanded[q.id])
		}
		var all func(id string, seen map[string]bool)
		all = func(id string, seen map[string]bool) { // id and its descendants with children
			if seen[id] {
				return
			}
			seen[id] = true
			if ks := m.d.visibleChildren(id); len(ks) > 0 {
				if open {
					delete(m.o.expanded, id)
				} else {
					m.o.expanded[id] = true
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

// related are the tickets the open one links to, by line: what tab walks and enter opens.
func (m *model) related() []link {
	t := m.d.a.ByID[m.detail]
	if t == nil {
		return nil
	}
	_, links := m.detailLines(t)
	return links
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
	switch {
	case (key == "j" || key == "down") && m.sel[p.key] >= len(p.rows)-1:
		dir = 1
	case (key == "k" || key == "up") && m.sel[p.key] <= 0:
		dir = -1
	default:
		return false
	}
	if i := cur + dir; i >= 0 && i < len(order) && ps[order[i]].key != "more" {
		q := ps[order[i]]
		m.focus = q.key
		if dir > 0 {
			m.sel[q.key] = 0
		} else {
			m.sel[q.key] = max(0, len(q.rows)-1)
		}
	}
	return true // at an end, or at the More menu: stay
}

// relatedStep is j and k in a ticket, as on Insights: the next (previous) related ticket,
// scrolled into sight; past the first or the last, or with none, a line of the page. With
// none selected (it scrolled away) j takes the first one on screen, k the last one.
func (m *model) relatedStep(dir int) {
	links, view := m.related(), m.pageView()
	on := func(l link) bool { return l.line >= m.detailOff && l.line < m.detailOff+view }
	switch {
	case m.detailSel >= 0 && m.detailSel+dir >= 0 && m.detailSel+dir < len(links):
		m.detailSel += dir
	case m.detailSel < 0 && dir > 0 && slices.ContainsFunc(links, on):
		m.detailSel = slices.IndexFunc(links, on)
	case m.detailSel < 0 && dir < 0 && slices.ContainsFunc(links, on):
		for i := len(links) - 1; i >= 0; i-- {
			if on(links[i]) {
				m.detailSel = i
				break
			}
		}
	default:
		m.detailOff, m.detailSecOff = max(0, m.detailOff+dir), -1 // clamped when drawn; scrolled
		return
	}
	m.detailAt = links[m.detailSel].id
	if line := links[m.detailSel].line; !on(links[m.detailSel]) {
		m.detailOff, m.detailSecOff = revealAt(line, view), -1
	}
}

// sections are where the open ticket's sections start: its top, then each heading.
func (m *model) sections() ([]int, []link) {
	secs, links, _ := m.sectionsOf()
	return secs, links
}

// sectionsOf is sections with how many lines the ticket has.
func (m *model) sectionsOf() ([]int, []link, int) {
	t := m.d.a.ByID[m.detail]
	if t == nil {
		return []int{0}, nil, 0
	}
	l := m.detailDoc(t)
	return append([]int{0}, l.heads...), l.links, len(l.out)
}

// sectionStep is tab in a ticket, as between the boxes of Insights: the next (previous)
// section at the top of the screen, around; its first related ticket is selected.
func (m *model) sectionStep(dir int) {
	secs, _ := m.sections()
	cur := m.detailSec
	if cur >= len(secs) || m.detailOff != m.detailSecOff || secs[cur] != m.detailSecLine {
		cur = 0 // scrolled since: the section at the top of the screen
		for i, l := range secs {
			if l <= m.detailOff {
				cur = i
			}
		}
	}
	m.sectionJump((cur + dir + len(secs)) % len(secs))
}

// sectionJump shows section i (1..9 is i+1) at the top and selects its first related ticket.
func (m *model) sectionJump(i int) {
	secs, links, n := m.sectionsOf()
	if i < 0 || i >= len(secs) {
		return
	}
	off := min(secs[i], max(0, n-m.pageView())) // as the page is drawn: the last ones below the top
	m.detailSec, m.detailOff, m.detailSecOff, m.detailSecLine, m.detailSel, m.detailHead = i, off, off, secs[i], -1, i > 0
	end := offEnd
	if i+1 < len(secs) {
		end = secs[i+1]
	}
	if j := slices.IndexFunc(links, func(l link) bool { return l.line >= secs[i] && l.line < end }); j >= 0 {
		m.detailSel, m.detailAt = j, links[j].id
	}
}

// quitting says a first back on the board waits for the second.
func (m *model) quitting() bool { return !m.quitAt.IsZero() && m.o.now().Sub(m.quitAt) < quitWindow }

// quitKey handles a back key on the board, where there is nothing to go back from: the
// second in a row quits; the first says so, with a warning when changes are not committed.
func (m *model) quitKey(armed bool) tea.Cmd {
	if armed {
		return tea.Quit
	}
	m.quitAt = m.o.now()
	note := sDim.Render("again to quit (q, esc or ⌫)")
	if m.d.sync.Pending > 0 || m.d.sync.Dirty {
		n := "changes"
		if m.d.sync.Pending > 0 {
			n = fmt.Sprintf("%d change(s)", m.d.sync.Pending)
		}
		note = sWarn.Render(n + " not committed yet: s commits them · q again quits (the next gtix command commits them)")
	}
	m.flash(note)
	return nil
}

// focusPanel shows panel, leaving help, detail and filter: a tap on its tab.
func (m *model) focusPanel(panel string) {
	m.help, m.detail, m.filtering, m.stack = false, "", false, nil
	m.focus = panel
}

// scopeFindLine is the footer while the scope search is typed.
func (m *model) scopeFindLine() string {
	return typing(sTitle.Render("find scope: "), m.o.scopeFind, "  enter ok · esc clear", m.w)
}

// findScope narrows the scopes panel to the scopes whose name contains text, from its top;
// cleared, the cursor stays on the scope it was on.
func (m *model) findScope(text string) {
	if text == m.o.scopeFind {
		return // nothing changes: the cursor stays
	}
	on := ""
	if sc, ok := m.d.scopes(); ok && m.sel["scopes"] < len(sc.rows) {
		on = sc.rows[m.sel["scopes"]].scope
	}
	m.o.scopeFind, m.d.scopeFind = text, text
	m.sel["scopes"], m.off["scopes"] = 0, 0
	if text == "" {
		m.cursorOnScope(on)
	}
}

// scopeFindKey edits the scope search while it is typed: the panel follows every key; enter
// keeps it, esc clears it.
func (m *model) scopeFindKey(k tea.KeyMsg) {
	switch k.Type {
	case tea.KeyEnter:
		m.scopeTyping = false
	case tea.KeyEsc:
		m.scopeTyping = false
		m.findScope("")
	case tea.KeyBackspace:
		if r := []rune(m.o.scopeFind); len(r) > 0 {
			m.findScope(string(r[:len(r)-1]))
		}
	case tea.KeyRunes, tea.KeySpace:
		m.findScope(m.o.scopeFind + string(k.Runes))
	}
}

// filterKey edits the filter while it is typed.
func (m *model) filterKey(k tea.KeyMsg) {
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
	m.followFilter()
}

// detailModeKey handles a key while a ticket is open.
func (m *model) detailModeKey(key string) tea.Cmd {
	if cmd, ok := m.actionKey(key); ok {
		return cmd
	}
	switch {
	case key == "enter" && m.detailSel >= 0 && m.detailSel < len(m.related()): // into the related ticket
		m.show(m.related()[m.detailSel].id)
	case isBack(key) || key == "enter":
		m.back()
	case key == "j" || key == "down": // as on Insights: the items, the related tickets
		m.detailHead = false
		m.relatedStep(1)
	case key == "k" || key == "up":
		m.detailHead = false
		m.relatedStep(-1)
	case key == "tab" || key == "l" || key == "right" || key == "]": // the boxes, its sections
		m.sectionStep(1)
	case key == "shift+tab" || key == "h" || key == "left" || key == "[":
		m.sectionStep(-1)
	case len(key) == 1 && key[0] >= '1' && key[0] <= '9':
		m.sectionJump(int(key[0] - '1'))
	case key == "?":
		m.help = true
	default:
		m.detailHead = false
		m.detailKey(key)
	}
	return nil
}

// insightsKey handles a key on the insights screen. Its boxes and their items take the keys
// of the board's panels and rows: tab, ←/→, [/] and 1..9 move between boxes, j/k and the
// page keys between items, enter opens; i and the back keys go back to the board.
func (m *model) insightsKey(key string) tea.Cmd {
	if key == "i" || isBack(key) {
		m.insights = false
		return nil
	}
	switch key {
	case "A":
		m.toggleAll()
	case "s":
		return m.syncNow(true)
	case "r":
		m.reload()
	case "?":
		m.help = true
	case "/": // the filter is the board's: it shows what it finds there
		m.insights, m.filtering = false, true
	case "tab", "l", "right", "]":
		m.insightsBox(1)
	case "shift+tab", "h", "left", "[":
		m.insightsBox(-1)
	case "j", "down":
		m.insightsStep(1)
	case "k", "up":
		m.insightsStep(-1)
	case "enter":
		if m.insSel >= 0 && m.insSel < len(m.insAll) && m.insAll[m.insSel].act != "" {
			m.insightsAct(m.insAll[m.insSel].act)
		}
	default:
		if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
			m.insightsJump(int(key[0] - '0'))
			return nil
		}
		before := m.insOff
		if scrollKey(&m.insOff, key, max(1, m.h-4)) {
			switch key {
			case "g", "home": // the top and its first stop, as g selects the first row
				m.insSel = -1
				m.insightsStep(1)
			case "G", "end": // the bottom and its last stop
				m.insSel = len(m.insAll) - 1
			default:
				m.insFollow(m.insOff >= before)
			}
		}
	}
	return nil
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
	if last == lastQuit && (m.filter != "" || m.focus == "scopes" && m.o.scopeFind != "") {
		last = lastBack // q would clear the search first: the button says so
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

// boardKey handles a key on the board of panels.
func (m *model) boardKey(key string) tea.Cmd {
	ps, order := m.screen()
	cur := m.focusIndex(ps, order)
	p := ps[order[cur]]
	if i := m.sel[p.key]; key == "b" && p.key == "scopes" { // elsewhere b pages up
		if i < len(p.rows) && p.rows[i].bind != nil {
			if m.bindScope(*p.rows[i].bind) { // a failure stays in the panel, with the error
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
		case m.filter != "":
		case m.focus == "more":
			m.focus = "ready"
		case !m.hasTab(m.focus):
			m.focus = "more"
		}
		m.filter = ""
		m.followFilter()
		return nil
	}
	switch key {
	case "i":
		m.insights, m.insOff, m.insSel = true, 0, -1
	case "A":
		m.toggleAll()
	case "c":
		m.o.closed = !m.o.closed
		m.reload()
		if m.o.closed {
			m.focus = "closed"
		} else if m.focus == "closed" {
			m.focus = "active"
		}
	case "S":
		m.focus = "scopes"
	case "+", "-", "*":
		m.fold(p, key)
	case "?":
		m.help = true
	case "/":
		if m.focus == "scopes" { // in the scopes panel: find a scope by its name
			m.scopeTyping = true
			return nil
		}
		m.filtering = true
	case "m":
		if m.tabbed() {
			m.focus = "more"
		}
	case "v":
		m.layout = (m.layout + 1) % 3
	case "r":
		m.reload()
	case "s":
		return m.syncNow(true)
	case "tab", "l", "right", "]":
		m.focus = ps[order[(cur+1)%len(order)]].key
	case "shift+tab", "h", "left", "[":
		m.focus = ps[order[(cur+len(order)-1)%len(order)]].key
	case "enter":
		if i := m.sel[p.key]; i < len(p.rows) {
			m.open(p.rows[i])
		}
	default:
		if m.crossKey(ps, order, cur, key) {
			return nil
		}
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

// The help pages: one per screen, with the keys that work there.
const (
	helpBoard = `gtix monitor · board

Move
  tab ⇧tab ← → [ ]  panel
  1..9              panel N
  j k ↑ ↓           row; past the ends: the
                    next / previous panel
  d u  f b  g G     half page, page, top / end
  enter, tap        open
  + - *             children: show, hide, all
  swipe, wheel      scroll
  esc ⌫ q           back, clear the search;
                    twice on the board: quit

View
  /  search         i  Insights
  S  scopes         A  scope / all scopes
  c  closed tickets v  layout
  m  More (tabs)    s  sync   r  reload

In Scopes (S)
  enter, tap        view it (this session)
  b                 default for this branch
  /                 find a scope by name

Selected ticket
  a  approve        x  reject
  R  to review      C  close
  O  reopen         e  edit
  n  new            y  copy id
  Y  copy markdown`

	helpInsights = `gtix monitor · Insights

Move
  tab ⇧tab ← → [ ]  box
  1..9              box N
  j k ↑ ↓           item
  d u  f b  g G     half page, page, top / end
  swipe, wheel      scroll
  esc ⌫ q, i        back to the board

Items
  enter, tap        open a ticket, or filter
                    the board by a person,
                    type or label
  /                 search the board

View
  A  scope / all scopes
  s  sync           r  reload`

	helpTicket = `gtix monitor · ticket

Move
  tab ⇧tab ← → [ ]  section
  1..9              section N
  j k ↑ ↓           related ticket (parent,
                    dependencies, children);
                    past them a line
  d u  f b  g G     half page, page, top / end
  swipe, wheel      scroll
  enter, tap        open it
  esc ⌫ q           back (up the tree)

This ticket
  a  approve        x  reject
  R  to review      C  close
  O  reopen         e  edit
  n  new (under it, if an epic)
  y  copy id        Y  copy markdown`
)

// helpPage is the help of the screen under it.
func (m *model) helpPage() string {
	page := helpBoard
	switch {
	case m.detail != "":
		page = helpTicket
	case m.insights:
		page = helpInsights
	}
	return strings.Replace(page, "gtix monitor", strings.TrimSpace("gtix monitor "+m.o.Version), 1)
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

// rect is where a panel was drawn, for mouse hit testing.
type rect struct {
	key        string
	x, y, w, h int
}

// button is a clickable label: a footer button acts like a key press, a tab focuses its panel.
type button struct {
	x0, x1, y int
	key       tea.KeyMsg
	focus     string       // a tab's panel; "" for a key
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
	return footButton{label: "✕ " + m.filter, do: func(m *model) { m.filter = ""; m.followFilter() }}
}

// trunc cuts s to w columns, ending in "…" when it cut; styles are kept.
func trunc(s string, w int) string { return ansi.Truncate(s, w, "…") }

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
func (m *model) tabBar(y int, labels, panels []string, active int) string {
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
		m.buttons = append(m.buttons, bt)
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
	if m.filtering {
		return typing(sTitle.Render("filter: "), m.filter, "  enter apply · esc clear", m.w)
	}
	if m.scopeTyping {
		return m.scopeFindLine()
	}
	if m.ask != nil {
		return trunc(m.askLine(), m.w)
	}
	bs := m.screenButtons(false, "i insights", lastQuit)
	tail := m.tail(navHint("panel", "row") + " · enter/tap: open · a approve x reject C close (? all keys)")
	if m.filter != "" {
		bs = append([]footButton{m.filterChip()}, bs...)
	}
	if m.err != nil {
		tail = m.err.Error()
	}
	return m.buttonBar(y, bs, tail)
}

// mouse handles taps and wheel events. A tap opens what it hits (a ticket, a menu entry, a
// related ticket in the detail view, a button). The wheel, and a swipe on touch terminals,
// scrolls the content under the pointer, keeping the selection inside the visible part.
func (m *model) mouse(e tea.MouseMsg) tea.Cmd {
	if e.Action != tea.MouseActionPress {
		return nil
	}
	armed := m.quitAt // a tap or swipe cancels a first back on the board, but for the q button
	defer func() {
		if m.quitAt.Equal(armed) {
			m.quitAt = time.Time{}
		}
	}()
	wheel := 0
	switch e.Button {
	case tea.MouseButtonWheelUp:
		wheel = -1
	case tea.MouseButtonWheelDown:
		wheel = 1
	case tea.MouseButtonLeft:
		m.scopeTyping = false // a tap ends typing a scope search (it stays, as after enter); a swipe scrolls its results
	default:
		return nil
	}
	if m.o.InvertScroll {
		wheel = -wheel
	}
	if m.pop != nil {
		if wheel == 0 {
			m.pop = nil
		}
		return nil
	}
	if m.help {
		m.help = false
		return nil
	}
	if wheel == 0 {
		for _, b := range m.buttons {
			if e.Y == b.y && e.X >= b.x0 && e.X < b.x1 {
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
	}
	switch {
	case m.insights && m.detail == "":
		m.insightsMouse(e, wheel)
	case m.detail != "":
		m.detailMouse(e, wheel)
	case m.tabbed() && m.rects == nil: // one panel at a time; stacked panels have rectangles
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
	m.insOff = max(0, m.insOff+wheelLines*wheel)
	m.insFollow(wheel > 0)
}

// detailMouse scrolls an open ticket, or opens the related ticket a tap hits.
func (m *model) detailMouse(e tea.MouseMsg, wheel int) {
	if wheel != 0 {
		m.detailOff, m.detailHead, m.detailSecOff = max(0, m.detailOff+wheelLines*wheel), false, -1 // scrolled: tab goes on from the top
		return
	}
	for _, l := range m.links {
		if e.Y == l.line { // selected, as with j and k, so that back returns to it
			if i := slices.IndexFunc(m.related(), func(r link) bool { return r.line == l.line+m.detailOff }); i >= 0 {
				m.detailSel, m.detailAt, m.detailLine = i, l.id, l.line+m.detailOff
			}
			m.show(l.id)
			return
		}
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
	for _, h := range m.hits {
		if e.Y >= h.y0 && e.Y < h.y1 && h.idx < len(p.rows) {
			m.sel[p.key] = h.idx // cards are the More menu's entries only: no tree to fold
			if !h.more {
				m.open(p.rows[h.idx])
			}
			return
		}
	}
}

// panelMouse focuses the panel under the pointer and scrolls it, or opens the row a tap hits.
func (m *model) panelMouse(e tea.MouseMsg, wheel int) {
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
			return
		}
		if wheel != 0 {
			m.scroll(*p, wheel*wheelRows)
			return
		}
		line := e.Y - r.y - 2 // below the border and the title
		if idx := m.off[r.key] + line; line >= 0 && line < r.h-boxChrome && idx < len(p.rows) {
			if body := r.h - boxChrome; line == body-1 && body > 1 && idx < len(p.rows)-1 { // the "+N more" line scrolls
				m.scroll(*p, body-1)
				return
			}
			m.sel[r.key] = idx
			if p.rows[idx].onMark(e.X - r.x - 1) { // the marker, inside the border: fold, not open
				m.fold(*p, "±")
				return
			}
			m.open(p.rows[idx])
		}
		return
	}
}

// box renders a panel, keeping its cursor visible.
func (m *model) box(p panel, w, h int) string {
	focused := p.key == m.focus
	sel := min(m.sel[p.key], max(0, len(p.rows)-1))
	m.sel[p.key] = sel // fewer rows since (a reload): the cursor is on the last, for the keys too
	visible := max(h-boxChrome, 1)
	span := visible
	if len(p.rows) > visible && visible > 1 {
		span = visible - 1 // the last line says how much is hidden (one line: the row itself)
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
	return numbered(box(p, w, h, sel, off, focused), m.nums[p.key])
}

// numbers notes the digit that focuses each panel of the screen: 1..9 in the focus order.
func (m *model) numbers(ps []panel, order []int) {
	m.nums = map[string]int{}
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
