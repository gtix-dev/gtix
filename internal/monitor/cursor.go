package monitor

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The cursor is drawn reversed over a line's text without its own styles. Three shapes:

// cursorPad draws the line as the cursor, padded to w columns (a card's line, a ticket's).
func cursorPad(l string, w int) string {
	plain := ansi.Strip(l)
	return sCursor.Render(plain + strings.Repeat(" ", max(0, w-lipgloss.Width(plain))))
}

// cursorTrunc draws the line as the cursor, cut to w columns (a panel's row).
func cursorTrunc(l string, w int) string { return sCursor.Render(trunc(ansi.Strip(l), w)) }

// cursorRange draws the columns x0..x1 of the line as the cursor, the rest as it is (an
// Insights item).
func cursorRange(l string, x0, x1 int) string {
	return ansi.Truncate(l, x0, "") + sCursor.Render(ansi.Strip(ansi.Cut(l, x0, x1))) + ansi.TruncateLeft(l, x1, "")
}
