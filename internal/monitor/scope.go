package monitor

import (
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/ticket"
)

// Origin is the scope the monitor shows and where it comes from: How for the code, Text to
// show (the CLI's words, or an error).
type Origin struct {
	Name string
	How  coderepo.How
	Text string
}

// howPicked is a scope chosen in the Scopes panel for this session; howKept, the scope of the
// branch before, kept while the one checked out now has none.
const (
	howPicked coderepo.How = "picked"
	howKept   coderepo.How = "kept"
)

// keep is the scope to keep for the next load, given the one kept so far: the branch's scope
// when it has one (bound, inherited, GTIX_SCOPE), none when it is bound to none, else (unbound,
// detached, the kept one shown) what was kept.
func (d *data) keep(kept string) string {
	switch d.branchHow {
	case coderepo.HowBound, coderepo.HowInherited, coderepo.HowEnv:
		return d.branchScope
	case coderepo.HowNone, coderepo.HowNoGit:
		return ""
	}
	return kept
}

// unbound reports whether the branch has no scope bound, so the header suggests one. An
// error that says so counts too (GTIX_SCOPE set to a scope that is "not bound"), as before.
func (o Origin) unbound() bool {
	return o.How == coderepo.HowUnbound || o.How == "" && strings.Contains(o.Text, "not bound")
}

// viewAll shows every ticket this session, the scope kept for when one is chosen again.
func (m *model) viewAll() {
	if m.d.branchScope == "" { // the branch shows every ticket: follow it again
		if m.prefs.pick != nil || m.o.All {
			m.pickScope(nil)
		}
		m.cursorOnScope(allTickets)
		return
	}
	if !m.d.a.View.Active() {
		return // every ticket in view already
	}
	m.o.All = true
	m.resetLists(pScopes)
	m.reload()
	m.cursorOnScope(allTickets)
}

// viewKey is the scope key of the Scopes panel's row of the view: a scope, the unscoped
// tickets, or every ticket.
func (d *data) viewKey() string {
	if v := d.a.View; v.Active() {
		return v.Scope
	}
	return allTickets
}

// allTickets is the scope key of the Scopes panel's first row, every ticket: no scope name.
const allTickets = "*"

// resetLists moves every list but those kept back to the top: after the view changed (the
// scopes panel kept), after the filter changed (none). How many rows each showed stays.
func (m *model) resetLists(keep ...panelID) {
	for k, l := range m.board.lists {
		if !slices.Contains(keep, k) {
			l.sel, l.off = 0, 0
		}
	}
}

// backToBoard leaves a panel opened from the More menu, or the scopes panel after choosing a
// scope, for the board, focused on what is next; scope says to name the scope now in view,
// after what the reload of the new view said since before (a warning is not lost).
func (m *model) backToBoard(scope bool, before time.Time) {
	m.board.focus, m.board.zoom = pReady, "" // the whole board of what was chosen
	if scope {
		label := m.d.scopeLabel(true)
		if !m.d.a.View.Active() {
			label = "all tickets"
		}
		note := sDim.Render("now viewing ") + label + sDim.Render(" · S to switch")
		if m.chrome.note != "" && m.chrome.noteAt.After(before) {
			note = m.chrome.note + sDim.Render(" · ") + note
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
	m.prefs.pick, m.o.All = name, false
	m.resetLists(pScopes)
	m.reload()
	m.cursorOnScope(m.d.viewKey())
}

// cursorOnScope keeps the scopes panel's cursor on a scope when rows come and go above it;
// it reports whether the scope has a row.
func (m *model) cursorOnScope(key string) bool {
	if sc, ok := m.d.scopes(m.prefs.scopeFind); ok && key != "" {
		for i, r := range sc.rows {
			if r.scope == key {
				m.list(pScopes).sel = i
				return true
			}
		}
	}
	return false
}

// scopeOn is the scope key of the row under the Scopes panel's cursor, "" when there is none.
func (m *model) scopeOn() string {
	if m.d == nil {
		return ""
	}
	if sc, ok := m.d.scopes(m.prefs.scopeFind); ok && m.list(pScopes).sel < len(sc.rows) {
		return sc.rows[m.list(pScopes).sel].scope
	}
	return ""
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

// scopeFindLine is the footer while the scope search is typed.
func (m *model) scopeFindLine() string {
	return typing(sTitle.Render("find scope: "), m.prefs.scopeFind, "  enter ok · esc clear", m.w)
}

// findScope narrows the scopes panel to the scopes whose name contains text, from its top;
// cleared, the cursor stays on the scope it was on.
func (m *model) findScope(text string) {
	if text == m.prefs.scopeFind {
		return // nothing changes: the cursor stays
	}
	on := m.scopeOn()
	m.prefs.scopeFind = text
	m.list(pScopes).sel, m.list(pScopes).off = 0, 0
	if text == "" && !m.cursorOnScope(on) { // a finished scope found, hidden again: the view
		m.cursorOnScope(m.d.viewKey())
	}
}

// scopeFindKey edits the scope search while it is typed: the panel follows every key; enter
// keeps it, esc clears it.
func (m *model) scopeFindKey(k tea.KeyMsg) {
	switch k.Type {
	case tea.KeyEnter:
		m.board.scopeTyping = false
	case tea.KeyEsc:
		m.board.scopeTyping = false
		m.findScope("")
	default:
		if text, ok := editText(m.prefs.scopeFind, k); ok {
			m.findScope(text)
		}
	}
}
