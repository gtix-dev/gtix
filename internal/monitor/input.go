package monitor

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// A text typed in the footer: the filter, the scope search, an action's reason or a new
// ticket's title. Each caller keeps its own enter and esc; editText edits, typing draws.

// editText applies an editing key to text: backspace takes the last character (not the last
// byte), letters and space add theirs. It reports whether text changed; backspace on an
// empty text does not.
func editText(text string, k tea.KeyMsg) (string, bool) {
	switch k.Type {
	case tea.KeyBackspace:
		if r := []rune(text); len(r) > 0 {
			return string(r[:len(r)-1]), true
		}
	case tea.KeyRunes, tea.KeySpace:
		return text + string(k.Runes), true
	}
	return text, false
}

// typing is a line where text is typed: the label, the text with its cursor, and the hint
// when it fits; text too long for the width keeps its end, where the cursor is, in sight.
func typing(label, text, hint string, w int) string {
	line := label + text + "█"
	if lipgloss.Width(line+hint) <= w {
		return line + sDim.Render(hint)
	}
	if lipgloss.Width(line) <= w {
		return line
	}
	if w < 3 { // too narrow for a character, "…" and the cursor: the cursor
		return strings.Repeat("█", max(0, min(w, 1)))
	}
	if lipgloss.Width(label) > w-3 { // a label too wide: cut it, so that a character and the cursor show
		label = trunc(label, max(0, w-3))
	}
	room := max(0, w-lipgloss.Width(label)-2) // "…" and the cursor
	r := []rune(text)
	for len(r) > 1 && lipgloss.Width(string(r)) > room {
		r = r[1:]
	}
	if len(r) == 1 && lipgloss.Width(string(r)) > room { // a wide last character: it, and the cursor
		return trunc(label, max(0, w-lipgloss.Width(string(r))-1)) + string(r) + "█"
	}
	return trunc(label+"…"+string(r)+"█", w)
}
