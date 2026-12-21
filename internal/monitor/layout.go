package monitor

import "time"

// The sizes and times the layout is built from.
const (
	wideMinW           = 110             // narrower, the small board's tabs (and the dashboard's one column)
	tallMinH           = 30              // shorter, the small board's tabs
	insightsTwoColMinW = 120             // narrower, Insights puts its boxes one below the other
	noteTTL            = 6 * time.Second // how long a footer note shows, and a first q waits for the second
	popupMaxW          = 76              // the widest a popup gets
	offEnd             = 1 << 30         // an offset past any end: clamped when drawn
	boxChrome          = 3               // a box's lines that are not rows: its two borders and its title
)

// pageView is how many lines of the ticket page the screen shows: all but the footer.
func (m *model) pageView() int { return max(m.h-1, 1) }

// detailPage is how far the ticket's page keys move: a screen less one line of overlap.
// (It differs from pageView by a line; unifying them would change paging.)
func (m *model) detailPage() int { return max(1, m.h-2) }

// revealAt is the offset that shows line a third down a view of the given height.
func revealAt(line, view int) int { return max(0, line-view/3) }
