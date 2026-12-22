package monitor

import "strings"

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
  n  new            M  copy markdown
  y  copy id (and start a list)
  Y  add id to the list, copy it;
     again: take the id out`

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
  M  copy markdown
  y  copy id (and start a list)
  Y  add id to the list, copy it;
     again: take the id out`
)

// helpPage is the help of the screen under it.
func (m *model) helpPage() string {
	page := helpBoard
	switch m.mode() {
	case modeTicket:
		page = helpTicket
	case modeInsights:
		page = helpInsights
	}
	return strings.Replace(page, "gtix monitor", strings.TrimSpace("gtix monitor "+m.o.Version), 1)
}
