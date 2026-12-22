package monitor

import (
	"fmt"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gtix.dev/internal/digest"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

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
	if !m.b.Place().Git || m.sync.running {
		return nil
	}
	m.sync.running = true
	m.sync.shown.msg = sDim.Render("syncing…")
	if !m.d.sync.Remote { // nothing to exchange: s still commits what the actions left
		m.sync.shown.msg = sDim.Render("committing…")
		return func() tea.Msg {
			n, err := m.b.Commit()
			return syncDoneMsg{committed: n, local: true, err: err, asked: asked}
		}
	}
	return func() tea.Msg {
		res, err := m.b.Sync()
		return syncDoneMsg{res: res, err: err, asked: asked}
	}
}

// newsMax caps what the monitor keeps of the syncs since the last s.
const newsMax = 100

// addNews keeps what a sync brought until the user presses s.
func (m *model) addNews(res store.SyncResult) {
	keep := func(l []digest.Change) []digest.Change { return l[max(len(l)-newsMax, 0):] }
	m.sync.news = keep(append(m.sync.news, res.ForMe()...))
	m.sync.newsAll = keep(append(m.sync.newsAll, res.Others()...))
}

// showNews opens a popup with what the syncs since the last s brought for the user, and
// forgets it; without anything for the user it shows nothing (the header has the summary).
func (m *model) showNews() {
	if len(m.sync.news) > 0 {
		var v ticket.View
		if m.d != nil && m.d.a != nil {
			v = m.d.a.View
		}
		// what is for the user, one line each so the popup fits a small screen; the rest is
		// counted only, the panels show it
		lines := digest.Lines(digest.InViewFirst(m.sync.news, v), nil, 8)[1:]
		for i, l := range lines {
			lines[i] = trunc(l, max(min(m.w-4, popupMaxW)-4, 20))
		}
		if n := len(m.sync.newsAll); n > 0 {
			lines = append(lines, "", sDim.Render(fmt.Sprintf("and %d other change(s), not for you", n)))
		}
		m.popup(sOK, fmt.Sprintf("for you, from the sync (%d)", len(m.sync.news)), lines)
	}
	m.sync.news, m.sync.newsAll = nil, nil
}

// synced is what the header says of the syncs: when the last one succeeded (zero: none, or
// no remote), and a note (syncing…, what it brought, why it failed).
type synced struct {
	at  time.Time
	msg string
}
