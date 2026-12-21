package monitor

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// popup is a message drawn over whatever is on screen: what went wrong, in full. The screen
// under it keeps its place, and any key or tap closes it.
type popup struct {
	style lipgloss.Style
	title string
	lines []string
}

func (m *model) popup(st lipgloss.Style, title string, lines []string) {
	m.chrome.pop = &popup{style: st, title: title, lines: lines}
}

// overlay draws the popup over the middle of screen.
func (m *model) overlay(screen string) string {
	w := min(m.w-4, popupMaxW)
	if w < 20 {
		w = m.w
	}
	body := m.chrome.pop.style.Bold(true).Render(m.chrome.pop.title) + "\n\n" +
		strings.Join(m.chrome.pop.lines, "\n") + "\n\n" + sDim.Render("any key or tap closes this")
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(m.chrome.pop.style.GetForeground()).
		Padding(0, 1).Width(max(w-2, 1)).Render(body)
	boxLines := strings.Split(box, "\n")
	if len(boxLines) > m.h { // keep the end, where the key to close it is
		boxLines = boxLines[len(boxLines)-m.h:]
	}
	lines := strings.Split(screen, "\n")
	for len(lines) < m.h {
		lines = append(lines, "")
	}
	bw := lipgloss.Width(boxLines[0])
	x, y := max((m.w-bw)/2, 0), max((m.h-len(boxLines))/2, 0)
	for i, b := range boxLines {
		l := lines[y+i]
		left := ansi.Truncate(l, x, "")
		if pad := x - ansi.StringWidth(left); pad > 0 {
			left += strings.Repeat(" ", pad)
		}
		lines[y+i] = left + "\x1b[0m" + b + "\x1b[0m" + ansi.TruncateLeft(l, x+bw, "")
	}
	return strings.Join(lines, "\n")
}
