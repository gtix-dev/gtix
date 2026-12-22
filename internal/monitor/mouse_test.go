package monitor

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/ticket"
)

func TestTouchSelectsOpensAndUsesButtons(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.board.layout = 2 // the dashboard, in its one-column form
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 50})
	tap := func(text string) {
		x, y := at(t, m.View(), text)
		m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	}

	tap("Third step")
	if m.board.focus != "active" || m.ticket.id != "c" {
		t.Fatalf("one tap must open the ticket, focus=%q detail=%q", m.board.focus, m.ticket.id)
	}
	tap("◀ back")
	if m.ticket.id != "" {
		t.Fatal("back button must close the ticket")
	}

	x, y := at(t, m.View(), "Second step")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	if m.board.focus != "critical" { // first "Second step" on screen is in the critical path
		t.Fatalf("wheel must focus the panel under the pointer, focus=%q", m.board.focus)
	}

	tap("/ filter")
	if !m.board.filtering {
		t.Fatal("filter button must start filtering")
	}
}

func TestSwipeScrollsContentAndCanBeInverted(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	if err := s.Mutate("many", func() error {
		for i := range 30 {
			x := &ticket.Ticket{ID: fmt.Sprintf("n%02d", i), Title: fmt.Sprintf("Ready number %02d", i), Status: ticket.Open, Type: "task", Priority: 3, Created: now.Add(time.Duration(i) * time.Second), Updated: now}
			if err := s.Put(x); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// 20 lines stack the primary panels; 14 show one panel at a time, in its box
	for _, tc := range []struct {
		invert bool
		height int
	}{{false, 20}, {true, 20}, {false, 14}, {true, 14}} {
		invert := tc.invert
		m := newModel(s, Options{Interval: time.Hour, InvertScroll: invert})
		var err error
		if m.d, err = load(m.b, m.o, m.prefs); err != nil {
			t.Fatal(err)
		}
		m.Update(tea.WindowSizeMsg{Width: 48, Height: tc.height})
		pressDigitOf(t, m, "ready")
		view := ansi.Strip(m.View())
		if stacked := len(m.chrome.rects) > 1; stacked != (tc.height == 20) {
			t.Fatalf("height %d: stacked %v", tc.height, stacked)
		}
		if tc.height == 14 && !strings.Contains(view, "Ready number 00") {
			t.Fatalf("one panel: no rows:\n%s", view)
		}
		y := 8 // inside the one panel, or the Next panel stacked below the others
		for _, r := range m.chrome.rects {
			if r.key == "ready" {
				y = r.y + 3
			}
		}
		swipe := tea.MouseMsg{X: 5, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown}
		for range 5 {
			m.Update(swipe)
			m.View()
		}
		down := m.list("ready").off > 0
		if down == invert {
			t.Errorf("invert=%v: wheel down moved the content the wrong way (off=%d)", invert, m.list("ready").off)
		}
		if sel := m.list("ready").sel; sel < m.list("ready").off {
			t.Errorf("invert=%v: selection %d left the viewport at %d", invert, sel, m.list("ready").off)
		}
	}
}

// A tap or swipe cancels a first back on the board, as any other key does; a tap on the
// [q again] button is the second.
func TestTapCancelsAPendingQuit(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 160, 45)
	tap := func(text string) tea.Cmd {
		x, y := at(t, m.View(), text)
		_, cmd := m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		return cmd
	}
	m.Update(runeKey('q'))
	tap("In progress")
	if _, cmd := m.Update(runeKey('q')); cmd != nil {
		t.Fatal("q, a tap, q quit")
	}
	if cmd := tap("q again"); cmd == nil {
		t.Fatal("a tap on [q again] did not quit")
	}
}

// The mouse events of no other test: a release and the right button do nothing, a tap closes
// the help, the wheel scrolls an open ticket.
func TestMouseLeftovers(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 160, 12)
	mouse := func(a tea.MouseAction, b tea.MouseButton) { m.Update(tea.MouseMsg{X: 5, Y: 5, Action: a, Button: b}) }
	focus := m.board.focus
	mouse(tea.MouseActionRelease, tea.MouseButtonLeft)
	mouse(tea.MouseActionPress, tea.MouseButtonRight)
	if m.board.focus != focus || m.ticket.id != "" {
		t.Fatalf("a release or the right button did something: focus %q detail %q", m.board.focus, m.ticket.id)
	}
	if m.Update(keyNamed("?")); !m.chrome.help {
		t.Fatal("? did not open the help")
	}
	mouse(tea.MouseActionPress, tea.MouseButtonLeft)
	if m.chrome.help {
		t.Fatal("a tap did not close the help")
	}
	m.show("a")
	m.View()
	mouse(tea.MouseActionPress, tea.MouseButtonWheelDown)
	if m.ticket.off != wheelLines {
		t.Fatalf("the wheel scrolled the ticket to %d, want %d", m.ticket.off, wheelLines)
	}
}

// A tap hits a zone from its first column and line up to, not including, its end; cards and
// related tickets take the whole line.
func TestZoneEdges(t *testing.T) {
	type at struct{ x, y int }
	for _, c := range []struct {
		name    string
		z       zone
		in, out []at
	}{
		{"rect", rect{x: 10, y: 5, w: 4, h: 3}, []at{{10, 5}, {13, 7}}, []at{{9, 5}, {14, 5}, {10, 4}, {10, 8}}},
		{"button", button{x0: 3, x1: 9, y: 20}, []at{{3, 20}, {8, 20}}, []at{{2, 20}, {9, 20}, {3, 19}, {3, 21}}},
		{"card", hit{y0: 4, y1: 7}, []at{{0, 4}, {500, 6}}, []at{{0, 3}, {0, 7}}},
		{"link", link{line: 12}, []at{{0, 12}, {500, 12}}, []at{{0, 11}, {0, 13}}},
		{"insights item", itarget{line: 8, x0: 2, x1: 30}, []at{{2, 8}, {29, 8}}, []at{{1, 8}, {30, 8}, {2, 7}, {2, 9}}},
	} {
		for _, p := range c.in {
			if !c.z.area().has(p.x, p.y) {
				t.Errorf("%s: %v misses", c.name, p)
			}
		}
		for _, p := range c.out {
			if c.z.area().has(p.x, p.y) {
				t.Errorf("%s: %v hits", c.name, p)
			}
		}
	}
}

// Only a tap on a panel ends typing a filter: one that closes a popup or hits nothing (the
// header) leaves it, so the next letter still goes into the filter, not to an action.
func TestTapThatHitsNothingKeepsFiltering(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 140, 40)
	m.Update(runeKey('/'))
	m.View()
	m.popup(sBad, "sync failed", []string{"remote unreachable"})
	m.View()
	tap := func(x, y int) {
		m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		m.View()
	}
	tap(5, 5) // closes the popup
	if m.chrome.pop != nil || !m.board.filtering {
		t.Fatalf("closing the popup: pop=%v filtering=%v", m.chrome.pop != nil, m.board.filtering)
	}
	tap(70, 0) // the header
	if !m.board.filtering {
		t.Fatal("a tap on the header ended typing")
	}
	m.Update(runeKey('a'))
	if m.board.filter != "a" || m.act.ask != nil {
		t.Fatalf("a went to the board: filter %q ask %v", m.board.filter, m.act.ask)
	}
}
