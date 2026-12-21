package monitor

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

func fixture(t *testing.T) *store.Store {
	t.Helper()
	s, _, err := store.InitWith(store.InitOptions{Dir: t.TempDir()})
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
		if before, _, ok := strings.Cut(l, text); ok {
			return lipgloss.Width(before), y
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
	// 20 lines stack the primary panels; 14 show one panel at a time, rows as cards
	for _, tc := range []struct {
		invert bool
		height int
	}{{false, 20}, {true, 20}, {false, 14}, {true, 14}} {
		invert := tc.invert
		m := newModel(s, Options{Interval: time.Hour, InvertScroll: invert})
		var err error
		if m.d, err = load(s, m.l, m.o, nil); err != nil {
			t.Fatal(err)
		}
		m.Update(tea.WindowSizeMsg{Width: 48, Height: tc.height})
		m.focus = "ready"
		view := ansi.Strip(m.View())
		if stacked := m.rects != nil; stacked != (tc.height == 20) {
			t.Fatalf("height %d: stacked %v", tc.height, stacked)
		}
		if tc.height == 14 && !strings.Contains(view, "Ready number 00") {
			t.Fatalf("one panel: no cards:\n%s", view)
		}
		y := 8 // inside the one panel, or the Next panel stacked below the others
		for _, r := range m.rects {
			if r.key == "ready" {
				y = r.y + 3
			}
		}
		swipe := tea.MouseMsg{X: 5, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown}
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
		press(runeKey('b'))
		if m.sel["ready"] >= 40 {
			t.Errorf("%dx%d: b must page up, selection stays at %d", size.Width, size.Height, m.sel["ready"])
		}
		press(runeKey('f'))
		if m.sel["ready"] != 40 {
			t.Errorf("%dx%d: f must page down to the end, selection %d", size.Width, size.Height, m.sel["ready"])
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

func TestInsightsPageFitsAndIsReachable(t *testing.T) {
	s := fixture(t)
	for _, size := range [][2]int{{48, 45}, {100, 30}, {202, 54}} {
		m := newModel(s, Options{Interval: time.Hour})
		var err error
		if m.d, err = load(s, m.l, m.o, nil); err != nil {
			t.Fatal(err)
		}
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		if m.tabbed() {
			// on a phone it is in the More menu
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
			x, y := at(t, m.View(), "burn-down, throughput") // the menu entry, not the header's path
			m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		} else {
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
		}
		if !m.insights {
			t.Fatalf("%v: insights page not opened", size)
		}
		view := m.View()
		lines := strings.Split(view, "\n")
		if len(lines) != size[1] {
			t.Errorf("%v: frame is %d lines", size, len(lines))
		}
		for i, l := range lines {
			if w := lipgloss.Width(l); w > size[0] {
				t.Errorf("%v: line %d is %d wide: %q", size, i, w, ansi.Strip(l))
			}
		}
		all := ansi.Strip(strings.Join(first(m.d.insightsLines(size[0])), "\n"))
		for _, want := range []string{"Burn-down", "Throughput", "Critical path · forecast", "Cumulative flow", "Lead & cycle time", "Aging work in progress", "Workload"} {
			if !strings.Contains(all, want) {
				t.Errorf("%v: page lacks %q", size, want)
			}
		}
		var sched []string
		for _, sl := range m.d.insights().Schedule {
			if sl.Critical {
				sched = append(sched, sl.T.ID)
			}
		}
		if slices.Sort(sched); strings.Join(sched, ",") != "a,b,c" {
			t.Errorf("%v: critical chain in the forecast %v, want a, b and c", size, sched)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("G")})
		m.View()
		if m.insOff == 0 && len(first(m.d.insightsLines(size[0]))) > size[1] {
			t.Errorf("%v: G did not scroll", size)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if m.insights {
			t.Errorf("%v: esc did not close the page", size)
		}
	}
}

func TestInsightsHandleEmptyStoresTinyScreensTouchAndHelp(t *testing.T) {
	empty, _, err := store.InitWith(store.InitOptions{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*store.Store{empty, fixture(t)} {
		for _, w := range []int{1, 10, 30, 48, 119, 120, 250} {
			if _, err := Frame(s, Options{}, w, 20, "insights"); err != nil {
				t.Fatalf("width %d: %v", w, err)
			}
		}
	}
	m := newModel(fixture(t), Options{Interval: time.Hour})
	if m.d, err = load(m.s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 45})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	m.View()
	m.Update(tea.MouseMsg{X: 5, Y: 10, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	if m.insOff != wheelLines {
		t.Errorf("swipe scrolled to %d, want %d", m.insOff, wheelLines)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	if !strings.Contains(m.View(), "Insights") {
		t.Error("help does not show on the insights page or does not mention it")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	x, y := at(t, m.View(), "◀ board")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.insights || m.help {
		t.Errorf("tapping ◀ board must return to the board (insights=%v help=%v)", m.insights, m.help)
	}
}

// scoped puts the fixture in scope "f1", except "a" (another team's ticket b waits on) and an
// unscoped chore; "x" of scope f2 waits on c.
func scoped(t *testing.T) *store.Store {
	s := fixture(t)
	now := time.Now().UTC()
	err := s.Mutate("scopes", func() error {
		for _, id := range []string{"ep", "a", "b", "c", "r", "z"} {
			x, err := s.Get(id)
			if err != nil {
				return err
			}
			x.Scope = "f1"
			if id == "a" {
				x.Scope = "f2"
			}
			if err := s.Put(x); err != nil {
				return err
			}
		}
		if err := s.Put(&ticket.Ticket{ID: "x", Title: "Needs our c", Status: ticket.Open, Type: "task", Priority: 2, Scope: "f2", Deps: []string{"c"}, Created: now, Updated: now}); err != nil {
			return err
		}
		return s.Put(&ticket.Ticket{ID: "chore", Title: "Unscoped chore", Status: ticket.Open, Type: "task", Priority: 0, Created: now, Updated: now})
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestScopedMonitorShowsScopeBoundaryAndToggles(t *testing.T) {
	s := scoped(t)
	o := Options{Interval: time.Hour, Scope: func() (string, string) { return "f1", "branch f1-base" }}
	for _, size := range [][2]int{{48, 45}, {100, 30}, {160, 40}, {202, 54}} {
		out, err := Frame(s, o, size[0], size[1], "")
		if err != nil {
			t.Fatal(err)
		}
		plain := ansi.Strip(out)
		if !strings.Contains(plain, "◇") || strings.Contains(plain, "Unscoped chore") {
			t.Errorf("%v: scope missing or unscoped ticket shown:\n%s", size, plain)
		}
		for i, l := range strings.Split(out, "\n") {
			if w := lipgloss.Width(l); w > size[0] {
				t.Errorf("%v: line %d is %d wide", size, i, w)
			}
		}
	}
	// the forecast follows b's dependency into f2; it must also cope with f2's work under way
	if err := s.Mutate("start a", func() error {
		x, err := s.Get("a")
		if err != nil {
			return err
		}
		x.Status = ticket.InProgress
		return s.Put(x)
	}); err != nil {
		t.Fatal(err)
	}
	ins, err := Frame(s, o, 160, 60, "insights")
	if err != nil {
		t.Fatal(err)
	}
	if p := ansi.Strip(ins); !strings.Contains(p, "◇f2") || !strings.Contains(p, "Critical path · forecast") {
		t.Errorf("scoped forecast must show f2's step:\n%s", p)
	}
	wide, _ := Frame(s, o, 202, 54, "")
	plain := ansi.Strip(wide)
	for _, want := range []string{"◇ f1 · 5 of 8 · A: all", "Boundary (2)", "we wait on (1):", "waiting on us (1):", "⟵ a◇f2", "◇f2"} {
		if !strings.Contains(plain, want) {
			t.Errorf("dashboard lacks %q:\n%s", want, plain)
		}
	}
	if !strings.Contains(plain, "Ready (0)") || strings.Contains(plain, "▶ P1 ○ a") {
		t.Errorf("ready must be computed over the whole plan (b waits on a of f2) and hide f2's a:\n%s", plain)
	}

	m := newModel(s, o)
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 45})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	x, y := at(t, m.View(), "All scopes")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if !m.d.a.View.All || m.d.a.Total != 8 || !strings.Contains(ansi.Strip(m.View()), "◇ all scopes") {
		t.Fatalf("menu entry must show all scopes: all=%v total=%d", m.d.a.View.All, m.d.a.Total)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("A")})
	if m.d.a.View.All || m.d.a.Total != 5 {
		t.Errorf("a must return to the scope")
	}

	// no scope: no hint unless the branch is unbound, and "a" does nothing
	m = newModel(s, Options{Interval: time.Hour, Scope: func() (string, string) { return "", "branch main is not bound: gtix scope <name>" }})
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 202, Height: 54})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("A")})
	if v := ansi.Strip(m.View()); !strings.Contains(v, "◇ no scope · gtix scope <name>") || !strings.Contains(v, "Unscoped chore") || m.o.All {
		t.Errorf("unbound branch:\n%s", v)
	}
}

func TestForecastFitsLongIDs(t *testing.T) {
	s, _, err := store.InitWith(store.InitOptions{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	err = s.Mutate("long ids", func() error {
		for i, id := range []string{"rp-0123456789", "rp-abcdefabcd"} {
			tk := &ticket.Ticket{ID: id, Title: "Step", Status: ticket.Open, Type: "task", Created: now, Updated: now}
			if i == 1 {
				tk.Deps, tk.Status = []string{"rp-0123456789"}, ticket.InProgress
			}
			if err := s.Put(tk); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := load(s, &store.Loader{S: s}, Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []int{46, 98, 198} {
		for _, l := range append(first(d.ganttPanel(w)), first(d.agingPanel(w))...) {
			if strings.Contains(l, "rp-") && lipgloss.Width(l) > w { // chart rows; the legend is cut by the frame
				t.Errorf("width %d: %d wide: %q", w, lipgloss.Width(l), ansi.Strip(l))
			}
		}
	}
}

func TestScopesPanelSwitchesViewAndBindsTheBranch(t *testing.T) {
	s := scoped(t)
	// binding writes the git config of the working directory: use a throwaway repository
	repo := t.TempDir()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(cfg, []byte("[user]\n\tname = t\n\temail = t@example.invalid\n[commit]\n\tgpgsign = false\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, args := range [][]string{{"init", "-q", "-b", "f1-base"}, {"commit", "-q", "--allow-empty", "-m", "x"}, {"config", "branch.f1-base.gtixScope", "f1"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	t.Chdir(repo)
	o := Options{Interval: time.Hour, Scope: func() (string, string) {
		info, _ := coderepo.CurrentScope()
		return info.Name, info.How
	}}
	m := newModel(s, o)
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 202, Height: 54})
	view := ansi.Strip(m.View())
	for _, want := range []string{"Scopes (3) · enter view · b default for ⎇f1-base", "▶ f1", "  f2", "(unscoped)", "⎇ f1-base", "blocks us 1", "waits on us 1", "◇ All tickets"} {
		if !strings.Contains(view, want) {
			t.Errorf("scopes panel lacks %q:\n%s", want, view)
		}
	}
	key := func(k string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}) }
	key("S")
	for range 10 { // move the cursor to f2
		if sc, _ := m.d.scopes(); sc.rows[m.sel["scopes"]].scope == "f2" {
			break
		}
		key("j")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	view = ansi.Strip(m.View())
	if m.d.a.View.Scope != "f2" || !strings.Contains(view, "◇ f2 · 2 of 8 · viewing, branch ◇f1") || !strings.Contains(view, "↩ branch scope") {
		t.Fatalf("enter must view f2 for the session:\n%s", view)
	}
	if info, _ := coderepo.CurrentScope(); info.Name != "f1" {
		t.Fatalf("viewing must not change the binding: %+v", info)
	}
	// choosing a scope goes back to the board, on what is next, and says what is in view
	if m.focus != "ready" || !strings.Contains(view, "now viewing ◇f2 · S to switch") {
		t.Fatalf("after choosing f2: focus %q\n%s", m.focus, view)
	}
	// S finds the cursor still on f2 although a row was added above it; b binds the branch to it
	key("S")
	if sc, _ := m.d.scopes(); sc.rows[m.sel["scopes"]].scope != "f2" {
		t.Fatalf("cursor moved off the viewed scope to %q", sc.rows[m.sel["scopes"]].scope)
	}
	key("/") // found by name, then b: the search is done with
	key("f")
	key("2")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	key("b")
	if m.o.scopeFind != "" {
		t.Fatalf("binding left the scope search %q", m.o.scopeFind)
	}
	if m.focus != "ready" {
		t.Fatalf("after binding: focus %q", m.focus)
	}
	// b on a row: All tickets clears the default, (unscoped) makes the unscoped tickets it
	bindRow := func(match func(row) bool) {
		key("S")
		sc, _ := m.d.scopes()
		for i, r := range sc.rows {
			if match(r) {
				m.sel["scopes"] = i
				key("b")
				return
			}
		}
		t.Fatalf("no such row in:\n%s", ansi.Strip(m.View()))
	}
	bindRow(func(r row) bool { return strings.Contains(ansi.Strip(r.lead), "All tickets") })
	if info, _ := coderepo.CurrentScope(); info.Name != "" || info.How != coderepo.HowNone || !strings.Contains(m.note, "has no default scope now") {
		t.Fatalf("b on All tickets: %+v note %q", info, m.note)
	}
	bindRow(func(r row) bool { return r.scope == ticket.NoScope })
	if info, _ := coderepo.CurrentScope(); info.Name != ticket.NoScope || m.d.a.View.Scope != ticket.NoScope {
		t.Fatalf("b on (unscoped): %+v view %q", info, m.d.a.View.Scope)
	}
	if sc, _ := m.d.scopes(); !slices.ContainsFunc(sc.rows, func(r row) bool {
		return r.scope == ticket.NoScope && strings.Contains(ansi.Strip(r.title), "⎇ f1-base")
	}) {
		t.Fatalf("the (unscoped) row does not show the branch bound to it:\n%s", ansi.Strip(m.View()))
	}
	m.reload()
	bindRow(func(r row) bool { return r.scope == "f2" }) // back to f2 for what follows
	if info, _ := coderepo.CurrentScope(); info.Name != "f2" || m.o.pick != nil || !strings.Contains(ansi.Strip(m.View()), "◇f2 is now the default on ⎇f1-base (gtix scope)") {
		t.Fatalf("b must bind the branch: %+v pick=%v\n%s", info, m.o.pick, ansi.Strip(m.View()))
	}

	// on a phone the panel is in the More menu, and tapping a scope views it
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 40})
	key("m")
	x, y := at(t, m.View(), "Scopes")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	x, y = at(t, m.View(), "(unscoped)")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.d.a.View.Scope != ticket.NoScope || !strings.Contains(ansi.Strip(m.View()), "◇(unscoped)") {
		t.Fatalf("tapping (unscoped) must view the unscoped tickets:\n%s", ansi.Strip(m.View()))
	}
	if m.focus != "ready" || m.rects == nil {
		t.Fatalf("tapping a scope must return to the stacked board: focus %q", m.focus)
	}
	// esc and backspace go one step back: from a panel of the More menu to the menu, from
	// the menu to the board; its ◀ back button too
	key("S")
	if view := ansi.Strip(m.View()); !strings.Contains(view, "[◀ back]") {
		t.Fatalf("no [◀ back] on the scopes panel:\n%s", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.focus != "more" {
		t.Fatalf("esc on the scopes panel: focus %q", m.focus)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if m.focus != "ready" {
		t.Fatalf("backspace on the More menu: focus %q", m.focus)
	}
	// esc, backspace and q all go one step back, from every screen; on the board, where
	// there is nothing left to go back from, the second in a row quits
	for _, back := range []tea.KeyMsg{{Type: tea.KeyEsc}, {Type: tea.KeyBackspace}, runeKey('q')} {
		press := func() tea.Cmd { _, cmd := m.Update(back); return cmd }
		for _, open := range []string{"S", "i", "?"} {
			key(open)
			if press() != nil || m.help || m.insights {
				t.Fatalf("%s back from %s quit, or stayed: help %v insights %v", back, open, m.help, m.insights)
			}
		}
		for m.focus != "ready" { // from the scopes panel: the More menu, then the board
			if press() != nil {
				t.Fatalf("%s quit on %q", back, m.focus)
			}
		}
		if press() != nil || !strings.Contains(ansi.Strip(m.View()), "[q again]") {
			t.Fatalf("one %s on the board quit, or the button does not say q again:\n%s", back, ansi.Strip(m.View()))
		}
		key("j") // any other key cancels it
		if press() != nil {
			t.Fatalf("%s, j, %s quit", back, back)
		}
		if press() == nil {
			t.Fatalf("%s twice on the board did not quit", back)
		}
		m.quitAt = time.Time{}
	}
}

// / in the scopes panel finds a scope by its name: the list narrows with every key, enter
// keeps it, enter again views the scope; esc clears it, and / elsewhere searches tickets.
func TestScopesPanelFindsAScopeByName(t *testing.T) {
	s := scoped(t)
	m := newModel(s, Options{Interval: time.Hour, Scope: func() (string, string) { return "f1", "bound" }})
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 202, Height: 54})
	key := func(k string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}) }
	special := func(k tea.KeyType) { m.Update(tea.KeyMsg{Type: k}) }
	rows := func() []string {
		sc, _ := m.d.scopes()
		var names []string
		for _, r := range sc.rows {
			names = append(names, r.scope)
		}
		return names
	}
	key("S")
	key("/")
	key("F")
	if !m.scopeTyping || m.filtering || !strings.Contains(ansi.Strip(m.View()), "find scope: F█") {
		t.Fatalf("/ in the scopes panel: typing %v filtering %v", m.scopeTyping, m.filtering)
	}
	key("2")
	if got := rows(); len(got) != 1 || got[0] != "f2" || !strings.Contains(ansi.Strip(m.View()), "Scopes (1 of 3) · /F2") {
		t.Fatalf("F2 lists %v:\n%s", got, ansi.Strip(m.View()))
	}
	key("x")
	if len(rows()) != 0 || !strings.Contains(ansi.Strip(m.View()), "no scope name contains F2x") {
		t.Fatalf("F2x lists %v", rows())
	}
	special(tea.KeyBackspace)
	special(tea.KeyEnter) // keeps the search, the keys move again
	if m.scopeTyping || m.o.scopeFind != "F2" {
		t.Fatalf("enter: typing %v find %q", m.scopeTyping, m.o.scopeFind)
	}
	m.reload() // the search outlives a reload
	if got := rows(); len(got) != 1 {
		t.Fatalf("after a reload: %v", got)
	}
	special(tea.KeyEnter) // views f2 and clears the search
	if m.d.a.View.Scope != "f2" || m.o.scopeFind != "" || m.focus != "ready" {
		t.Fatalf("enter on f2: scope %q find %q focus %q", m.d.a.View.Scope, m.o.scopeFind, m.focus)
	}
	if sc, _ := m.d.scopes(); sc.rows[m.sel["scopes"]].scope != "f2" { // S finds the cursor on it
		t.Fatalf("after choosing from a search the cursor is on %q", sc.rows[m.sel["scopes"]].scope)
	}
	// a tap ends typing the search (it stays); the [✕ filter] chip clears the ticket search,
	// not the scope search
	key("S")
	key("/")
	key("f")
	m.Update(tea.MouseMsg{X: 5, Y: 10, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	if !m.scopeTyping { // a swipe scrolls the results, the typing goes on
		t.Fatal("a swipe ended typing the scope search")
	}
	x, y := at(t, m.View(), "Ready")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.scopeTyping || m.o.scopeFind != "f" {
		t.Fatalf("a tap while typing: typing %v find %q", m.scopeTyping, m.o.scopeFind)
	}
	m.filter = "zz"
	m.focus = "scopes"
	x, y = at(t, m.View(), "✕ zz")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.filter != "" || m.o.scopeFind != "f" {
		t.Fatalf("the filter chip: filter %q scope find %q", m.filter, m.o.scopeFind)
	}
	m.focus = "scopes"
	special(tea.KeyEsc)
	m.focus = "ready"
	// esc while typing clears it; esc after enter clears it before anything else
	key("S")
	key("/")
	key("f")
	special(tea.KeyEsc)
	if m.scopeTyping || m.o.scopeFind != "" || m.focus != "scopes" {
		t.Fatalf("esc while typing: typing %v find %q focus %q", m.scopeTyping, m.o.scopeFind, m.focus)
	}
	key("/")
	key("f")
	special(tea.KeyEnter)
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc}); cmd != nil || m.o.scopeFind != "" || m.quitting() {
		t.Fatalf("esc with a scope search: find %q quitting %v", m.o.scopeFind, m.quitting())
	}
	// on a phone the footer is the search line too; / on another panel searches tickets
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 40})
	key("/")
	if !strings.Contains(ansi.Strip(m.View()), "find scope:") {
		t.Fatalf("no search line on a phone:\n%s", ansi.Strip(m.View()))
	}
	special(tea.KeyEsc)
	m.focus = "ready"
	key("/")
	if !m.filtering || m.scopeTyping {
		t.Fatalf("/ on the board: filtering %v scope typing %v", m.filtering, m.scopeTyping)
	}
}

func TestViewingAScopeFromAnUnboundBranchSaysItShowsAll(t *testing.T) {
	s := scoped(t)
	o := Options{Interval: time.Hour, Scope: func() (string, string) { return "", "branch main is not bound" }}
	m := newModel(s, o)
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 400, Height: 40}) // the header names the temp dir: long on macOS
	f2 := "f2"
	m.pickScope(&f2)
	header, _, _ := strings.Cut(ansi.Strip(m.View()), "\n")
	if !strings.Contains(header, "◇ f2 · 2 of 8 · viewing, branch: all tickets") || strings.Contains(header, "(unscoped)") {
		t.Fatalf("header: %s", header)
	}
	// back to the branch's view: every ticket, and the board says so
	m.focus, m.sel["scopes"] = "scopes", 0
	m.Update(tea.KeyMsg{Type: tea.KeyEnter}) // the first row: ↩ branch scope
	if m.focus != "ready" || m.d.a.View.Active() || !strings.Contains(ansi.Strip(m.note), "now viewing all tickets") {
		t.Fatalf("back to the branch: focus %q scope %q note %q", m.focus, m.d.a.View.Scope, ansi.Strip(m.note))
	}
}

func first[A, B any](a A, _ B) A { return a }

// The Insights page leads on: a ticket in the forecast or the aging chart opens it, a person,
// type or label of the workload panel filters the board.
func TestInsightsTapsOpenTicketsAndFilterTheBoard(t *testing.T) {
	s := fixture(t)
	c, err := s.Get("c")
	if err != nil {
		t.Fatal(err)
	}
	c.Assignee = "agent-1"
	if err := s.Mutate("assign", func() error { return s.Put(c) }); err != nil {
		t.Fatal(err)
	}
	m := newModel(s, Options{Interval: time.Hour})
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 202, Height: 120})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	tap := func(text string, dx int) {
		x, y := at(t, m.View(), text)
		m.Update(tea.MouseMsg{X: x + dx, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	}
	tap("Third step", 0) // its row in the critical path forecast
	if m.detail != "c" {
		t.Fatalf("tapping a forecast row opened %q", m.detail)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.detail != "" || !m.insights {
		t.Fatalf("back must return to the Insights page: detail %q insights %v", m.detail, m.insights)
	}
	tap("││agent-1", 2) // the workload row in the right column, not the aging chart's @agent-1
	if m.insights || m.filter != "@agent-1" {
		t.Fatalf("tapping a person: insights %v filter %q", m.insights, m.filter)
	}
	board := ansi.Strip(m.View())
	// the ready ticket "a" is not agent-1's; the critical path shows the whole chain anyway
	if !strings.Contains(board, "c Third step 0s @agent-1") || !strings.Contains(board, "nothing ready") {
		t.Fatalf("the board is not filtered to agent-1:\n%s", board)
	}
}

func TestFilterWords(t *testing.T) {
	tk := &ticket.Ticket{ID: "gt-1", Title: "Fix the UI parser", Type: "bug", Priority: 1, Assignee: "Ada", Labels: []string{"perf", "ui"}}
	for f, want := range map[string]bool{
		"": true, "parser": true, "fix parser": true, "nothing": false,
		"@ada": true, "@ad": false, "#ui": true, "#u": false, "type:bug": true, "type:task": false,
		"p1": true, "p2": false, "@ada #perf p1 parser": true, "@ada #perf p2": false,
	} {
		if got := match(tk, f); got != want {
			t.Errorf("match(%q) = %v, want %v", f, got, want)
		}
	}
}

// A search lists what it finds from every panel, status and scope in one place, first.
func TestSearchFindsTicketsInEveryPanel(t *testing.T) {
	s := fixture(t)
	for _, size := range [][2]int{{160, 40}, {60, 30}} {
		m := newModel(s, Options{Interval: time.Hour})
		var err error
		if m.d, err = load(s, m.l, m.o, nil); err != nil {
			t.Fatal(err)
		}
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
		for _, r := range "step" {
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if m.focus != "found" {
			t.Fatalf("%v: focus %q, want the search results", size, m.focus)
		}
		view := ansi.Strip(m.View())
		for _, want := range []string{"Found (3)", "First step", "Second step", "Third step", "blocked"} {
			if !strings.Contains(view, want) {
				t.Fatalf("%v: results lack %q:\n%s", size, want, view)
			}
		}
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if m.detail == "" {
			t.Fatalf("%v: enter on a result opened nothing", size)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if m.filter != "" || m.focus == "found" {
			t.Fatalf("%v: esc must clear the search: filter %q focus %q", size, m.filter, m.focus)
		}
	}
}

// The Insights page is navigated as the board is: every box is a stop (its items, or the
// title of a box without any), tab, ←/→ and the digits move between boxes, j/k between
// items, enter opens; a selection is always there and stays on screen while scrolling.
func TestInsightsKeyboardSelection(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	key := func(k tea.KeyMsg) { m.Update(k); m.View() }
	runes := func(r string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)} }
	onScreen := func(what string) {
		t.Helper()
		if m.insSel < 0 {
			t.Fatalf("%s: nothing selected", what)
		}
		if l := m.insAll[m.insSel].line; l < m.insOff || l >= m.insOff+m.insView {
			t.Fatalf("%s: selection on page line %d is off screen (offset %d)", what, l, m.insOff)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 202, Height: 40})
	key(runes("i"))
	onScreen("at first")
	if m.insSel != 0 || m.insAll[0].box != 1 || m.insAll[0].act != "" {
		t.Fatalf("at first: the burn-down's title, got %+v", m.insAll[m.insSel])
	}
	boxes := map[int]bool{}
	for _, x := range m.insAll {
		boxes[x.box] = true
	}
	if len(boxes) != 7 {
		t.Fatalf("every box is a stop: %d of 7", len(boxes))
	}
	if got := highlight("│abc def│", 1, 4); ansi.Strip(got) != "│abc def│" {
		t.Fatalf("highlight changed the text: %q", ansi.Strip(got))
	}
	key(tea.KeyMsg{Type: tea.KeyEnter}) // a title opens nothing
	if !m.insights || m.detail != "" {
		t.Fatalf("enter on a title left Insights")
	}
	// j walks every stop in page order, keeping it on screen, and stops at the end
	for i := 1; i < len(m.insAll); i++ {
		key(runes("j"))
		onScreen("j")
		if m.insSel != i {
			t.Fatalf("j %d: at %d", i, m.insSel)
		}
	}
	key(runes("j"))
	if m.insSel != len(m.insAll)-1 {
		t.Fatalf("j past the end moved to %d", m.insSel)
	}
	key(runes("k"))
	if m.insSel != len(m.insAll)-2 {
		t.Fatalf("k goes back: %d", m.insSel)
	}
	// tab and → move from box to box, to the first stop of each, and wrap; ← and shift+tab back
	key(runes("g"))
	if m.insSel != 0 || m.insOff != 0 {
		t.Fatalf("g: sel %d off %d", m.insSel, m.insOff)
	}
	for i, k := range []tea.KeyMsg{{Type: tea.KeyTab}, {Type: tea.KeyRight}, runes("l"), runes("]"), {Type: tea.KeyTab}, {Type: tea.KeyTab}, {Type: tea.KeyTab}} {
		key(k)
		want := (i+1)%len(boxes) + 1
		if got := m.insAll[m.insSel].box; got != want {
			t.Fatalf("step %d (%s): box %d, want %d", i, k, got, want)
		}
		if sel := m.insSel; sel > 0 && m.insAll[sel-1].box == m.insAll[sel].box {
			t.Fatalf("step %d stopped inside a box at %d", i, sel)
		}
		onScreen(k.String())
	}
	key(tea.KeyMsg{Type: tea.KeyShiftTab})
	if got := m.insAll[m.insSel].box; got != len(boxes) {
		t.Fatalf("shift+tab from the first box: box %d", got)
	}
	key(tea.KeyMsg{Type: tea.KeyLeft})
	if got := m.insAll[m.insSel].box; got != len(boxes)-1 {
		t.Fatalf("←: box %d", got)
	}
	// the digits jump to a box; enter opens a ticket there
	gantt := m.insAll[slices.IndexFunc(m.insAll, func(x itarget) bool { return strings.HasPrefix(x.act, "t:") })].box
	key(runes(fmt.Sprint(gantt)))
	if x := m.insAll[m.insSel]; x.box != gantt || !strings.HasPrefix(x.act, "t:") {
		t.Fatalf("%d: %+v", gantt, x)
	}
	onScreen("digit")
	want := strings.TrimPrefix(m.insAll[m.insSel].act, "t:")
	key(tea.KeyMsg{Type: tea.KeyEnter})
	if m.detail != want {
		t.Fatalf("enter opened %q, want %q", m.detail, want)
	}
	key(tea.KeyMsg{Type: tea.KeyEsc})
	// G goes to the last stop; page keys and the wheel scroll, and the selection follows
	key(runes("G"))
	if m.insSel != len(m.insAll)-1 {
		t.Fatalf("G: %d", m.insSel)
	}
	onScreen("G")
	key(runes("g"))
	key(tea.KeyMsg{Type: tea.KeyPgDown})
	if m.insOff == 0 {
		t.Fatalf("pgdown did not scroll")
	}
	onScreen("pgdown")
	m.Update(tea.MouseMsg{X: 5, Y: 10, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp})
	m.View()
	onScreen("wheel")
	// n is not a step on Insights any more; / opens the board's filter
	sel := m.insSel
	key(runes("n"))
	if m.insSel != sel || !m.insights {
		t.Fatalf("n moved the selection or left: %d", m.insSel)
	}
	key(runes("/"))
	if m.insights || !m.filtering {
		t.Fatalf("/ did not open the board's filter")
	}
}

// The monitor acts on the selected ticket through the commands: approve, review and reopen
// run at once, reject and close need a reason, actions that do not fit the status are
// refused, esc cancels, and the open ticket shows its actions as buttons.
func TestMonitorActions(t *testing.T) {
	s := fixture(t)
	var ran [][]string
	o := Options{Interval: time.Hour, Act: func(args ...string) (string, error) {
		ran = append(ran, args)
		return "", nil
	}}
	m := newModel(s, o)
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	m.View()
	keys := func(s string) {
		for _, r := range s {
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
	}
	enter := func() {
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil {
			m.Update(cmd())
		}
	}

	press := func(r rune) { // a key whose command runs at once
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		if cmd != nil {
			m.Update(cmd())
		}
	}

	m.focus = "review"
	press('a')
	if len(ran) != 1 || strings.Join(ran[0], " ") != "approve r" {
		t.Fatalf("a did not approve r at once: ran %v, ask %+v", ran, m.ask)
	}
	if m.ask != nil || !strings.Contains(m.note, "approved r") {
		t.Fatalf("after approve: ask %v note %q", m.ask, m.note)
	}

	keys("x")
	enter() // no reason
	if m.ask == nil || len(ran) != 1 || !strings.Contains(m.note, "needs a reason") {
		t.Fatalf("reject ran without a reason: %v %q", ran, m.note)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.ask != nil || len(ran) != 1 {
		t.Fatal("esc did not cancel")
	}

	m.focus = "active" // c is in progress: approve does not fit, review does
	keys("a")
	if m.ask != nil || !strings.Contains(m.note, "cannot approve") {
		t.Fatalf("approved work in progress: %q", m.note)
	}
	m.o.Act = func(args ...string) (string, error) {
		ran = append(ran, args)
		return "P2 c [in_review] Third step\ngtix: note: c: linked commit 0123456789ab is not on the current branch (main)\n", nil
	}
	press('R')
	if !strings.Contains(m.note, "is not on the current branch") {
		t.Fatalf("the command's note was dropped: %q", m.note)
	}
	if strings.Join(ran[len(ran)-1], " ") != "review c" {
		t.Fatalf("ran %v", ran)
	}

	keys("c") // recently closed: z can be reopened, not closed
	if m.focus != "closed" {
		t.Fatalf("c focused %q", m.focus)
	}
	keys("C")
	if m.ask != nil {
		t.Fatal("asked to close a closed ticket")
	}
	press('O')
	if strings.Join(ran[len(ran)-1], " ") != "reopen z" {
		t.Fatalf("ran %v", ran)
	}

	m.show("r")
	if v := m.View(); !strings.Contains(v, "[a approve]") || !strings.Contains(v, "[x reject]") || strings.Contains(v, "[O reopen]") {
		t.Fatalf("buttons of a ticket in review:\n%s", v[strings.LastIndex(v, "\n"):])
	}
	keys("C")
	if m.ask == nil || m.ask.id != "r" || !strings.Contains(m.View(), "close r · reason:") {
		t.Fatal("C in the ticket view did not ask to close it")
	}

	ro := newModel(s, Options{Interval: time.Hour}) // without Act it only shows
	ro.d = m.d
	ro.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	ro.focus = "review"
	ro.View()
	ro.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if ro.ask != nil {
		t.Fatal("a read-only monitor asked to approve")
	}
}

// n creates a ticket through the command, under the selected epic, and opens it.
func TestMonitorCreatesTickets(t *testing.T) {
	s := fixture(t)
	var ran [][]string
	m := newModel(s, Options{Interval: time.Hour, Act: func(args ...string) (string, error) {
		ran = append(ran, args)
		return "gtix: a joins scope x\na\n", nil // an id the fixture has
	}})
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	m.show("ep")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m.ask == nil || !strings.Contains(m.View(), "new ticket under ep · title:") {
		t.Fatal("n did not ask for a title")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.ask == nil || len(ran) != 0 {
		t.Fatal("created a ticket without a title")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("New work")})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(cmd())
	if len(ran) != 1 || strings.Join(ran[0], "|") != "create|New work|--parent|ep" {
		t.Fatalf("ran %q", ran)
	}
	if m.detail != "a" || !strings.Contains(m.note, "created a") {
		t.Fatalf("the new ticket is not open: %q %q", m.detail, m.note)
	}
}

// A failed action opens a popup with everything the command said; any key closes it, and
// the keys work as before. A commit that failed after the change was saved says so.
func TestMonitorActionFailurePopup(t *testing.T) {
	s := fixture(t)
	out := "gtix: saved, not committed yet (the next change or `gtix sync` commits it): git commit: exit status 128\n" +
		"git signs commits with /k: load it into your ssh-agent (ssh-add /k), then run `gtix sync`\n"
	m := newModel(s, Options{Interval: time.Hour, Act: func(args ...string) (string, error) {
		return out, errors.New("exit status 1")
	}})
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.View()
	m.focus = "review"
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	m.Update(cmd())
	v := m.View()
	if m.pop == nil || !strings.Contains(v, "approve r: saved, not committed yet") || !strings.Contains(v, "ssh-add /k") ||
		!strings.Contains(v, "any key or tap closes this") {
		t.Fatalf("no popup for the failed approve:\n%s", v)
	}
	if n := strings.Count(v, "\n") + 1; n != 40 {
		t.Fatalf("the popup changed the screen height to %d lines", n)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")}) // closes it, does not move
	if m.pop != nil || m.focus != "review" {
		t.Fatalf("a key did not close the popup: %+v", m.pop)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.detail != "r" {
		t.Fatalf("enter after the popup did not open the ticket: %q", m.detail)
	}

	m.o.Act = func(args ...string) (string, error) { return "gtix: r is closed\n", errors.New("exit status 1") }
	m.back()
	m.focus = "review"
	m.View()
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	m.Update(cmd())
	if m.pop == nil || !strings.Contains(m.View(), "approve r failed") {
		t.Fatal("no popup for a failed approve")
	}
	m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 1, Y: 1})
	if m.pop != nil {
		t.Fatal("a tap did not close the popup")
	}

	m.Update(syncDoneMsg{err: errors.New("git push: Permission denied (publickey)"), asked: true})
	if m.pop == nil || !strings.Contains(m.View(), "Permission denied") {
		t.Fatal("no popup for a failed sync")
	}
	m.pop = nil
	m.Update(syncDoneMsg{err: errors.New("git push: Permission denied (publickey)")})
	if m.pop != nil {
		t.Fatal("a periodic sync repeated the popup of the same error")
	}
}

// While an action runs, its key does nothing: a second a must not approve again, nor approve
// the ticket that moves up once the first is closed.
func TestMonitorOneActionAtATime(t *testing.T) {
	s := fixture(t)
	var ran [][]string
	m := newModel(s, Options{Interval: time.Hour, Act: func(args ...string) (string, error) {
		ran = append(ran, args)
		return "", nil
	}})
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	m.View()
	m.focus = "review"
	_, first := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	_, second := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if first == nil || second != nil || !strings.Contains(m.note, "approve r still runs") {
		t.Fatalf("a second a while the first runs: %v %q", second, m.note)
	}
	m.Update(first())
	if len(ran) != 1 || m.acting != "" {
		t.Fatalf("ran %v, acting %q", ran, m.acting)
	}
}

// The popup is drawn on the phone layout too, and keeps the screen's size.
func TestMonitorPopupOnPhone(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 30})
	m.popup(sBad, "sync failed", []string{"git push: Permission denied (publickey)"})
	v := m.View()
	if !strings.Contains(v, "sync failed") || !strings.Contains(v, "any key or tap") {
		t.Fatalf("no popup on the phone layout:\n%s", v)
	}
	for i, l := range strings.Split(v, "\n") {
		if w := ansi.StringWidth(l); w > 48 {
			t.Fatalf("line %d is %d wide:\n%s", i, w, l)
		}
	}
}

// The help page names the build, so a monitor left running across an upgrade says so.
func TestMonitorHelpShowsVersion(t *testing.T) {
	m := newModel(fixture(t), Options{Interval: time.Hour, Version: "v9.9.9"})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.help = true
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
		{"", "board", "S  scopes", "a person,"},
		{"i", "Insights", "a person,", "S  scopes"},
		{"enter", "ticket", "This ticket", "S  scopes"},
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
		if m.help || (c.open == "i") != m.insights || (c.open == "enter") != (m.detail != "") {
			t.Fatalf("after the help of the %s: help %v insights %v detail %q", c.title, m.help, m.insights, m.detail)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	}
}

// On a small screen the primary panels are stacked, full width and each as tall as its rows,
// so in progress, in review and next are all in sight: a tap opens a ticket in any of them,
// and the wheel scrolls the panel under the pointer. A screen too short for three falls back
// to one panel at a time, and the More menu still opens one panel.
func TestSmallScreenStacksThePrimaryPanels(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 40})
	view := ansi.Strip(m.View())
	for _, want := range []string{"In progress (", "In review (", "Ready (", "[Now ", "More ▾]"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in\n%s", want, view)
		}
	}
	if h := strings.Count(m.View(), "\n") + 1; h != 40 {
		t.Errorf("frame is %d lines, want 40", h)
	}
	var keys []string
	for _, r := range m.rects {
		keys = append(keys, r.key)
		if r.w != 50 {
			t.Errorf("%s is %d wide, want the full 50", r.key, r.w)
		}
		if p := m.d.panels(""); r.h > want(p[slices.IndexFunc(p, func(q panel) bool { return q.key == r.key })]) {
			t.Errorf("%s is %d tall, more than its rows need", r.key, r.h)
		}
	}
	if strings.Join(keys, ",") != "active,review,ready" {
		t.Fatalf("stacked %v", keys)
	}
	// a tap on a row of the Next panel opens that ticket and focuses the panel
	x, y := at(t, m.View(), "First step")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.detail != "a" || m.focus != "ready" {
		t.Fatalf("tap in Next: detail %q focus %q", m.detail, m.focus)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	// tab walks the stacked panels, then the More menu, which shows one panel
	m.focus = "active"
	for _, want := range []string{"review", "ready", "more"} {
		m.Update(tea.KeyMsg{Type: tea.KeyTab})
		m.View()
		if m.focus != want {
			t.Fatalf("tab: focus %q, want %q", m.focus, want)
		}
	}
	if m.rects != nil {
		t.Fatalf("the More menu is stacked: %v", m.rects)
	}
	// searching adds the Found panel on top; the footer shows the search, while typing too,
	// and an error in its place
	m.focus, m.filter = "active", "step"
	view = ansi.Strip(m.View())
	if len(m.rects) != 4 || m.rects[0].key != "found" || !strings.Contains(view, "✕ step") {
		t.Fatalf("search: %v\n%s", m.rects, view)
	}
	m.filtering = true
	if view = ansi.Strip(m.View()); !strings.Contains(view, "find: step█") {
		t.Fatalf("typing a search:\n%s", view)
	}
	m.filtering, m.filter, m.err = false, "", errors.New("the store is gone")
	if view = ansi.Strip(m.View()); !strings.Contains(view, "the store is gone") {
		t.Fatalf("error:\n%s", view)
	}
	m.err = nil
	// too short for three panels: one at a time, as before
	m.focus = "active"
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 14})
	view = ansi.Strip(m.View())
	if m.rects != nil || strings.Contains(view, "In review (") {
		t.Fatalf("a short screen stacked:\n%s", view)
	}
	// there the panel's title names the search, and moving down keeps the selected card in sight
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 10}) // wide enough for the title, too short to stack
	m.focus, m.filter = "found", "step"
	if view = ansi.Strip(m.View()); !strings.Contains(view, `filter "step"`) {
		t.Fatalf("the title does not name the search:\n%s", view)
	}
	for range 2 {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
		m.View()
	}
	if m.sel["found"] != 2 || m.off["found"] == 0 {
		t.Fatalf("j j: sel %d off %d", m.sel["found"], m.off["found"])
	}
}

// The keys no other test presses: ctrl+c, editing the search, Insights' scope, sync and
// reload, c twice, the layout and a panel number on the board.
func TestRemainingKeys(t *testing.T) {
	s := scoped(t)
	m := newModel(s, Options{Interval: time.Hour, Scope: func() (string, string) { return "f1", "bound" }})
	var err error
	if m.d, err = load(s, m.l, m.o, nil); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 202, Height: 54})
	key := func(k string) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		return cmd
	}
	special := func(k tea.KeyType) tea.Cmd { _, cmd := m.Update(tea.KeyMsg{Type: k}); return cmd }

	key("/")
	key("a")
	key("b")
	special(tea.KeyBackspace)
	if m.filter != "a" || !m.filtering {
		t.Fatalf("backspace while searching: %q %v", m.filter, m.filtering)
	}
	special(tea.KeyEsc)
	if m.filter != "" || m.filtering {
		t.Fatalf("esc while searching: %q %v", m.filter, m.filtering)
	}

	key("i")
	key("A")
	if !m.o.All || !m.insights {
		t.Fatalf("A on Insights: all %v insights %v", m.o.All, m.insights)
	}
	key("s") // this store has no git: nothing to sync, Insights stays
	key("r")
	if !m.insights {
		t.Fatal("s or r left Insights")
	}
	key("i")
	key("A")

	key("c")
	if m.focus != "closed" {
		t.Fatalf("c: focus %q", m.focus)
	}
	key("c")
	if m.focus != "ready" {
		t.Fatalf("c twice: focus %q", m.focus)
	}
	before := m.layout
	key("v")
	if m.layout == before {
		t.Fatal("v did not change the layout")
	}
	m.layout = before
	key("r")
	ps, order := m.screen()
	key("2")
	if m.focus != ps[order[1]].key {
		t.Fatalf("2: focus %q, want %q", m.focus, ps[order[1]].key)
	}
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC}); cmd == nil {
		t.Fatal("ctrl+c did not quit")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("ctrl+c returned something else than quit")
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

// Choosing a scope names the new view after what its reload said, instead of over it.
func TestScopeNoteKeepsTheReloadsWarning(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 160, 45)
	before := m.noteAt
	m.flash("1 unreadable file")
	m.backToBoard(true, before)
	if !strings.Contains(m.note, "1 unreadable file") || !strings.Contains(ansi.Strip(m.note), "now viewing all tickets") {
		t.Fatalf("note %q", ansi.Strip(m.note))
	}
	m.backToBoard(true, m.noteAt) // nothing new since: only the scope
	if strings.Contains(m.note, "unreadable") {
		t.Fatalf("an old note was repeated: %q", ansi.Strip(m.note))
	}
}

// The mouse events of no other test: a release and the right button do nothing, a tap closes
// the help, the wheel scrolls an open ticket.
func TestMouseLeftovers(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 160, 12)
	mouse := func(a tea.MouseAction, b tea.MouseButton) { m.Update(tea.MouseMsg{X: 5, Y: 5, Action: a, Button: b}) }
	focus := m.focus
	mouse(tea.MouseActionRelease, tea.MouseButtonLeft)
	mouse(tea.MouseActionPress, tea.MouseButtonRight)
	if m.focus != focus || m.detail != "" {
		t.Fatalf("a release or the right button did something: focus %q detail %q", m.focus, m.detail)
	}
	m.help = true
	mouse(tea.MouseActionPress, tea.MouseButtonLeft)
	if m.help {
		t.Fatal("a tap did not close the help")
	}
	m.show("a")
	m.View()
	mouse(tea.MouseActionPress, tea.MouseButtonWheelDown)
	if m.detailOff != wheelLines {
		t.Fatalf("the wheel scrolled the ticket to %d, want %d", m.detailOff, wheelLines)
	}
}

// The summary lines take the room there is: the counts with their names and a bar as wide as
// fits (up to 40), marks only on a phone; the first line in full when it fits, then without
// the store, then the short form. The sync state is in words.
func TestHeaderFitsTheWidth(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 160, 20)
	for _, c := range []struct {
		w          int
		has, lacks string
	}{
		{48, "○ ", "open"},
		{90, "○ ", "open"},
		{120, "○ open ", "?"},
		{300, "○ open ", "?"},
	} {
		line := ansi.Strip(m.d.countsLine(c.w))
		if lipgloss.Width(line) > c.w || !strings.Contains(line, c.has) || strings.Contains(line, c.lacks) {
			t.Errorf("width %d: %q", c.w, line)
		}
	}
	if bar := strings.Count(ansi.Strip(m.d.countsLine(300)), "█") + strings.Count(ansi.Strip(m.d.countsLine(300)), "░"); bar != 40 {
		t.Errorf("the widest bar is %d columns", bar)
	}
	for _, w := range []int{30, 48, 80, 200} {
		head := strings.Split(ansi.Strip(m.d.compactHeader(w)), "\n")
		if lipgloss.Width(head[0]) > w || lipgloss.Width(head[1]) > w {
			t.Errorf("width %d: header overflows:\n%s", w, strings.Join(head, "\n"))
		}
	}
	if head := ansi.Strip(m.d.compactHeader(300)); !strings.Contains(head, "plain store") {
		t.Errorf("a wide short screen must show the full first line:\n%s", head)
	}
	for _, c := range []struct {
		a, b  int
		short bool
		want  string
	}{
		{0, 0, false, "in sync"}, {0, 0, true, "in sync"}, {2, 0, false, "↑2 to push"},
		{0, 3, false, "↓3 to pull"}, {2, 3, false, "↑2 to push · ↓3 to pull"}, {2, 3, true, "↑2↓3"},
	} {
		if got := ansi.Strip(aheadBehind(c.a, c.b, c.short)); got != c.want {
			t.Errorf("aheadBehind(%d, %d, %v) = %q, want %q", c.a, c.b, c.short, got, c.want)
		}
	}
	if got := firstFit(3, "long", "toolong"); got != "toolong" {
		t.Errorf("firstFit with nothing fitting: %q", got)
	}
}

// The tabs have their full names when the whole bar fits, the short ones on a phone.
func TestTabsNamedInFullWhenTheyFit(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 160, 20) // short: the tabbed layout, but wide
	if v := ansi.Strip(m.View()); !strings.Contains(v, "[In progress ") || !strings.Contains(v, "[Ready · next ") {
		t.Fatalf("wide tabs:\n%s", v)
	}
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 40})
	if v := ansi.Strip(m.View()); !strings.Contains(v, "[Now ") || strings.Contains(v, "[In progress") {
		t.Fatalf("phone tabs:\n%s", v)
	}
}
