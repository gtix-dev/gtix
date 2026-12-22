package monitor

import "slices"

// panelID names a panel of the board: its focus, its cursor and scroll, its tab.
type panelID string

// The panels. "more" is the small board's menu of the panels without a tab.
const (
	pFound    panelID = "found"
	pActive   panelID = "active"
	pReview   panelID = "review"
	pReady    panelID = "ready"
	pClosed   panelID = "closed"
	pScopes   panelID = "scopes"
	pBoundary panelID = "boundary"
	pCritical panelID = "critical"
	pBlocked  panelID = "blocked"
	pEpics    panelID = "epics"
	pWarnings panelID = "warnings"
	pActivity panelID = "activity"
	pMore     panelID = "more"
)

// panelSpec is what a panel is, apart from its rows: the name its tab gets on a screen wide
// enough, the hint the More menu shows under it, and whether its rows are tickets that
// open into trees (+ - *), or a flat list.
type panelSpec struct {
	long string
	hint string
	flat bool
}

// panelSpecs is the registry of the panels; the orders below say where each goes.
var panelSpecs = map[panelID]panelSpec{
	pActive:   {long: "In progress"},
	pReview:   {long: "In review"},
	pReady:    {long: "Ready · next"},
	pFound:    {},
	pClosed:   {hint: "recently closed tickets, newest first (c hides)"},
	pScopes:   {hint: "every feature: progress, switch the view, the branch's default", flat: true},
	pBoundary: {hint: "dependencies between this scope and others"},
	pCritical: {hint: "longest dependency chain, and what unblocks most"},
	pBlocked:  {hint: "tickets waiting on unresolved dependencies"},
	pEpics:    {hint: "progress of open epics and parent tickets"},
	pWarnings: {hint: "missing references, cycles, stale work", flat: true},
	pActivity: {hint: "newest log entries from every clone", flat: true},
}

// The orders of the panels: one order, the digits', on every screen; each layout takes it
// in its own form.
var (
	// tabbedKeys are the panels the small board stacks and always gives a tab: the primary
	// ones, Now, Review, Next (first on every screen: 1, 2, 3), then the search results
	// while searching. The rest share "More".
	tabbedKeys = []panelID{pActive, pReview, pReady, pFound}
	// secondaryTabs are the panels after those in the small board's tab bar, as many as fit;
	// the rest are in the More menu, in this order too: the digits' order.
	secondaryTabs = []panelID{pClosed, pEpics, pBlocked, pCritical, pScopes, pBoundary, pWarnings, pActivity}
	// The dashboard: two columns and Activity below when wide, filled top down and left to
	// right in the digits' order; one column in that order when narrower.
	wideCols    = [][]panelID{{pActive, pReview, pReady, pFound, pClosed}, {pEpics, pBlocked, pCritical, pScopes, pBoundary, pWarnings}}
	wideBottom  = []panelID{pActivity}
	narrowOrder = []panelID{pActive, pReview, pReady, pFound, pClosed, pEpics, pBlocked, pCritical, pScopes, pBoundary, pWarnings, pActivity}
	// digitPanels are the panels the digits 1..9 focus: the same on every screen and at
	// every width; a digit whose panel the screen does not show does nothing. Found, Closed,
	// Boundary and the More menu have none.
	digitPanels = [9]panelID{pActive, pReview, pReady, pEpics, pBlocked, pCritical, pScopes, pWarnings, pActivity}
)

// panelList is the panels of a screen, each key at most once.
type panelList []panel

// index is the place of the panel k, or -1.
func (ps panelList) index(k panelID) int {
	return slices.IndexFunc(ps, func(q panel) bool { return q.key == k })
}

// has says the panel k is there.
func (ps panelList) has(k panelID) bool { return ps.index(k) >= 0 }
