package monitor

// intent is what a row, a tap or an Insights item does when chosen: m.perform carries it out.
type intent struct {
	kind  intentKind
	id    string  // doTicket: the ticket
	panel panelID // doPanel: the panel to focus
	text  string  // doFilter: the search; doPickScope: the scope
	bind  bool    // a Scopes row that b binds the branch to: text ("" for none)
}

type intentKind int

const (
	doNothing     intentKind = iota // a stop that opens nothing (a box's title)
	doTicket                        // open the ticket
	doPanel                         // focus the panel (the More menu)
	doInsights                      // the Insights screen (the More menu)
	doAllScopes                     // every ticket or the scope again, on the board (the More menu)
	doFilter                        // the board, searched (Insights)
	doPickScope                     // the Scopes panel: show the scope text
	doBranchScope                   // the Scopes panel: back to the branch's scope
	doAllTickets                    // the Scopes panel: every ticket, or the scope again
)

func openTicket(id string) intent    { return intent{kind: doTicket, id: id} }
func searchBoard(text string) intent { return intent{kind: doFilter, text: text} }
func focusOn(p panelID) intent       { return intent{kind: doPanel, panel: p} }
func pickScopeOf(name string) intent { return intent{kind: doPickScope, text: name, bind: true} }
func (it intent) none() bool         { return it.kind == doNothing }

// perform carries out an intent.
func (m *model) perform(it intent) {
	switch it.kind {
	case doTicket:
		m.show(it.id)
	case doPanel:
		m.board.focus = it.panel
	case doInsights:
		m.ins.on, m.ins.off, m.ins.sel = true, 0, -1
		m.board.filtering, m.board.scopeTyping = false, false // keys go to Insights
	case doAllScopes: // from the More menu: show the board in the new view
		before := m.chrome.noteAt
		m.toggleAll()
		m.backToBoard(true, before)
	case doFilter:
		m.ins.on, m.board.filter = false, it.text // the board, filtered, with what it found in front
		m.followFilter()
	case doPickScope, doBranchScope, doAllTickets:
		from, before := m.board.focus, m.chrome.noteAt
		switch it.kind {
		case doPickScope:
			name := it.text
			m.pickScope(&name)
		case doBranchScope:
			m.pickScope(nil)
		default:
			m.toggleAll()
		}
		if from == pScopes { // a scope chosen: show it
			m.findScope("") // the cursor stays on the scope chosen
			m.backToBoard(true, before)
		}
	}
}

// foldOp is what + - * and a tap on a row's ▸/▾ do to its children.
type foldOp int

const (
	foldOpen   foldOp = iota // +
	foldClose                // -
	foldAll                  // *: every row of the panel, or none
	foldToggle               // a tap on the marker: open or close, the other way
)
