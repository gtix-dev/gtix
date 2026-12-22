package monitor

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The filter, the scope search and an action's reason edit their text alike: by characters,
// not bytes, and backspace on nothing changes nothing.
func TestTextInputsEditByCharacter(t *testing.T) {
	isolatedRepo(t) // the scoped store reads the branch
	s := scoped(t)
	runes := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }
	bs := tea.KeyMsg{Type: tea.KeyBackspace}
	for _, c := range []struct {
		name  string
		start func(m *model)
		text  func(m *model) string
	}{
		{"filter", func(m *model) { m.Update(runeKey('/')) }, func(m *model) string { return m.board.filter }},
		{"scope find", func(m *model) {
			m.Update(runeKey('S'))
			if m.Update(runeKey('/')); !m.board.scopeTyping {
				t.Fatal("/ in Scopes does not search the scopes")
			}
		}, func(m *model) string { return m.prefs.scopeFind }},
		{"reason", func(m *model) { m.Update(runeKey('C')) }, func(m *model) string { return m.act.ask.input }},
	} {
		m := newModel(s, Options{Interval: time.Hour, Act: func(...string) (ActResult, error) { return ActResult{}, nil }})
		var err error
		if m.d, err = load(m.b, m.o, m.prefs); err != nil {
			t.Fatal(err)
		}
		m.w, m.h = 140, 40
		m.View()
		c.start(m)
		m.Update(bs) // nothing to take: still typing, still empty
		m.Update(runes("ä界"))
		m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
		m.Update(runes("x"))
		if got := c.text(m); got != "ä界 x" {
			t.Fatalf("%s: typed %q", c.name, got)
		}
		for _, want := range []string{"ä界 ", "ä界", "ä", "", ""} {
			m.Update(bs)
			if got := c.text(m); got != want {
				t.Fatalf("%s: backspace left %q, want %q", c.name, got, want)
			}
		}
	}
}

// With a search and an action's prompt both on (no key leads there today), the keys and the
// dashboard's footer go to the search, the small board's footer shows the action's prompt.
func TestPromptOrderPerCaller(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour, Act: func(...string) (ActResult, error) { return ActResult{}, nil }})
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.board.filtering = true
	m.act.ask = &ask{a: actions[3], id: "c"}
	m.w, m.h = 140, 40
	if f := ansi.Strip(m.footer(39)); !strings.HasPrefix(f, "filter: ") {
		t.Fatalf("dashboard footer: %q", f)
	}
	m.w, m.h = 60, 20
	if f := ansi.Strip(m.compactFooter(19, nil)); !strings.HasPrefix(f, "close c") {
		t.Fatalf("small board footer: %q", f)
	}
	m.Update(runeKey('z'))
	if m.board.filter != "z" || m.act.ask.input != "" {
		t.Fatalf("the key went to %q / %q", m.board.filter, m.act.ask.input)
	}
}
