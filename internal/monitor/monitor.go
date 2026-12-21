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

// Options configure the monitor.
type Options struct {
	Interval  time.Duration // reload period
	SyncEvery time.Duration // 0: sync only on demand
	Stale     time.Duration // in_progress without activity for longer is warned
	// InvertScroll flips the wheel direction, for terminals whose swipe sends the opposite.
	InvertScroll bool
	// Scope returns the scope worked in and how it was chosen, on every reload, so switching
	// branches switches the scope; nil means no scope. All shows every ticket ("A" toggles).
	Scope func() (name, how string)
	All   bool
	// Act runs a gtix command (approve, reject, review, close, reopen, with its arguments)
	// and returns its output; Edit gives the command that edits a ticket in $EDITOR. Without
	// them the monitor only shows.
	Act func(args ...string) (string, error)
	// Version is the program's version, shown on the help page: a monitor left running
	// across an upgrade says which build it is.
	Version string
	Edit    func(id string) *exec.Cmd

	closed bool    // the recently closed panel is shown ("c")
	pick   *string // scope chosen in the scopes panel for this session; nil follows the branch
}

func load(s *store.Store, l *store.Loader, o Options, prev *data) (*data, error) {
	sn, err := l.Load()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	last := sn.LastActivity()
	v, how := ticket.View{All: o.All}, ""
	var bound map[string][]string
	if o.Scope != nil {
		v.Scope, how = o.Scope()
		bound = coderepo.ScopeBranches()
	}
	branchScope := v.Scope
	if o.pick != nil {
		v.Scope, how = *o.pick, "picked"
	}
	full := ticket.Analyze(sn.Tickets, last, o.Stale, now)
	d := &data{showClosed: o.closed, s: s, sn: sn, full: full, a: full.In(v), how: how, branchScope: branchScope, bound: bound,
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
	switch {
	case focus == "insights":
		m.focus, m.insights = "", true
	case d.a.ByID[focus] != nil:
		m.focus, m.detail = "", focus
	}
	return m.View(), nil
}

func newModel(s *store.Store, o Options) *model {
	return &model{s: s, l: &store.Loader{S: s}, o: o, insSel: -1, sel: map[string]int{}, off: map[string]int{}, span: map[string]int{}}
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

	focus      string         // key of the focused panel
	sel, off   map[string]int // cursor and scroll per panel key
	filter     string
	filtering  bool
	help       bool
	syncing    bool
	syncErr    string // the error of the last sync, if it failed
	quitWarned bool   // q said once that changes are not committed yet
	err        error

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
	stack      []opened       // tickets opened before the current one, for back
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

// followFilter shows the search results while there is a filter, and leaves them when it
// is cleared.
func (m *model) followFilter() {
	switch {
	case m.filter != "":
		m.focus = "found"
	case m.focus == "found":
		m.focus = "ready"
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
		if slices.Contains(tabbedKeys, p.key) {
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
	var order []int
	for _, k := range append(append([]string{}, tabbedKeys...), "more", "closed", "scopes", "boundary", "blocked", "critical", "epics", "activity", "warnings") {
		for i, p := range ps {
			if p.key == k {
				order = append(order, i)
			}
		}
	}
	return ps, order
}

var hints = map[string]string{
	"scopes":   "every feature: progress, switch the view, bind the branch",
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
		r.do(m)
	case r.open == "insights":
		m.insights, m.insOff, m.insSel = true, 0, -1
	case r.open == "all":
		m.toggleAll()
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
			lines[i] = trunc(l, max(min(m.w-4, 76)-4, 20))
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
func (m *model) bindScope(name string) {
	branch := coderepo.Branch()
	if branch == "" || branch == "HEAD" {
		m.flash(sBad.Render("not on a branch: nothing to bind"))
		return
	}
	if err := coderepo.BindScope(branch, name); err != nil {
		m.flash(sBad.Render(firstLine(err.Error())))
		return
	}
	m.flash(sOK.Render("⎇ " + branch + " → ◇" + ticket.ScopeTitle(name)))
	m.pickScope(nil)
}

func (m *model) flash(s string) { m.note, m.noteAt = s, time.Now() }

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
	w := min(m.w-4, 76)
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
	if m.note != "" && time.Since(m.noteAt) < 6*time.Second {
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
			m.d.syncedAt, m.d.syncMsg = time.Now(), ""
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
	if m.pop != nil && key != "ctrl+c" {
		m.pop = nil
		return nil
	}
	switch { // the modes, innermost first
	case m.filtering:
		m.filterKey(k)
		return nil
	case key == "ctrl+c":
		return tea.Quit
	case m.ask != nil:
		return m.askKey(k)
	case m.help:
		m.help = false
		return nil
	case m.detail != "":
		return m.detailModeKey(key)
	case m.insights:
		return m.insightsKey(key)
	}
	return m.boardKey(key)
}

// focusPanel shows panel, leaving help, detail and filter: a tap on its tab.
func (m *model) focusPanel(panel string) {
	m.help, m.detail, m.filtering, m.stack = false, "", false, nil
	m.focus = panel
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
	case key == "q" || key == "esc" || key == "backspace" || key == "enter":
		m.back()
	default:
		m.detailKey(key)
	}
	return nil
}

// insightsKey handles a key on the insights screen. Its boxes and their items take the keys
// of the board's panels and rows: tab, ←/→, [/] and 1..9 move between boxes, j/k and the
// page keys between items, enter opens; esc and q go back to the board.
func (m *model) insightsKey(key string) tea.Cmd {
	switch key {
	case "i", "esc", "q", "backspace":
		m.insights = false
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
// for the other screen's (i) and the last (quit, or back to the board); a phone gets the
// short set, with the other screen's button in the same place.
func screenButtons(compact bool, other, quit string) ([]string, []tea.KeyMsg) {
	if compact {
		return []string{"/ find", "s sync", other, "? help", quit},
			[]tea.KeyMsg{runeKey('/'), runeKey('s'), runeKey('i'), runeKey('?'), runeKey('q')}
	}
	return []string{other, "/ filter", "s sync", "r reload", "? help", quit},
		[]tea.KeyMsg{runeKey('i'), runeKey('/'), runeKey('s'), runeKey('r'), runeKey('?'), runeKey('q')}
}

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
			m.bindScope(*p.rows[i].bind)
		}
		return nil
	}
	if cmd, ok := m.actionKey(key); ok {
		return cmd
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
			m.focus = "ready"
		}
	case "S":
		m.focus = "scopes"
	case "q":
		if (m.d.sync.Pending > 0 || m.d.sync.Dirty) && !m.quitWarned { // once: the second q quits
			m.quitWarned = true
			n := "changes"
			if m.d.sync.Pending > 0 {
				n = fmt.Sprintf("%d change(s)", m.d.sync.Pending)
			}
			m.flash(sWarn.Render(n + " not committed yet: s commits them · q again quits (the next gtix command commits them)"))
			return nil
		}
		return tea.Quit
	case "?":
		m.help = true
	case "/":
		m.filtering = true
	case "esc":
		if m.filter == "" && m.tabbed() && !slices.Contains(tabbedKeys, m.focus) {
			m.focus = "more"
		}
		m.filter = ""
		m.followFilter()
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

const helpText = `gtix monitor

Moving around: the same on the board and on Insights (i switches between them)
  tab / shift+tab, ← / → (h / l), [ / ]   next / previous panel (on Insights: box)
  1..9                                    jump to panel (box) N
  j / k, ↑ / ↓                            one row (item) down / up
  ctrl+d / ctrl+u (d / u)  half page      pgdn / pgup, f / b, space   page
  g / G                    first / last   enter                       open
  esc                      one step back: clear the filter, leave Insights or the ticket
  q                        quit; on Insights and in a ticket: back
  /                        search: a Found panel lists every match (any status or
                           scope) first; the other panels are filtered too   esc  clear
                           words: text, @person, #label, type:bug, p1 (all must match)
  s                        sync with origin now      r         reload now
  v                        layout: auto / tabs / dashboard   m   "More" menu (tabs)
  i                        Insights: burn-down, throughput, forecast Gantt, flow, cycle time;
                           enter or tap on a ticket there opens it, on a person, type or
                           label shows the board filtered; / filters the board
  A                        scope / all scopes (in a scope; also in the More menu)
  c                        show / hide the recently closed tickets

Actions, on the selected row or the open ticket (also buttons in the ticket view);
they commit locally, like the commands, and reach origin with the next sync
  a  approve (in review)       x  reject (in review, asks why)    R  submit for review
  C  close (asks why)          O  reopen (closed)                 e  edit in $EDITOR
  n  new ticket (asks the title; under the selected epic), then e edits it
  y  copy the id               Y  copy the ticket as markdown (terminal clipboard)
  enter confirms, esc cancels
  S                        Scopes panel: enter views a scope (this session only), b binds
                           the current branch to it, the first row goes back to the branch's
  ?                        this help                 q         quit
  mouse / touch            tap a row, tab, menu entry or button to open it; swipe or
                           wheel scrolls; in a ticket, tap a related ticket to open
                           it and [◀ …] to go back; --invert-scroll flips swiping

Panels
  Ready          open, dependencies closed; first row is the next pick
                 (priority, raised to that of the work waiting on it; work of an
                 epic in progress; earlier milestone label (m1, x-m2); how many
                 tickets it unblocks; age). Put off ("later": deferred, optional,
                 later, *-later ...) and "parent closed" work comes last
  In progress    who works on what, on which branch, last activity
  In review      waiting for a reviewer other than the implementer
  Critical path  the longest chain of unresolved dependencies, first step first
  Blocked        tickets and the unresolved tickets they wait on
  Epics          progress of every open container ticket (all descendants)
  Activity       newest log entries across all tickets and clones
  Warnings       missing references, cycles, stale work, unreadable files
  Boundary       in a scope: tickets of other scopes we wait on, and those waiting on us
  Scopes         every scope: progress ○●◎✓, ready ▶ and blocked ⟵ tickets, dependencies
                 with the scope in view (⟵ we wait on it, ⟶ it waits on us), bound branches

Scopes: the header shows the scope of the branch (◇ name · shown of total). Tickets of
other scopes appear only as dependencies, dimmed and tagged ◇scope.

Small screens (under 110x30) show one panel at a time: tabs Now, Review, Next, and
More for the rest. Rows become cards with the title wrapped.

Underlined ids changed in the last two minutes. Press any key to close.`

func (m *model) View() string {
	v := m.screenView()
	if m.pop != nil && m.w > 0 {
		v = m.overlay(v)
	}
	return v
}

func (m *model) screenView() string {
	m.rects, m.buttons, m.hits = nil, nil, nil
	if m.w == 0 {
		return "loading…"
	}
	if m.help {
		return strings.Replace(helpText, "gtix monitor", strings.TrimSpace("gtix monitor "+m.o.Version), 1)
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

// button is a clickable label: a footer button acts like a key press, a tab focuses its panel.
type button struct {
	x0, x1, y int
	key       tea.KeyMsg
	focus     string // a tab's panel; "" for a key
}

// trunc cuts s to w columns, ending in "…" when it cut; styles are kept.
func trunc(s string, w int) string { return ansi.Truncate(s, w, "…") }

func runeKey(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

// buttonBar renders labels left to right on line y and records their click areas. The
// label at index active (if any) is drawn as the selected tab.
func (m *model) buttonBar(y int, labels []string, keys []tea.KeyMsg, tail string, active ...int) string {
	return m.bar(y, labels, tail, active, func(i int) button { return button{key: keys[i]} })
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
		b.WriteString(st.Render(text) + " ")
		bt := act(i)
		bt.x0, bt.x1, bt.y = x, x+w, y
		m.buttons = append(m.buttons, bt)
		x += w + 1
	}
	return trunc(b.String()+sDim.Render(tail), m.w)
}

func (m *model) footer(y int) string {
	if m.filtering {
		return sTitle.Render("filter: ") + m.filter + "█" + sDim.Render("  enter apply · esc clear")
	}
	if m.ask != nil {
		return trunc(m.askLine(), m.w)
	}
	labels, keys := screenButtons(false, "i insights", "q quit")
	tail := m.tail(navHint("panel", "row") + " · enter/tap: open · a approve x reject C close (? all keys)")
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
				if b.focus != "" {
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
		m.detailOff = max(0, m.detailOff+wheelLines*wheel)
		return
	}
	for _, l := range m.links {
		if e.Y == l.line {
			m.show(l.id)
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
			m.sel[p.key] = h.idx
			m.open(p.rows[h.idx])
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
		if idx := m.off[r.key] + line; line >= 0 && line < r.h-3 && idx < len(p.rows) {
			if line == r.h-4 && idx < len(p.rows)-1 { // the "+N more" line scrolls
				m.scroll(*p, r.h-4)
				return
			}
			m.sel[r.key] = idx
			m.open(p.rows[idx])
		}
		return
	}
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
