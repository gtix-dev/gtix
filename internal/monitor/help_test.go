package monitor

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The help page names the build, so a monitor left running across an upgrade says so.
func TestMonitorHelpShowsVersion(t *testing.T) {
	m := loaded(t, fixture(t), Options{Interval: time.Hour, Version: "v9.9.9"}, 120, 40)
	if m.Update(keyNamed("?")); !m.chrome.help {
		t.Fatal("? did not open the help")
	}
	if v := m.View(); !strings.HasPrefix(v, "gtix monitor v9.9.9 · board\n") {
		t.Fatalf("help page: %q", firstLine(v))
	}
}

// ? shows the keys of the screen it is pressed on, and any key goes back to that screen.
func TestHelpIsTheCurrentScreens(t *testing.T) {
	s := fixture(t)
	m := loaded(t, s, Options{}, 120, 40)
	key := func(k string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}) }
	for _, c := range []struct {
		open, title, has, lacks string
	}{
		{"", "board", "7  Scopes (S: zoomed)", "a person,"},
		{"i", "Insights", "a person,", "7  Scopes"},
		{"enter", "ticket", "This ticket", "7  Scopes"},
	} {
		switch c.open {
		case "enter":
			m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		case "i":
			key("i")
		}
		key("?")
		v := ansi.Strip(m.View())
		if !strings.HasSuffix(firstLine(v), "· "+c.title) || !strings.Contains(v, c.has) || strings.Contains(v, c.lacks) {
			t.Fatalf("help on the %s:\n%s", c.title, v)
		}
		key("x") // any key closes the help, back on the same screen
		if m.chrome.help || (c.open == "i") != m.ins.on || (c.open == "enter") != (m.ticket.id != "") {
			t.Fatalf("after the help of the %s: help %v insights %v detail %q", c.title, m.chrome.help, m.ins.on, m.ticket.id)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	}
}

// Every help page fits the usual 140x40 screen, to its last line.
func TestHelpPagesFit(t *testing.T) {
	for _, page := range []string{helpBoard, helpTicket, helpInsights, helpSettings} {
		lines := strings.Split(page, "\n")
		if len(lines) > 40 { // drawn alone, from the top
			t.Errorf("%d lines: %s", len(lines), lines[0])
		}
	}
	m := loaded(t, fixture(t), Options{}, 140, 40)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	lines := strings.Split(strings.TrimRight(helpBoard, "\n"), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); !strings.Contains(ansi.Strip(m.View()), last) {
		t.Fatalf("the board's help is cut before %q", last)
	}
}
