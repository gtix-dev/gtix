package monitor

import "strings"

// The help pages: one per screen, with the keys that work there.
const (
	helpBoard = `gtix monitor · board

Views
  1  In progress        6  Critical path
  2  In review          7  Scopes (S: zoomed)
  3  Ready · next       8  Warnings
  4  Epics (E: zoomed)  9  Activity
  5  Blocked            i  Insights
  m  More (Closed…)     ,  Settings

Move
  tab ⇧tab ← → [ ]  panel
  j k ↑ ↓           row; past the ends: the
                    next / previous panel
  d u  f b  g G     half page, page, top / end
  enter, tap        open
  + - *             children: show, hide, all
  swipe, wheel      scroll
  esc ⌫ q           back, clear the search;
                    twice on the board: quit

View
  /  search         v  tabs / dashboard
  s  sync           r  reload   U U  ⬆ upgrade
  z  zoom (or its digit again); back: out

In Scopes (7, S)
  enter, tap        view it (this session);
                    All tickets: every scope
  b                 set default for this branch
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

	helpSettings = `gtix monitor · Settings

Each change applies at once and is saved for every
repository (git config --global gtix.monitor.<key>);
a repository's own git config and the command's flags
come before it.

  j k ↑ ↓ tab       setting
  enter → l space   its next value
  ← h               its previous value
  tap               that value
  esc ⌫ q ,         back

Hide finished scopes after: a scope whose tickets are all
closed leaves the Scopes panel this long after its last
activity (the scope in view and the branch's stay; / in
Scopes still finds it).`
)

// helpPage is the help of the screen under it.
func (m *model) helpPage() string {
	page := helpBoard
	switch m.mode() {
	case modeTicket:
		page = helpTicket
	case modeInsights:
		page = helpInsights
	case modeSettings:
		page = helpSettings
	}
	return strings.Replace(page, "gtix monitor", strings.TrimSpace("gtix monitor "+m.o.Version), 1)
}
