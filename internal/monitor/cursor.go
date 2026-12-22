package monitor

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// The cursor is drawn reversed over a line's text without its own styles, but for bars
// (progress, counts), which keep their colours. Three shapes:

// cursorPad draws the line as the cursor, padded to w columns (a card's line, a ticket's).
func cursorPad(l string, w int) string {
	return cursorOver(l, padRight(ansi.Strip(l), w))
}

// cursorTrunc draws the line as the cursor, cut to w columns (a panel's row).
func cursorTrunc(l string, w int) string { return cursorOver(l, trunc(ansi.Strip(l), w)) }

// cursorRange draws the columns x0..x1 of the line as the cursor, the rest as it is (an
// Insights item).
func cursorRange(l string, x0, x1 int) string {
	part := ansi.Cut(l, x0, x1)
	return ansi.Truncate(l, x0, "") + cursorOver(part, ansi.Strip(part)) + ansi.TruncateLeft(l, x1, "")
}

// barRunes are the characters bars are drawn with.
const barRunes = "█░▏▎▍▌▋▊▉▁▂▃▄▅▆▇"

// cursorOver draws plain, the text of styled cut or padded, reversed; runs of bar characters
// are taken from styled as they are.
func cursorOver(styled, plain string) string {
	var b strings.Builder
	start, inBar := 0, false
	flush := func(end int) {
		if end <= start {
			return
		}
		seg := ansi.Cut(plain, start, end)
		if inBar {
			b.WriteString(ansi.Cut(styled, start, end))
		} else {
			b.WriteString(sCursor.Render(seg))
		}
		start = end
	}
	for i, r := range plain {
		if bar := strings.ContainsRune(barRunes, r); bar != inBar {
			flush(ansi.StringWidth(plain[:i])) // the columns before it, graphemes counted whole
			inBar = bar
		}
	}
	flush(ansi.StringWidth(plain))
	return b.String()
}
