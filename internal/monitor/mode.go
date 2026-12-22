package monitor

// mode is the screen shown under any help page or popup: an open ticket comes before
// Insights (a ticket opened from Insights goes back to it), Insights before the board.
type mode int

const (
	modeBoard mode = iota
	modeTicket
	modeInsights
	modeSettings
)

func (m *model) mode() mode {
	switch {
	case m.ticket.id != "":
		return modeTicket
	case m.set.on:
		return modeSettings
	case m.ins.on:
		return modeInsights
	}
	return modeBoard
}

// prompt is a text being typed in the footer, which takes the keys before any screen.
type prompt int

const (
	promptNone   prompt = iota
	promptFilter        // the board's search (/)
	promptScope         // the scope search (/ in Scopes)
	promptAsk           // an action's reason, a new ticket's title
)

// Only one is typed at a time in practice; where two could be on, the callers differ, so each
// passes its order: the keys and the dashboard's footer type into the search first, the
// small board's footer shows an action's prompt first.
var (
	searchFirst = []prompt{promptFilter, promptScope, promptAsk}
	askFirst    = []prompt{promptAsk, promptScope, promptFilter}
)

// prompt is the first prompt of order that is being typed, or promptNone.
func (m *model) prompt(order []prompt) prompt {
	for _, p := range order {
		switch {
		case p == promptFilter && m.board.filtering,
			p == promptScope && m.board.scopeTyping,
			p == promptAsk && m.act.ask != nil:
			return p
		}
	}
	return promptNone
}
