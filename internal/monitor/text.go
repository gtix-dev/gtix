package monitor

// Measuring, fitting and drawing text in cells. Every width is measured as drawn
// (lipgloss.Width, ANSI-aware); every cut keeps the styling intact (ansi).

import (
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// trunc cuts s to w columns, ending in "…" when it cut; styles are kept.
func trunc(s string, w int) string { return ansi.Truncate(s, w, "…") }

// wrapIndent word-wraps styled text, prefixing the first line with first and the others
// with rest.
func wrapIndent(s string, width int, first, rest string) []string {
	w := max(width-max(lipgloss.Width(first), lipgloss.Width(rest)), 8)
	lines := wrapLines(s, w, "")
	for i := range lines {
		if i == 0 {
			lines[i] = first + lines[i]
		} else {
			lines[i] = rest + lines[i]
		}
	}
	return lines
}

// firstFit returns the first of lines, from the most detailed, that fits width; else the last.
func firstFit(width int, lines ...string) string {
	for _, l := range lines {
		if lipgloss.Width(l) <= width {
			return l
		}
	}
	return lines[len(lines)-1]
}

// withClock puts clock at the right end of line, when it fits.
func withClock(line, clock string, width int) string {
	if gap := width - lipgloss.Width(line) - lipgloss.Width(clock); gap > 0 {
		line += strings.Repeat(" ", gap) + clock
	}
	return line
}

// barWidth is the width of labels drawn as buttons: "[label] " each.
func barWidth(labels []string) int {
	w := 0
	for _, l := range labels {
		w += lipgloss.Width(l) + 3
	}
	return w - 1
}

func progressBar(pct, width int) string {
	full := pct * width / 100
	return sOK.Render(strings.Repeat("█", full)) + sDim.Render(strings.Repeat("░", width-full))
}

// hbar is a horizontal bar of value against top in width cells, with eighth precision.
func hbar(value, top float64, width int, st lipgloss.Style) string {
	if top <= 0 || width <= 0 {
		return strings.Repeat(" ", max(width, 0))
	}
	units := int(math.Round(value / top * float64(width*8)))
	if value > 0 && units == 0 {
		units = 1
	}
	full, part := units/8, units%8
	partial := []string{"", "▏", "▎", "▍", "▌", "▋", "▊", "▉"}[part]
	bar := strings.Repeat("█", full) + partial
	return padRight(st.Render(bar), width)
}

// padRight pads s with spaces to w columns, measured as drawn (lipgloss.Width).
func padRight(s string, w int) string {
	return s + strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
}

// wrapLines word-wraps styled text to w columns, breaking also at the characters of breaks.
func wrapLines(s string, w int, breaks string) []string {
	return strings.Split(ansi.Wrap(s, w, breaks), "\n")
}
