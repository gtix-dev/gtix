package monitor

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/rrusinov/rrplan/internal/store"
	"github.com/rrusinov/rrplan/internal/ticket"
)

func fixture(t *testing.T) *store.Store {
	t.Helper()
	s, _, err := store.Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	mk := func(id, title string, st ticket.Status, prio int, deps ...string) *ticket.Ticket {
		return &ticket.Ticket{ID: id, Title: title, Status: st, Type: "task", Priority: prio, Deps: deps, Created: now, Updated: now}
	}
	epic := mk("ep", "Big epic", ticket.Open, 1)
	epic.Type = "epic"
	ts := []*ticket.Ticket{
		epic,
		mk("a", "First step "+strings.Repeat("long title ", 20), ticket.Open, 1),
		mk("b", "Second step", ticket.Open, 2, "a"),
		mk("c", "Third step", ticket.InProgress, 2, "b"),
		mk("r", "Awaiting review", ticket.InReview, 0),
		mk("z", "Done", ticket.Closed, 2),
	}
	for _, x := range ts[1:] {
		x.Parent = "ep"
	}
	err = s.Mutate("fixture", func() error {
		for _, x := range ts {
			if err := s.Put(x); err != nil {
				return err
			}
		}
		return s.Append(ticket.Entry{TS: now, Ticket: "c", Actor: "agent-1", Kind: "progress", Msg: "halfway"})
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSnapshotFitsWidthAndShowsPanels(t *testing.T) {
	s := fixture(t)
	for _, width := range []int{80, 160} {
		out, err := Snapshot(s, Options{}, width, 5)
		if err != nil {
			t.Fatal(err)
		}
		plain := ansi.Strip(out)
		for _, want := range []string{"Ready (1)", "In progress (1)", "In review (1)", "Critical path (3)", "Blocked (2)", "Epics (1)", "agent-1", "halfway"} {
			if !strings.Contains(plain, want) {
				t.Errorf("width %d: snapshot lacks %q:\n%s", width, want, plain)
			}
		}
		for i, l := range strings.Split(plain, "\n") {
			if w := lipgloss.Width(l); w > width {
				t.Errorf("width %d: line %d is %d wide: %q", width, i, w, l)
			}
		}
	}
}

func TestModelNavigatesFiltersAndOpensDetail(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	send := func(msgs ...tea.Msg) {
		for _, msg := range msgs {
			m.Update(msg)
		}
	}
	keys := func(s string) []tea.Msg {
		var out []tea.Msg
		for _, r := range s {
			out = append(out, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
		return out
	}
	send(tea.WindowSizeMsg{Width: 140, Height: 40})
	view := ansi.Strip(m.View())
	if h := strings.Count(view, "\n") + 1; h > 40 {
		t.Errorf("view is %d lines high in a 40-line terminal", h)
	}
	if m.focus != "ready" {
		t.Fatalf("initial focus = %q", m.focus)
	}

	send(tea.KeyMsg{Type: tea.KeyTab}) // ready -> active
	send(tea.KeyMsg{Type: tea.KeyEnter})
	if m.detail != "c" || !strings.Contains(ansi.Strip(m.View()), "halfway") {
		t.Fatalf("enter on In progress should open c, got %q", m.detail)
	}
	send(tea.KeyMsg{Type: tea.KeyEsc})
	if m.detail != "" {
		t.Fatal("esc should close the detail view")
	}

	send(keys("/second")...)
	send(tea.KeyMsg{Type: tea.KeyEnter})
	view = ansi.Strip(m.View())
	if !strings.Contains(view, "Second step") || strings.Contains(view, "Awaiting review") {
		t.Errorf("filter not applied:\n%s", view)
	}
	send(tea.KeyMsg{Type: tea.KeyEsc})
	if m.filter != "" {
		t.Error("esc should clear the filter")
	}
}

// at finds the screen cell of the first occurrence of text in a rendered view.
func at(t *testing.T, view, text string) (x, y int) {
	t.Helper()
	for y, l := range strings.Split(ansi.Strip(view), "\n") {
		if i := strings.Index(l, text); i >= 0 {
			return lipgloss.Width(l[:i]), y
		}
	}
	t.Fatalf("%q not on screen:\n%s", text, ansi.Strip(view))
	return 0, 0
}

func TestTouchSelectsOpensAndUsesButtons(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.layout = 2 // the dashboard, in its one-column form
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 50})
	tap := func(text string) {
		x, y := at(t, m.View(), text)
		m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	}

	tap("Third step")
	if m.focus != "active" || m.detail != "c" {
		t.Fatalf("one tap must open the ticket, focus=%q detail=%q", m.focus, m.detail)
	}
	tap("◀ back")
	if m.detail != "" {
		t.Fatal("back button must close the ticket")
	}

	x, y := at(t, m.View(), "Second step")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	if m.focus != "critical" { // first "Second step" on screen is in the critical path
		t.Fatalf("wheel must focus the panel under the pointer, focus=%q", m.focus)
	}

	tap("/ filter")
	if !m.filtering {
		t.Fatal("filter button must start filtering")
	}
}

func TestPhoneLayoutUsesTabsCardsAndMenu(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 45})
	tap := func(text string) {
		x, y := at(t, m.View(), text)
		m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	}
	view := m.View()
	for i, l := range strings.Split(ansi.Strip(view), "\n") {
		if w := lipgloss.Width(l); w > 48 {
			t.Errorf("line %d is %d wide: %q", i, w, l)
		}
	}
	if h := strings.Count(view, "\n") + 1; h != 45 {
		t.Errorf("frame is %d lines, want 45", h)
	}
	if !strings.Contains(ansi.Strip(view), "[Now 1]") || m.focus != "active" {
		t.Fatalf("phone layout must open on the Now tab:\n%s", ansi.Strip(view))
	}
	// The long title wraps onto the card instead of being cut at the first line.
	tap("Next 1")
	if m.focus != "ready" || !strings.Contains(ansi.Strip(m.View()), "long title long title") {
		t.Fatalf("Next tab: focus=%q\n%s", m.focus, ansi.Strip(m.View()))
	}
	tap("First step")
	if m.detail != "a" {
		t.Fatalf("one tap must open the card, detail=%q", m.detail)
	}
	// In the detail view, relations are links: a blocks b; tapping b opens it, back returns.
	view = ansi.Strip(m.View())
	for _, want := range []string{"OPEN", "Relations", "blocks", "parent", "Big epic"} {
		if !strings.Contains(view, want) {
			t.Errorf("detail lacks %q:\n%s", want, view)
		}
	}
	tap("Second step")
	if m.detail != "b" {
		t.Fatalf("tapping a relation must open it, detail=%q", m.detail)
	}
	tap("◀ a")
	if m.detail != "a" {
		t.Fatalf("back must return to the previous ticket, detail=%q", m.detail)
	}
	tap("◀ back")
	tap("More")
	if m.focus != "more" {
		t.Fatalf("More tab: focus=%q", m.focus)
	}
	tap("Epics")
	if m.focus != "epics" || !strings.Contains(ansi.Strip(m.View()), "[Epics ▾]") {
		t.Fatalf("menu entry must open its panel and name the tab, focus=%q\n%s", m.focus, ansi.Strip(m.View()))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.focus != "more" {
		t.Fatalf("esc on a secondary panel must return to the menu, focus=%q", m.focus)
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
	for _, invert := range []bool{false, true} {
		m := newModel(s, Options{Interval: time.Hour, InvertScroll: invert})
		var err error
		if m.d, err = load(s, m.l, m.o, nil); err != nil {
			t.Fatal(err)
		}
		m.Update(tea.WindowSizeMsg{Width: 48, Height: 20})
		m.focus = "ready"
		m.View()
		swipe := tea.MouseMsg{X: 5, Y: 8, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown}
		for range 5 {
			m.Update(swipe)
			m.View()
		}
		down := m.off["ready"] > 0
		if down == invert {
			t.Errorf("invert=%v: wheel down moved the content the wrong way (off=%d)", invert, m.off["ready"])
		}
		if sel := m.sel["ready"]; sel < m.off["ready"] {
			t.Errorf("invert=%v: selection %d left the viewport at %d", invert, sel, m.off["ready"])
		}
	}
}

func TestKeyboardNavigationConventions(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	if err := s.Mutate("many", func() error {
		for i := range 40 {
			x := &ticket.Ticket{ID: fmt.Sprintf("n%02d", i), Title: fmt.Sprintf("Ready number %02d", i), Status: ticket.Open, Type: "task", Priority: 3, Created: now.Add(time.Duration(i) * time.Second), Updated: now}
			if err := s.Put(x); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, size := range []tea.WindowSizeMsg{{Width: 160, Height: 40}, {Width: 48, Height: 30}} {
		m := newModel(s, Options{Interval: time.Hour})
		var err error
		if m.d, err = load(s, m.l, m.o, nil); err != nil {
			t.Fatal(err)
		}
		m.Update(size)
		m.focus = "ready"
		m.View()
		press := func(keys ...tea.KeyMsg) {
			for _, k := range keys {
				m.Update(k)
				m.View()
			}
		}
		j := runeKey('j')
		for range 15 {
			press(j)
			sel, off, span := m.sel["ready"], m.off["ready"], m.span["ready"]
			if mg := m.margin(span); sel > off+span-1-mg {
				t.Fatalf("%dx%d: selection %d within %d of the viewport edge (off %d, span %d)", size.Width, size.Height, sel, mg, off, span)
			}
		}
		before := m.sel["ready"]
		press(tea.KeyMsg{Type: tea.KeyCtrlD})
		if got := m.sel["ready"] - before; got != max(1, m.span["ready"]/2) {
			t.Errorf("%dx%d: ctrl+d moved %d, want half a page (%d)", size.Width, size.Height, got, m.span["ready"]/2)
		}
		press(runeKey('G'))
		if m.sel["ready"] != 40 { // 41 ready rows: a plus the 40 fillers
			t.Errorf("%dx%d: G selected %d", size.Width, size.Height, m.sel["ready"])
		}
		press(runeKey('g'))
		if m.sel["ready"] != 0 || m.off["ready"] != 0 {
			t.Errorf("%dx%d: g must return to the top, sel %d off %d", size.Width, size.Height, m.sel["ready"], m.off["ready"])
		}
		focus := m.focus
		press(runeKey(']'))
		if m.focus == focus {
			t.Errorf("%dx%d: ] must move to the next panel", size.Width, size.Height)
		}
		press(runeKey('['))
		if m.focus != focus {
			t.Errorf("%dx%d: [ must move back, got %q", size.Width, size.Height, m.focus)
		}
	}
}

func TestDetailEndKeyGoesToBottom(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 8})
	m.show("a")
	m.View()
	m.Update(runeKey('G'))
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "/") || m.detailOff == 0 {
		t.Fatalf("G must scroll the ticket to its end, off %d:\n%s", m.detailOff, view)
	}
}

func TestDetailOrderIsStableAcrossRefreshes(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	if err := s.Mutate("kids", func() error {
		for i := range 12 {
			x := &ticket.Ticket{ID: fmt.Sprintf("k%02d", i), Title: "same priority child", Status: ticket.Open, Type: "task", Priority: 2, Parent: "ep", Created: now, Updated: now}
			if err := s.Put(x); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var first string
	for i := range 20 { // map order differs between loads; the view must not
		m := newModel(s, Options{Interval: time.Hour})
		var err error
		if m.d, err = load(s, m.l, m.o, nil); err != nil {
			t.Fatal(err)
		}
		m.Update(tea.WindowSizeMsg{Width: 60, Height: 80})
		m.show("ep")
		lines, _ := m.detailLines(m.d.a.ByID["ep"])
		view := ansi.Strip(strings.Join(lines, "\n"))
		view = view[strings.Index(view, "Relations"):]
		if i == 0 {
			first = view
		} else if view != first {
			t.Fatalf("relations reordered between refreshes:\n%s\n---\n%s", first, view)
		}
	}
}
