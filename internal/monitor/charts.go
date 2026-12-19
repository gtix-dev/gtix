package monitor

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Text charts. Every function returns lines of exactly the given width (or less), so they
// compose into panels. Vertical bars use eighth blocks; stacked columns use half blocks with
// foreground and background colours, so one cell shows two series.

var eighths = []string{" ", "▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"}

// vbars draws one column per value, scaled to max (0 = the largest value), height rows high.
func vbars(vals []float64, height int, top float64, st lipgloss.Style) []string {
	if top <= 0 {
		for _, v := range vals {
			top = math.Max(top, v)
		}
	}
	rows := make([]strings.Builder, height)
	for _, v := range vals {
		level := 0
		if top > 0 {
			level = int(math.Round(v / top * float64(height*8)))
		}
		if v > 0 && level == 0 {
			level = 1 // a non-zero value stays visible
		}
		for r := range height {
			fill := level - (height-1-r)*8
			rows[r].WriteString(eighths[max(0, min(8, fill))])
		}
	}
	out := make([]string, height)
	for i := range rows {
		out[i] = st.Render(rows[i].String())
	}
	return out
}

// stacked draws one column per entry of cols, each a stack of counts from the bottom, using
// the colours in order; heights are scaled to the largest column total.
func stacked(cols [][]int, colors []lipgloss.TerminalColor, height int) []string {
	top := 0
	for _, c := range cols {
		s := 0
		for _, v := range c {
			s += v
		}
		top = max(top, s)
	}
	halves := height * 2
	// series index per half cell, -1 for empty; computed per column bottom-up
	cells := make([][]int, len(cols))
	for x, c := range cols {
		cells[x] = make([]int, halves)
		for i := range cells[x] {
			cells[x][i] = -1
		}
		if top == 0 {
			continue
		}
		cum := 0
		for si, v := range c {
			lo := int(math.Round(float64(cum) / float64(top) * float64(halves)))
			cum += v
			hi := int(math.Round(float64(cum) / float64(top) * float64(halves)))
			if v > 0 && hi == lo && hi < halves {
				hi++ // a non-zero series stays visible
			}
			for h := lo; h < hi && h < halves; h++ {
				cells[x][h] = si
			}
		}
	}
	out := make([]string, height)
	for r := range height {
		var b strings.Builder
		lower, upper := (height-1-r)*2, (height-1-r)*2+1
		for x := range cols {
			lo, up := cells[x][lower], cells[x][upper]
			switch {
			case lo < 0 && up < 0:
				b.WriteString(" ")
			case lo == up:
				b.WriteString(lipgloss.NewStyle().Foreground(colors[lo]).Render("█"))
			case up < 0:
				b.WriteString(lipgloss.NewStyle().Foreground(colors[lo]).Render("▄"))
			case lo < 0:
				b.WriteString(lipgloss.NewStyle().Foreground(colors[up]).Render("▀"))
			default:
				b.WriteString(lipgloss.NewStyle().Foreground(colors[lo]).Background(colors[up]).Render("▄"))
			}
		}
		out[r] = b.String()
	}
	return out
}

// yaxis prefixes chart lines with a scale: the top value on the first line, 0 on the last.
func yaxis(lines []string, top int) []string {
	w := len(fmt.Sprint(top))
	out := make([]string, len(lines))
	for i, l := range lines {
		label := strings.Repeat(" ", w)
		switch i {
		case 0:
			label = fmt.Sprintf("%*d", w, top)
		case len(lines) - 1:
			label = fmt.Sprintf("%*d", w, 0)
		}
		out[i] = sDim.Render(label+"┤") + l
	}
	return out
}

// label is an x-axis label centred under a column.
type label struct {
	pos  int
	text string
}

// xaxis is a line of labels placed under columns, offset by indent. Labels are placed in the
// given order and one that would touch an earlier label is left out, so the line is stable.
func xaxis(width, indent int, labels ...label) string {
	line := []rune(strings.Repeat(" ", max(width, 0)))
	used := make([]bool, len(line))
	for _, l := range labels {
		r := []rune(l.text)
		start := max(indent, min(indent+l.pos-len(r)/2, width-len(r)))
		if start < 0 || start+len(r) > width {
			continue
		}
		free := true
		for x := max(0, start-1); x < min(width, start+len(r)+1); x++ {
			free = free && !used[x]
		}
		if !free {
			continue
		}
		for i, c := range r {
			line[start+i], used[start+i] = c, true
		}
	}
	return sDim.Render(string(line))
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
	return st.Render(bar) + strings.Repeat(" ", max(0, width-lipgloss.Width(bar)))
}

// legend renders "■ name" items in their colours.
func legend(items ...any) string {
	var parts []string
	for i := 0; i+1 < len(items); i += 2 {
		parts = append(parts, lipgloss.NewStyle().Foreground(items[i].(lipgloss.TerminalColor)).Render("■")+" "+sDim.Render(items[i+1].(string)))
	}
	return strings.Join(parts, "  ")
}

// panelBox frames lines as a titled panel of total width w, at least h content lines high.
func panelBox(title string, lines []string, w, h int) string {
	inner := w - 2
	all := []string{ansi.Truncate(sTitle.Render(title), inner, "…")}
	for _, l := range lines {
		all = append(all, ansi.Truncate(l, inner, "…"))
	}
	for len(all) <= h {
		all = append(all, "")
	}
	return boxStyle.Width(inner).Render(strings.Join(all, "\n"))
}
