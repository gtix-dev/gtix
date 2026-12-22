package monitor

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gtix.dev/internal/store"
)

type opened struct {
	id   string
	off  int
	sel  int    // the related ticket selected in it (-1: none)
	at   string // its id, to find it again when the ticket's links changed
	line int    // the line it was drawn on, to follow it when a reload moved it
}

// back closes the open ticket, returning to the previous one if there is one.
func (m *model) back() {
	m.ticket.id, m.ticket.sel, m.ticket.sec, m.ticket.head, m.ticket.secOff = "", -1, 0, false, -1
	if n := len(m.ticket.stack); n > 0 { // the ticket we came from, with what was selected in it
		o := m.ticket.stack[n-1]
		m.ticket.id, m.ticket.off, m.ticket.sel, m.ticket.at, m.ticket.line = o.id, o.off, o.sel, o.at, o.line
		m.ticket.back = true // its selection is shown again, even if the screen shrank meanwhile
		m.ticket.stack = m.ticket.stack[:n-1]
	}
}

// followFilter shows the search results while there is a filter, and leaves them when it
// is cleared.
func (m *model) followFilter() {
	switch {
	case m.board.filter != "":
		m.board.focus = pFound
	case m.board.focus == pFound:
		m.board.focus = pActive // the first panel, as when the monitor starts
	}
}

// show opens a ticket; from an open ticket it remembers where to go back to. Typing a filter
// or a scope search ends, as with enter (the text stays): keys go to the ticket, however it
// was opened.
func (m *model) show(id string) {
	m.board.filtering, m.board.scopeTyping = false, false
	if m.ticket.id != "" && m.ticket.id != id {
		m.ticket.stack = append(m.ticket.stack, opened{m.ticket.id, m.ticket.off, m.ticket.sel, m.ticket.at, m.ticket.line})
	}
	m.ticket.id, m.ticket.off, m.ticket.sel, m.ticket.sec, m.ticket.head, m.ticket.secOff = id, 0, -1, 0, false, -1
}

// open acts on a row: a menu entry opens its panel, a ticket row opens the ticket.
func (m *model) open(r row) {
	it := r.act
	if it.none() && r.id != "" && m.d.a.ByID[r.id] != nil {
		it = openTicket(r.id)
	}
	m.perform(it)
}

func (m *model) flash(s string) { m.chrome.note, m.chrome.noteAt = s, m.o.now() }

func (m *model) reload() {
	if m.o.Newer != nil && m.chrome.upState == upIdle && m.o.now().Sub(m.chrome.newerAt) >= time.Minute { // the update check's cache
		if v := m.o.Newer(); v != "" { // a release found newer stays so (U U may have found it)
			m.chrome.newer = v
		}
		m.chrome.newerAt = m.o.now()
	}
	if ns := m.notes.take(); len(ns) > 0 {
		m.flash(sWarn.Render(strings.Join(ns, " · ")))
	}
	on := m.scopeOn() // the Scopes cursor stays on its scope as rows come and go
	d, err := load(m.b, m.o, m.prefs)
	m.err = err
	if err == nil {
		m.d = d
		m.prefs.kept = d.keep(m.prefs.kept)
		if on != "" && !m.cursorOnScope(on) {
			m.cursorOnScope(m.d.viewKey())
		}
	}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	from := m.board.focus
	mm, cmd := m.update(msg)
	// where back from the More menu returns: the last panel focused on a tab, if it still has
	// one then (else Next). The panel left counts too: a frame may have set the focus (at the
	// start, after the dashboard layout), not a message. On the dashboard, the panel focused.
	if to := m.board.focus; to != from && m.d != nil {
		if !m.tabbed() {
			m.board.moreFrom = to
		} else {
			tabs := m.tabLayout(m.d.panels(m.board.filter, m.prefs)).keys
			for _, k := range []panelID{from, to} {
				if slices.Contains(tabs, k) {
					m.board.moreFrom = k
				}
			}
		}
		if to == pScopes { // the Scopes panel opens on the view (if a scope search kept shows it)
			m.cursorOnScope(m.d.viewKey())
		}
	}
	return mm, cmd
}

func (m *model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case tickMsg:
		m.reload()
		return m, tick(m.o.Interval)
	case syncTickMsg:
		if int(msg) != m.sync.gen { // a timer from before a later sync: the newer one is running
			return m, nil
		}
		return m, m.syncNow(false)
	case syncDoneMsg:
		m.sync.running = false
		m.reload()
		if msg.err != nil {
			m.addNews(msg.res) // a push that failed after pulling: what came in is kept
			m.sync.shown.msg = sBad.Render("sync failed: " + firstLine(msg.err.Error()))
			if text := msg.err.Error(); msg.asked || text != m.sync.err {
				lines := strings.Split(text, "\n")
				if store.NeedsYou(msg.err) {
					lines = append(lines, "", "The monitor cannot ask for a passphrase or a password: unlock the key (ssh-add), or run `gtix sync` in a terminal.")
				}
				m.popup(sBad, "sync failed", lines)
			}
			m.sync.err = msg.err.Error()
		} else {
			m.sync.err = ""
			m.sync.shown.at, m.sync.shown.msg = m.o.now(), ""
			switch {
			case msg.local && msg.committed > 0:
				m.sync.shown.at = time.Time{}
				m.flash(sOK.Render(fmt.Sprintf("committed %d change(s) · no remote to push to", msg.committed)))
			case msg.local:
				m.sync.shown.at = time.Time{}
				if msg.asked {
					m.flash(sDim.Render("nothing to commit · no remote to push to"))
				}
			case msg.res.Pulled+msg.res.Pushed > 0 || len(msg.res.Resolved) > 0:
				m.sync.shown.msg = sOK.Render(msg.res.String())
				m.addNews(msg.res)
			}
			// what came in for the user opens a popup after s; a periodic sync must not cover
			// the screen, so its news waits in the header for the next s
			if msg.asked {
				m.showNews()
			} else if n := len(m.sync.news); n > 0 {
				m.sync.shown.msg = sOK.Render(fmt.Sprintf("%d for you, s lists them", n))
				if msg.res.Pulled+msg.res.Pushed > 0 {
					m.sync.shown.msg = sOK.Render(msg.res.String()+" · ") + m.sync.shown.msg
				}
			}
		}
		if m.o.SyncEvery > 0 { // every sync, also one s started, restarts the one timer
			m.sync.gen++
			gen := m.sync.gen
			return m, tea.Tick(m.o.SyncEvery, func(time.Time) tea.Msg { return syncTickMsg(gen) })
		}
	case upgradeDoneMsg:
		m.upgraded(msg)
	case checkDoneMsg:
		m.checked(msg)
	case actDoneMsg:
		m.done(msg)
	case copyDoneMsg:
		m.copied(msg)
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
	armed, upAt := m.quitting(), m.chrome.upAt
	m.chrome.quitAt, m.chrome.upAt = time.Time{}, time.Time{} // any other key cancels a first q or U
	if key == "ctrl+c" {                                      // at once, whatever is open or typed
		return tea.Quit
	}
	if m.chrome.pop != nil {
		m.chrome.pop = nil
		return nil
	}
	switch m.prompt(searchFirst) { // what is typed, then help, then the screen
	case promptFilter:
		m.filterKey(k)
		return nil
	case promptScope:
		m.scopeFindKey(k)
		return nil
	case promptAsk:
		return m.askKey(k)
	}
	if m.chrome.help {
		m.chrome.help = false
		return nil
	}
	if key == "U" && (m.mode() == modeBoard || m.mode() == modeInsights) { // updates; the ⬆ button
		if m.chrome.newer == "" {
			return m.checkKey(upAt)
		}
		return m.upgradeKey(upAt)
	}
	switch m.mode() {
	case modeTicket:
		return m.detailModeKey(key)
	case modeInsights:
		return m.insightsKey(key)
	case modeSettings:
		return m.settingsKey(key)
	}
	switch {
	case isBack(key) && m.board.focus == pScopes && m.prefs.scopeFind != "": // back: the scope search first
		m.findScope("")
		return nil
	case isBack(key) && m.zoomed(): // then back to the board from a zoomed panel
		m.board.zoom = ""
		return nil
	case isBack(key) && m.board.filter == "" && m.hasTab(m.board.focus): // on the board itself
		return m.quitKey(armed) // nothing left to go back from: twice quits
	}
	was, zoom := m.zoomed(), m.board.zoom
	cmd := m.boardKey(key)
	if was && m.board.zoom == zoom { // digits, tab, j/k past the end: the next panel zoomed too
		m.board.zoom = m.board.focus
	}
	if m.board.zoom != "" && !m.zoomed() { // a panel that is alone anyway: no zoom left behind
		m.board.zoom = ""
	}
	return cmd
}

// quitWindow is how long a first back on the board waits for the second: as long as its
// note shows.
const quitWindow = noteTTL

// quitting says a first back on the board waits for the second.
func (m *model) quitting() bool {
	return !m.chrome.quitAt.IsZero() && m.o.now().Sub(m.chrome.quitAt) < quitWindow
}

// quitKey handles a back key on the board, where there is nothing to go back from: the
// second in a row quits; the first says so, with a warning when changes are not committed.
func (m *model) quitKey(armed bool) tea.Cmd {
	if m.chrome.upState == upRunning { // not in the middle of replacing gtix (ctrl+c still quits)
		m.flash(sWarn.Render("upgrading gtix: quit when it is done"))
		return nil
	}
	if armed {
		return tea.Quit
	}
	m.chrome.quitAt = m.o.now()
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
func (m *model) focusPanel(panel panelID) {
	m.chrome.help, m.ticket.id, m.board.filtering, m.ticket.stack = false, "", false, nil
	m.board.focus = panel
}
