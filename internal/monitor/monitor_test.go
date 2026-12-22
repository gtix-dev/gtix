package monitor

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	return fixtureAt(t, time.Now().UTC())
}

// fixtureAt is the fixture with every time at now: the golden frames pin it.
func fixtureAt(t *testing.T, now time.Time) *store.Store {
	t.Helper()
	return fixtureIn(t, t.TempDir(), now)
}

// fixtureIn is the fixture in the directory dir.
func fixtureIn(t *testing.T, dir string, now time.Time) *store.Store {
	t.Helper()
	s, _, err := store.InitWith(store.InitOptions{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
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
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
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
	if m.board.focus != "active" { // Now, Review, Next on every screen: In progress first
		t.Fatalf("initial focus = %q", m.board.focus)
	}

	send(tea.KeyMsg{Type: tea.KeyEnter})
	if m.ticket.id != "c" || !strings.Contains(ansi.Strip(m.View()), "halfway") {
		t.Fatalf("enter on In progress should open c, got %q", m.ticket.id)
	}
	send(tea.KeyMsg{Type: tea.KeyEsc})
	if m.ticket.id != "" {
		t.Fatal("esc should close the detail view")
	}

	send(keys("/second")...)
	send(tea.KeyMsg{Type: tea.KeyEnter})
	view = ansi.Strip(m.View())
	if !strings.Contains(view, "Second step") || strings.Contains(view, "Awaiting review") {
		t.Errorf("filter not applied:\n%s", view)
	}
	send(tea.KeyMsg{Type: tea.KeyEsc})
	if m.board.filter != "" {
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
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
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

func TestPhoneLayoutUsesTabsCardsAndMenu(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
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
	if !strings.Contains(ansi.Strip(view), "[Now 1]") || m.board.focus != "active" {
		t.Fatalf("phone layout must open on the Now tab:\n%s", ansi.Strip(view))
	}
	// The long title wraps onto the card instead of being cut at the first line.
	tap("Next 1")
	if m.board.focus != "ready" || !strings.Contains(ansi.Strip(m.View()), "long title long title") {
		t.Fatalf("Next tab: focus=%q\n%s", m.board.focus, ansi.Strip(m.View()))
	}
	tap("First step")
	if m.ticket.id != "a" {
		t.Fatalf("one tap must open the card, detail=%q", m.ticket.id)
	}
	// In the detail view, relations are links: a blocks b; tapping b opens it, back returns.
	view = ansi.Strip(m.View())
	for _, want := range []string{"OPEN", "Relations", "blocks", "parent", "Big epic"} {
		if !strings.Contains(view, want) {
			t.Errorf("detail lacks %q:\n%s", want, view)
		}
	}
	tap("Second step")
	if m.ticket.id != "b" {
		t.Fatalf("tapping a relation must open it, detail=%q", m.ticket.id)
	}
	tap("◀ a")
	if m.ticket.id != "a" {
		t.Fatalf("back must return to the previous ticket, detail=%q", m.ticket.id)
	}
	tap("◀ back")
	tap("More")
	if m.board.focus != "more" {
		t.Fatalf("More tab: focus=%q", m.board.focus)
	}
	tap("Epics")
	if m.board.focus != "epics" || !strings.Contains(ansi.Strip(m.View()), "[Epics ▾]") {
		t.Fatalf("menu entry must open its panel and name the tab, focus=%q\n%s", m.board.focus, ansi.Strip(m.View()))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.board.focus != "more" {
		t.Fatalf("esc on a secondary panel must return to the menu, focus=%q", m.board.focus)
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
		if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
			t.Fatal(err)
		}
		m.Update(tea.WindowSizeMsg{Width: 48, Height: tc.height})
		m.board.focus = "ready"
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
		if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
			t.Fatal(err)
		}
		m.Update(size)
		m.board.focus = "ready"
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
			sel, off, span := m.list("ready").sel, m.list("ready").off, m.list("ready").span
			if mg := m.margin(span); sel > off+span-1-mg {
				t.Fatalf("%dx%d: selection %d within %d of the viewport edge (off %d, span %d)", size.Width, size.Height, sel, mg, off, span)
			}
		}
		before := m.list("ready").sel
		press(tea.KeyMsg{Type: tea.KeyCtrlD})
		if got := m.list("ready").sel - before; got != max(1, m.list("ready").span/2) {
			t.Errorf("%dx%d: ctrl+d moved %d, want half a page (%d)", size.Width, size.Height, got, m.list("ready").span/2)
		}
		press(runeKey('G'))
		if m.list("ready").sel != 40 { // 41 ready rows: a plus the 40 fillers
			t.Errorf("%dx%d: G selected %d", size.Width, size.Height, m.list("ready").sel)
		}
		press(runeKey('b'))
		if m.list("ready").sel >= 40 {
			t.Errorf("%dx%d: b must page up, selection stays at %d", size.Width, size.Height, m.list("ready").sel)
		}
		press(runeKey('f'))
		if m.list("ready").sel != 40 {
			t.Errorf("%dx%d: f must page down to the end, selection %d", size.Width, size.Height, m.list("ready").sel)
		}
		press(runeKey('g'))
		if m.list("ready").sel != 0 || m.list("ready").off != 0 {
			t.Errorf("%dx%d: g must return to the top, sel %d off %d", size.Width, size.Height, m.list("ready").sel, m.list("ready").off)
		}
		focus := m.board.focus
		press(runeKey(']'))
		if m.board.focus == focus {
			t.Errorf("%dx%d: ] must move to the next panel", size.Width, size.Height)
		}
		press(runeKey('['))
		if m.board.focus != focus {
			t.Errorf("%dx%d: [ must move back, got %q", size.Width, size.Height, m.board.focus)
		}
	}
}

func TestDetailEndKeyGoesToBottom(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 8})
	m.show("a")
	m.View()
	m.Update(runeKey('G'))
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "/") || m.ticket.off == 0 {
		t.Fatalf("G must scroll the ticket to its end, off %d:\n%s", m.ticket.off, view)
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
		if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
			t.Fatal(err)
		}
		m.Update(tea.WindowSizeMsg{Width: 60, Height: 80})
		m.show("ep")
		lines := ticketDoc(m.d, "ep", m.w).out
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
		if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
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
		if !m.ins.on {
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
		if m.ins.off == 0 && len(first(m.d.insightsLines(size[0]))) > size[1] {
			t.Errorf("%v: G did not scroll", size)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if m.ins.on {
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
	if m.d, err = load(m.s, m.l, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 45})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	m.View()
	m.Update(tea.MouseMsg{X: 5, Y: 10, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	if m.ins.off != wheelLines {
		t.Errorf("swipe scrolled to %d, want %d", m.ins.off, wheelLines)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	if !strings.Contains(m.View(), "Insights") {
		t.Error("help does not show on the insights page or does not mention it")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	x, y := at(t, m.View(), "◀ board")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.ins.on || m.chrome.help {
		t.Errorf("tapping ◀ board must return to the board (insights=%v help=%v)", m.ins.on, m.chrome.help)
	}
}

// scoped puts the fixture in scope "f1", except "a" (another team's ticket b waits on) and an
// unscoped chore; "x" of scope f2 waits on c.
func scoped(t *testing.T) *store.Store {
	t.Helper()
	return scopedAt(t, time.Now().UTC())
}

// scopedAt is the scoped fixture with every time at now.
func scopedAt(t *testing.T, now time.Time) *store.Store {
	t.Helper()
	return scopedIn(t, t.TempDir(), now)
}

// scopedIn is the scoped fixture in the directory dir.
func scopedIn(t *testing.T, dir string, now time.Time) *store.Store {
	t.Helper()
	s := fixtureIn(t, dir, now)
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
	o := Options{Interval: time.Hour, Scope: func() Origin { return Origin{Name: "f1", Text: "branch f1-base"} }}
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
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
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
	m = newModel(s, Options{Interval: time.Hour, Scope: func() Origin {
		return Origin{Name: "", How: coderepo.HowUnbound, Text: "branch main is not bound: gtix scope <name>"}
	}})
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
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
	d, err := load(s, &store.Loader{S: s}, Options{}, prefs{})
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
	o := Options{Interval: time.Hour, Scope: func() Origin {
		info, _ := coderepo.CurrentScope()
		return Origin{Name: info.Name, How: info.How, Text: string(info.How)}
	}}
	m := newModel(s, o)
	var err error
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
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
		if sc, _ := m.d.scopes(m.prefs.scopeFind); sc.rows[m.list("scopes").sel].scope == "f2" {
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
	if m.board.focus != "ready" || !strings.Contains(view, "now viewing ◇f2 · S to switch") {
		t.Fatalf("after choosing f2: focus %q\n%s", m.board.focus, view)
	}
	// S finds the cursor still on f2 although a row was added above it; b binds the branch to it
	key("S")
	if sc, _ := m.d.scopes(m.prefs.scopeFind); sc.rows[m.list("scopes").sel].scope != "f2" {
		t.Fatalf("cursor moved off the viewed scope to %q", sc.rows[m.list("scopes").sel].scope)
	}
	key("/") // found by name, then b: the search is done with
	key("f")
	key("2")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	key("b")
	if m.prefs.scopeFind != "" {
		t.Fatalf("binding left the scope search %q", m.prefs.scopeFind)
	}
	if m.board.focus != "ready" {
		t.Fatalf("after binding: focus %q", m.board.focus)
	}
	// b on a row: All tickets clears the default, (unscoped) makes the unscoped tickets it
	bindRow := func(match func(row) bool) {
		key("S")
		sc, _ := m.d.scopes(m.prefs.scopeFind)
		for i, r := range sc.rows {
			if match(r) {
				m.list("scopes").sel = i
				key("b")
				return
			}
		}
		t.Fatalf("no such row in:\n%s", ansi.Strip(m.View()))
	}
	bindRow(func(r row) bool { return strings.Contains(ansi.Strip(r.lead), "All tickets") })
	if info, _ := coderepo.CurrentScope(); info.Name != "" || info.How != coderepo.HowNone || !strings.Contains(m.chrome.note, "has no default scope now") {
		t.Fatalf("b on All tickets: %+v note %q", info, m.chrome.note)
	}
	bindRow(func(r row) bool { return r.scope == ticket.NoScope })
	if info, _ := coderepo.CurrentScope(); info.Name != ticket.NoScope || m.d.a.View.Scope != ticket.NoScope {
		t.Fatalf("b on (unscoped): %+v view %q", info, m.d.a.View.Scope)
	}
	if sc, _ := m.d.scopes(m.prefs.scopeFind); !slices.ContainsFunc(sc.rows, func(r row) bool {
		return r.scope == ticket.NoScope && strings.Contains(ansi.Strip(r.title), "⎇ f1-base")
	}) {
		t.Fatalf("the (unscoped) row does not show the branch bound to it:\n%s", ansi.Strip(m.View()))
	}
	m.reload()
	bindRow(func(r row) bool { return r.scope == "f2" }) // back to f2 for what follows
	if info, _ := coderepo.CurrentScope(); info.Name != "f2" || m.prefs.pick != nil || !strings.Contains(ansi.Strip(m.View()), "◇f2 is now the default on ⎇f1-base (gtix scope)") {
		t.Fatalf("b must bind the branch: %+v pick=%v\n%s", info, m.prefs.pick, ansi.Strip(m.View()))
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
	if m.board.focus != "ready" || m.chrome.rects == nil {
		t.Fatalf("tapping a scope must return to the stacked board: focus %q", m.board.focus)
	}
	// esc and backspace go one step back: from a panel of the More menu to the menu, from
	// the menu to the board; its ◀ back button too
	key("S")
	if view := ansi.Strip(m.View()); !strings.Contains(view, "[◀ back]") {
		t.Fatalf("no [◀ back] on the scopes panel:\n%s", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.board.focus != "more" {
		t.Fatalf("esc on the scopes panel: focus %q", m.board.focus)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if m.board.focus != "ready" {
		t.Fatalf("backspace on the More menu: focus %q", m.board.focus)
	}
	// esc, backspace and q all go one step back, from every screen; on the board, where
	// there is nothing left to go back from, the second in a row quits
	for _, back := range []tea.KeyMsg{{Type: tea.KeyEsc}, {Type: tea.KeyBackspace}, runeKey('q')} {
		press := func() tea.Cmd { _, cmd := m.Update(back); return cmd }
		for _, open := range []string{"S", "i", "?"} {
			key(open)
			if press() != nil || m.chrome.help || m.ins.on {
				t.Fatalf("%s back from %s quit, or stayed: help %v insights %v", back, open, m.chrome.help, m.ins.on)
			}
		}
		for m.board.focus != "ready" { // from the scopes panel: the More menu, then the board
			if press() != nil {
				t.Fatalf("%s quit on %q", back, m.board.focus)
			}
		}
		if press() != nil || !strings.Contains(ansi.Strip(m.View()), "[q again]") {
			t.Fatalf("one %s on the board quit, or the button does not say q again:\n%s", back, ansi.Strip(m.View()))
		}
		key("g") // any other key cancels it
		if press() != nil {
			t.Fatalf("%s, j, %s quit", back, back)
		}
		if press() == nil {
			t.Fatalf("%s twice on the board did not quit", back)
		}
		m.chrome.quitAt = time.Time{}
	}
}

// / in the scopes panel finds a scope by its name: the list narrows with every key, enter
// keeps it, enter again views the scope; esc clears it, and / elsewhere searches tickets.
func TestScopesPanelFindsAScopeByName(t *testing.T) {
	s := scoped(t)
	m := newModel(s, Options{Interval: time.Hour, Scope: func() Origin { return Origin{Name: "f1", How: coderepo.HowBound, Text: "bound"} }})
	var err error
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 202, Height: 54})
	key := func(k string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}) }
	special := func(k tea.KeyType) { m.Update(tea.KeyMsg{Type: k}) }
	rows := func() []string {
		sc, _ := m.d.scopes(m.prefs.scopeFind)
		var names []string
		for _, r := range sc.rows {
			names = append(names, r.scope)
		}
		return names
	}
	key("S")
	key("/")
	key("F")
	if !m.board.scopeTyping || m.board.filtering || !strings.Contains(ansi.Strip(m.View()), "find scope: F█") {
		t.Fatalf("/ in the scopes panel: typing %v filtering %v", m.board.scopeTyping, m.board.filtering)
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
	if m.board.scopeTyping || m.prefs.scopeFind != "F2" {
		t.Fatalf("enter: typing %v find %q", m.board.scopeTyping, m.prefs.scopeFind)
	}
	m.reload() // the search outlives a reload
	if got := rows(); len(got) != 1 {
		t.Fatalf("after a reload: %v", got)
	}
	special(tea.KeyEnter) // views f2 and clears the search
	if m.d.a.View.Scope != "f2" || m.prefs.scopeFind != "" || m.board.focus != "ready" {
		t.Fatalf("enter on f2: scope %q find %q focus %q", m.d.a.View.Scope, m.prefs.scopeFind, m.board.focus)
	}
	if sc, _ := m.d.scopes(m.prefs.scopeFind); sc.rows[m.list("scopes").sel].scope != "f2" { // S finds the cursor on it
		t.Fatalf("after choosing from a search the cursor is on %q", sc.rows[m.list("scopes").sel].scope)
	}
	// a tap ends typing the search (it stays); the [✕ filter] chip clears the ticket search,
	// not the scope search
	key("S")
	key("/")
	key("f")
	m.Update(tea.MouseMsg{X: 5, Y: 10, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	if !m.board.scopeTyping { // a swipe scrolls the results, the typing goes on
		t.Fatal("a swipe ended typing the scope search")
	}
	x, y := at(t, m.View(), "Ready")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.board.scopeTyping || m.prefs.scopeFind != "f" {
		t.Fatalf("a tap while typing: typing %v find %q", m.board.scopeTyping, m.prefs.scopeFind)
	}
	m.board.filter = "zz"
	m.board.focus = "scopes"
	x, y = at(t, m.View(), "✕ zz")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.board.filter != "" || m.prefs.scopeFind != "f" {
		t.Fatalf("the filter chip: filter %q scope find %q", m.board.filter, m.prefs.scopeFind)
	}
	m.board.focus = "scopes"
	special(tea.KeyEsc)
	m.board.focus = "ready"
	// esc while typing clears it; esc after enter clears it before anything else
	key("S")
	key("/")
	key("f")
	special(tea.KeyEsc)
	if m.board.scopeTyping || m.prefs.scopeFind != "" || m.board.focus != "scopes" {
		t.Fatalf("esc while typing: typing %v find %q focus %q", m.board.scopeTyping, m.prefs.scopeFind, m.board.focus)
	}
	key("/")
	key("f")
	special(tea.KeyEnter)
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc}); cmd != nil || m.prefs.scopeFind != "" || m.quitting() {
		t.Fatalf("esc with a scope search: find %q quitting %v", m.prefs.scopeFind, m.quitting())
	}
	// on a phone the footer is the search line too; / on another panel searches tickets
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 40})
	key("/")
	if !strings.Contains(ansi.Strip(m.View()), "find scope:") {
		t.Fatalf("no search line on a phone:\n%s", ansi.Strip(m.View()))
	}
	special(tea.KeyEsc)
	m.board.focus = "ready"
	key("/")
	if !m.board.filtering || m.board.scopeTyping {
		t.Fatalf("/ on the board: filtering %v scope typing %v", m.board.filtering, m.board.scopeTyping)
	}
}

func TestViewingAScopeFromAnUnboundBranchSaysItShowsAll(t *testing.T) {
	s := scoped(t)
	o := Options{Interval: time.Hour, Scope: func() Origin { return Origin{Name: "", How: coderepo.HowUnbound, Text: "branch main is not bound"} }}
	m := newModel(s, o)
	var err error
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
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
	m.board.focus, m.list("scopes").sel = "scopes", 0
	m.Update(tea.KeyMsg{Type: tea.KeyEnter}) // the first row: ↩ branch scope
	if m.board.focus != "ready" || m.d.a.View.Active() || !strings.Contains(ansi.Strip(m.chrome.note), "now viewing all tickets") {
		t.Fatalf("back to the branch: focus %q scope %q note %q", m.board.focus, m.d.a.View.Scope, ansi.Strip(m.chrome.note))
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
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 202, Height: 120})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	tap := func(text string, dx int) {
		x, y := at(t, m.View(), text)
		m.Update(tea.MouseMsg{X: x + dx, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	}
	tap("Third step", 0) // its row in the critical path forecast
	if m.ticket.id != "c" {
		t.Fatalf("tapping a forecast row opened %q", m.ticket.id)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.ticket.id != "" || !m.ins.on {
		t.Fatalf("back must return to the Insights page: detail %q insights %v", m.ticket.id, m.ins.on)
	}
	tap("││agent-1", 2) // the workload row in the right column, not the aging chart's @agent-1
	if m.ins.on || m.board.filter != "@agent-1" {
		t.Fatalf("tapping a person: insights %v filter %q", m.ins.on, m.board.filter)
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
		if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
			t.Fatal(err)
		}
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
		for _, r := range "step" {
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if m.board.focus != "found" {
			t.Fatalf("%v: focus %q, want the search results", size, m.board.focus)
		}
		view := ansi.Strip(m.View())
		for _, want := range []string{"Found (3)", "First step", "Second step", "Third step", "blocked"} {
			if !strings.Contains(view, want) {
				t.Fatalf("%v: results lack %q:\n%s", size, want, view)
			}
		}
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if m.ticket.id == "" {
			t.Fatalf("%v: enter on a result opened nothing", size)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if m.board.filter != "" || m.board.focus == "found" {
			t.Fatalf("%v: esc must clear the search: filter %q focus %q", size, m.board.filter, m.board.focus)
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
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	key := func(k tea.KeyMsg) { m.Update(k); m.View() }
	runes := func(r string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)} }
	onScreen := func(what string) {
		t.Helper()
		if m.ins.sel < 0 {
			t.Fatalf("%s: nothing selected", what)
		}
		if l := m.ins.all[m.ins.sel].line; l < m.ins.off || l >= m.ins.off+m.ins.view {
			t.Fatalf("%s: selection on page line %d is off screen (offset %d)", what, l, m.ins.off)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 202, Height: 40})
	key(runes("i"))
	onScreen("at first")
	if m.ins.sel != 0 || m.ins.all[0].box != 1 || !m.ins.all[0].act.none() {
		t.Fatalf("at first: the burn-down's title, got %+v", m.ins.all[m.ins.sel])
	}
	boxes := map[int]bool{}
	for _, x := range m.ins.all {
		boxes[x.box] = true
	}
	if len(boxes) != 7 {
		t.Fatalf("every box is a stop: %d of 7", len(boxes))
	}
	if got := cursorRange("│abc def│", 1, 4); ansi.Strip(got) != "│abc def│" {
		t.Fatalf("highlight changed the text: %q", ansi.Strip(got))
	}
	key(tea.KeyMsg{Type: tea.KeyEnter}) // a title opens nothing
	if !m.ins.on || m.ticket.id != "" {
		t.Fatalf("enter on a title left Insights")
	}
	// j walks every stop in page order, keeping it on screen, and stops at the end
	for i := 1; i < len(m.ins.all); i++ {
		key(runes("j"))
		onScreen("j")
		if m.ins.sel != i {
			t.Fatalf("j %d: at %d", i, m.ins.sel)
		}
	}
	key(runes("j"))
	if m.ins.sel != len(m.ins.all)-1 {
		t.Fatalf("j past the end moved to %d", m.ins.sel)
	}
	key(runes("k"))
	if m.ins.sel != len(m.ins.all)-2 {
		t.Fatalf("k goes back: %d", m.ins.sel)
	}
	// tab and → move from box to box, to the first stop of each, and wrap; ← and shift+tab back
	key(runes("g"))
	if m.ins.sel != 0 || m.ins.off != 0 {
		t.Fatalf("g: sel %d off %d", m.ins.sel, m.ins.off)
	}
	for i, k := range []tea.KeyMsg{{Type: tea.KeyTab}, {Type: tea.KeyRight}, runes("l"), runes("]"), {Type: tea.KeyTab}, {Type: tea.KeyTab}, {Type: tea.KeyTab}} {
		key(k)
		want := (i+1)%len(boxes) + 1
		if got := m.ins.all[m.ins.sel].box; got != want {
			t.Fatalf("step %d (%s): box %d, want %d", i, k, got, want)
		}
		if sel := m.ins.sel; sel > 0 && m.ins.all[sel-1].box == m.ins.all[sel].box {
			t.Fatalf("step %d stopped inside a box at %d", i, sel)
		}
		onScreen(k.String())
	}
	key(tea.KeyMsg{Type: tea.KeyShiftTab})
	if got := m.ins.all[m.ins.sel].box; got != len(boxes) {
		t.Fatalf("shift+tab from the first box: box %d", got)
	}
	key(tea.KeyMsg{Type: tea.KeyLeft})
	if got := m.ins.all[m.ins.sel].box; got != len(boxes)-1 {
		t.Fatalf("←: box %d", got)
	}
	// the digits jump to a box; enter opens a ticket there
	gantt := m.ins.all[slices.IndexFunc(m.ins.all, func(x itarget) bool { return x.act.kind == doTicket })].box
	key(runes(fmt.Sprint(gantt)))
	if x := m.ins.all[m.ins.sel]; x.box != gantt || x.act.kind != doTicket {
		t.Fatalf("%d: %+v", gantt, x)
	}
	onScreen("digit")
	want := m.ins.all[m.ins.sel].act.id
	key(tea.KeyMsg{Type: tea.KeyEnter})
	if m.ticket.id != want {
		t.Fatalf("enter opened %q, want %q", m.ticket.id, want)
	}
	key(tea.KeyMsg{Type: tea.KeyEsc})
	// G goes to the last stop; page keys and the wheel scroll, and the selection follows
	key(runes("G"))
	if m.ins.sel != len(m.ins.all)-1 {
		t.Fatalf("G: %d", m.ins.sel)
	}
	onScreen("G")
	key(runes("g"))
	key(tea.KeyMsg{Type: tea.KeyPgDown})
	if m.ins.off == 0 {
		t.Fatalf("pgdown did not scroll")
	}
	onScreen("pgdown")
	m.Update(tea.MouseMsg{X: 5, Y: 10, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp})
	m.View()
	onScreen("wheel")
	// n is not a step on Insights any more; / opens the board's filter
	sel := m.ins.sel
	key(runes("n"))
	if m.ins.sel != sel || !m.ins.on {
		t.Fatalf("n moved the selection or left: %d", m.ins.sel)
	}
	key(runes("/"))
	if m.ins.on || !m.board.filtering {
		t.Fatalf("/ did not open the board's filter")
	}
}

// The monitor acts on the selected ticket through the commands: approve, review and reopen
// run at once, reject and close need a reason, actions that do not fit the status are
// refused, esc cancels, and the open ticket shows its actions as buttons.
func TestMonitorActions(t *testing.T) {
	s := fixture(t)
	var ran [][]string
	o := Options{Interval: time.Hour, Act: func(args ...string) (ActResult, error) {
		ran = append(ran, args)
		return ActResult{}, nil
	}}
	m := newModel(s, o)
	var err error
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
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

	m.board.focus = "review"
	press('a')
	if len(ran) != 1 || strings.Join(ran[0], " ") != "approve r" {
		t.Fatalf("a did not approve r at once: ran %v, ask %+v", ran, m.act.ask)
	}
	if m.act.ask != nil || !strings.Contains(m.chrome.note, "approved r") {
		t.Fatalf("after approve: ask %v note %q", m.act.ask, m.chrome.note)
	}

	keys("x")
	enter() // no reason
	if m.act.ask == nil || len(ran) != 1 || !strings.Contains(m.chrome.note, "needs a reason") {
		t.Fatalf("reject ran without a reason: %v %q", ran, m.chrome.note)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.act.ask != nil || len(ran) != 1 {
		t.Fatal("esc did not cancel")
	}

	m.board.focus = "active" // c is in progress: approve does not fit, review does
	keys("a")
	if m.act.ask != nil || !strings.Contains(m.chrome.note, "cannot approve") {
		t.Fatalf("approved work in progress: %q", m.chrome.note)
	}
	m.o.Act = func(args ...string) (ActResult, error) { // what the CLI reads from review's output (cli: TestActResult)
		ran = append(ran, args)
		return ActResult{Out: "P2 c [in_review] Third step\ngtix: note: c: linked commit 0123456789ab is not on the current branch (main)\n",
			Notes: []string{"c: linked commit 0123456789ab is not on the current branch (main)"}}, nil
	}
	press('R')
	if !strings.Contains(m.chrome.note, "is not on the current branch") {
		t.Fatalf("the command's note was dropped: %q", m.chrome.note)
	}
	if strings.Join(ran[len(ran)-1], " ") != "review c" {
		t.Fatalf("ran %v", ran)
	}

	keys("c") // recently closed: z can be reopened, not closed
	if m.board.focus != "closed" {
		t.Fatalf("c focused %q", m.board.focus)
	}
	keys("C")
	if m.act.ask != nil {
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
	if m.act.ask == nil || m.act.ask.id != "r" || !strings.Contains(m.View(), "close r · reason:") {
		t.Fatal("C in the ticket view did not ask to close it")
	}

	ro := newModel(s, Options{Interval: time.Hour}) // without Act it only shows
	ro.d = m.d
	ro.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	ro.board.focus = "review"
	ro.View()
	ro.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if ro.act.ask != nil {
		t.Fatal("a read-only monitor asked to approve")
	}
}

// n creates a ticket through the command, under the selected epic, and opens it.
func TestMonitorCreatesTickets(t *testing.T) {
	s := fixture(t)
	var ran [][]string
	m := newModel(s, Options{Interval: time.Hour, Act: func(args ...string) (ActResult, error) {
		ran = append(ran, args)
		return ActResult{Out: "gtix: a joins scope x\na\n", CreatedID: "a"}, nil // an id the fixture has
	}})
	var err error
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	m.show("ep")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m.act.ask == nil || !strings.Contains(m.View(), "new ticket under ep · title:") {
		t.Fatal("n did not ask for a title")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.act.ask == nil || len(ran) != 0 {
		t.Fatal("created a ticket without a title")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("New work")})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(cmd())
	if len(ran) != 1 || strings.Join(ran[0], "|") != "create|--parent|ep|--|New work" {
		t.Fatalf("ran %q", ran)
	}
	if m.ticket.id != "a" || !strings.Contains(m.chrome.note, "created a") {
		t.Fatalf("the new ticket is not open: %q %q", m.ticket.id, m.chrome.note)
	}
}

// A failed action opens a popup with everything the command said; any key closes it, and
// the keys work as before. A commit that failed after the change was saved says so.
func TestMonitorActionFailurePopup(t *testing.T) {
	s := fixture(t)
	out := "gtix: saved, not committed yet (the next change or `gtix sync` commits it): git commit: exit status 128\n" +
		"git signs commits with /k: load it into your ssh-agent (ssh-add /k), then run `gtix sync`\n"
	m := newModel(s, Options{Interval: time.Hour, Act: func(args ...string) (ActResult, error) {
		return ActResult{Out: out, Saved: true}, errors.New("exit status 1")
	}})
	var err error
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.View()
	m.board.focus = "review"
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	m.Update(cmd())
	v := m.View()
	if m.chrome.pop == nil || !strings.Contains(v, "approve r: saved, not committed yet") || !strings.Contains(v, "ssh-add /k") ||
		!strings.Contains(v, "any key or tap closes this") {
		t.Fatalf("no popup for the failed approve:\n%s", v)
	}
	if n := strings.Count(v, "\n") + 1; n != 40 {
		t.Fatalf("the popup changed the screen height to %d lines", n)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")}) // closes it, does not move
	if m.chrome.pop != nil || m.board.focus != "review" {
		t.Fatalf("a key did not close the popup: %+v", m.chrome.pop)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.ticket.id != "r" {
		t.Fatalf("enter after the popup did not open the ticket: %q", m.ticket.id)
	}

	m.o.Act = func(args ...string) (ActResult, error) {
		return ActResult{Out: "gtix: r is closed\n"}, errors.New("exit status 1")
	}
	m.back()
	m.board.focus = "review"
	m.View()
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	m.Update(cmd())
	if m.chrome.pop == nil || !strings.Contains(m.View(), "approve r failed") {
		t.Fatal("no popup for a failed approve")
	}
	m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 1, Y: 1})
	if m.chrome.pop != nil {
		t.Fatal("a tap did not close the popup")
	}

	m.Update(syncDoneMsg{err: errors.New("git push: Permission denied (publickey)"), asked: true})
	if m.chrome.pop == nil || !strings.Contains(m.View(), "Permission denied") {
		t.Fatal("no popup for a failed sync")
	}
	m.chrome.pop = nil
	m.Update(syncDoneMsg{err: errors.New("git push: Permission denied (publickey)")})
	if m.chrome.pop != nil {
		t.Fatal("a periodic sync repeated the popup of the same error")
	}
}

// While an action runs, its key does nothing: a second a must not approve again, nor approve
// the ticket that moves up once the first is closed.
func TestMonitorOneActionAtATime(t *testing.T) {
	s := fixture(t)
	var ran [][]string
	m := newModel(s, Options{Interval: time.Hour, Act: func(args ...string) (ActResult, error) {
		ran = append(ran, args)
		return ActResult{}, nil
	}})
	var err error
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	m.View()
	m.board.focus = "review"
	_, first := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	_, second := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if first == nil || second != nil || !strings.Contains(m.chrome.note, "approve r still runs") {
		t.Fatalf("a second a while the first runs: %v %q", second, m.chrome.note)
	}
	m.Update(first())
	if len(ran) != 1 || m.act.running != "" {
		t.Fatalf("ran %v, acting %q", ran, m.act.running)
	}
}

// The popup is drawn on the phone layout too, and keeps the screen's size.
func TestMonitorPopupOnPhone(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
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
	m.chrome.help = true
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
		if m.chrome.help || (c.open == "i") != m.ins.on || (c.open == "enter") != (m.ticket.id != "") {
			t.Fatalf("after the help of the %s: help %v insights %v detail %q", c.title, m.chrome.help, m.ins.on, m.ticket.id)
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
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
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
	var keys []panelID
	for _, r := range m.chrome.rects {
		keys = append(keys, r.key)
		if r.w != 50 {
			t.Errorf("%s is %d wide, want the full 50", r.key, r.w)
		}
		if p := m.d.panels("", m.prefs); r.h > want(p[slices.IndexFunc(p, func(q panel) bool { return q.key == r.key })]) {
			t.Errorf("%s is %d tall, more than its rows need", r.key, r.h)
		}
	}
	if !strings.HasPrefix(joinIDs(keys, ","), "active,review,ready") { // then the other tabs that fit
		t.Fatalf("stacked %v", keys)
	}
	// a tap on a row of the Next panel opens that ticket and focuses the panel
	x, y := at(t, m.View(), "First step")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.ticket.id != "a" || m.board.focus != "ready" {
		t.Fatalf("tap in Next: detail %q focus %q", m.ticket.id, m.board.focus)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	// tab walks the panels with a tab, then the More menu, which shows one panel
	m.board.focus = "active"
	for _, want := range append(m.tabLayout(m.d.panels("", m.prefs)).keys[1:], "more") {
		m.Update(tea.KeyMsg{Type: tea.KeyTab})
		m.View()
		if m.board.focus != want {
			t.Fatalf("tab: focus %q, want %q", m.board.focus, want)
		}
	}
	if m.chrome.rects != nil {
		t.Fatalf("the More menu is stacked: %v", m.chrome.rects)
	}
	// searching adds the Found panel after Now, Review and Next (1, 2, 3 stay); the footer
	// shows the search, while typing too, and an error in its place
	m.board.focus, m.board.filter = "active", "step"
	view = ansi.Strip(m.View())
	if len(m.chrome.rects) < 4 || m.chrome.rects[3].key != "found" || !strings.Contains(view, "✕ step") {
		t.Fatalf("search: %v\n%s", m.chrome.rects, view)
	}
	m.board.filtering = true
	if view = ansi.Strip(m.View()); !strings.Contains(view, "find: step█") {
		t.Fatalf("typing a search:\n%s", view)
	}
	m.board.filtering, m.board.filter, m.err = false, "", errors.New("the store is gone")
	if view = ansi.Strip(m.View()); !strings.Contains(view, "the store is gone") {
		t.Fatalf("error:\n%s", view)
	}
	m.err = nil
	// too short for three panels: one at a time, as before
	m.board.focus = "active"
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 14})
	view = ansi.Strip(m.View())
	if len(m.chrome.rects) != 1 || strings.Contains(view, "In review (") {
		t.Fatalf("a short screen stacked:\n%s", view)
	}
	// there the panel's title names the search, and moving down keeps the selected row in sight
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 10}) // wide enough for the title, too short to stack
	m.board.focus, m.board.filter = "found", "step"
	if view = ansi.Strip(m.View()); !strings.Contains(view, `filter "step"`) {
		t.Fatalf("the title does not name the search:\n%s", view)
	}
	for range 2 {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
		m.View()
	}
	if sel, off := m.list("found").sel, m.list("found").off; sel != 2 || sel < off || sel >= off+m.list("found").span {
		t.Fatalf("j j: sel %d off %d span %d", sel, off, m.list("found").span)
	}
}

// The keys no other test presses: ctrl+c, editing the search, Insights' scope, sync and
// reload, c twice, the layout and a panel number on the board.
func TestRemainingKeys(t *testing.T) {
	s := scoped(t)
	m := newModel(s, Options{Interval: time.Hour, Scope: func() Origin { return Origin{Name: "f1", How: coderepo.HowBound, Text: "bound"} }})
	var err error
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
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
	if m.board.filter != "a" || !m.board.filtering {
		t.Fatalf("backspace while searching: %q %v", m.board.filter, m.board.filtering)
	}
	special(tea.KeyEsc)
	if m.board.filter != "" || m.board.filtering {
		t.Fatalf("esc while searching: %q %v", m.board.filter, m.board.filtering)
	}

	key("i")
	key("A")
	if !m.o.All || !m.ins.on {
		t.Fatalf("A on Insights: all %v insights %v", m.o.All, m.ins.on)
	}
	key("s") // this store has no git: nothing to sync, Insights stays
	key("r")
	if !m.ins.on {
		t.Fatal("s or r left Insights")
	}
	key("i")
	key("A")

	key("c")
	if m.board.focus != "closed" {
		t.Fatalf("c: focus %q", m.board.focus)
	}
	key("c")
	if m.board.focus != "active" { // the first panel
		t.Fatalf("c twice: focus %q", m.board.focus)
	}
	before := m.board.layout
	key("v")
	if m.board.layout == before {
		t.Fatal("v did not change the layout")
	}
	m.board.layout = before
	key("r")
	ps, order := m.screen()
	key("2")
	if m.board.focus != ps[order[1]].key {
		t.Fatalf("2: focus %q, want %q", m.board.focus, ps[order[1]].key)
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
	before := m.chrome.noteAt
	m.flash("1 unreadable file")
	m.backToBoard(true, before)
	if !strings.Contains(m.chrome.note, "1 unreadable file") || !strings.Contains(ansi.Strip(m.chrome.note), "now viewing all tickets") {
		t.Fatalf("note %q", ansi.Strip(m.chrome.note))
	}
	m.backToBoard(true, m.chrome.noteAt) // nothing new since: only the scope
	if strings.Contains(m.chrome.note, "unreadable") {
		t.Fatalf("an old note was repeated: %q", ansi.Strip(m.chrome.note))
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
	m.chrome.help = true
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
		head := strings.Split(ansi.Strip(m.d.compactHeader(w, m.sync.shown)), "\n")
		if lipgloss.Width(head[0]) > w || lipgloss.Width(head[1]) > w {
			t.Errorf("width %d: header overflows:\n%s", w, strings.Join(head, "\n"))
		}
	}
	if head := ansi.Strip(m.d.compactHeader(300, m.sync.shown)); !strings.Contains(head, "plain store") {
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

// A row whose ticket has children is marked ▸; + shows them under it (▾), open first, closed
// last, indented; - on a child folds its parent and selects it; * opens or folds them all; a
// tap on the marker folds, a tap on the row opens the ticket.
func TestBoardExpandsChildren(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 202, 54)
	m.board.focus = "epics"
	key := func(k string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}) }
	epics := func() panel {
		for _, p := range m.d.panels(m.board.filter, m.prefs) {
			if p.key == "epics" {
				return p
			}
		}
		t.Fatal("no epics panel")
		return panel{}
	}
	if p := epics(); len(p.rows) != 1 || !p.rows[0].kids || !strings.HasPrefix(ansi.Strip(p.rows[0].line()), "▸ ") {
		t.Fatalf("epic row: %+v", p.rows)
	}
	key("+")
	p := epics()
	var ids []string
	for _, r := range p.rows {
		ids = append(ids, r.id)
	}
	if strings.Join(ids, " ") != "ep r a b c z" || p.rows[1].under != "ep" || p.rows[1].depth != 1 ||
		!strings.HasPrefix(ansi.Strip(p.rows[0].line()), "▾ ") || !strings.HasPrefix(ansi.Strip(p.rows[1].line()), "    P0") {
		t.Fatalf("expanded: %v\n%s", ids, ansi.Strip(m.View()))
	}
	key("j")
	key("j")
	if m.selected().ID != "a" {
		t.Fatalf("selected %q", m.selected().ID)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter}) // a child row opens its ticket
	if m.ticket.id != "a" {
		t.Fatalf("enter on a child opened %q", m.ticket.id)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	key("-") // on a child: folds the parent, selects it
	if len(epics().rows) != 1 || m.list("epics").sel != 0 {
		t.Fatalf("- on a child: %d rows, sel %d", len(epics().rows), m.list("epics").sel)
	}
	key("-") // nothing to fold
	m.board.focus = "ready"
	key("+") // a row without children: says so
	if !strings.Contains(m.chrome.note, "has no children") {
		t.Fatalf("+ on a row without children: note %q", m.chrome.note)
	}
	m.board.focus = "epics"
	key("*")
	if len(epics().rows) != 6 {
		t.Fatal("* did not expand")
	}
	key("*")
	if len(epics().rows) != 1 {
		t.Fatal("* did not fold")
	}
	x, y := at(t, m.View(), "▸ ")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if len(epics().rows) != 6 || m.ticket.id != "" {
		t.Fatalf("a tap on ▸: %d rows, detail %q", len(epics().rows), m.ticket.id)
	}
	x, y = at(t, m.View(), "▾ ")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if len(epics().rows) != 1 {
		t.Fatal("a tap on ▾ did not fold")
	}
	x, y = at(t, m.View(), "Big epic")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.ticket.id != "ep" {
		t.Fatalf("a tap on the row opened %q", m.ticket.id)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.reload() // what is expanded outlives a reload
	key("+")
	m.reload()
	if len(epics().rows) != 6 {
		t.Fatal("a reload folded the epic")
	}
	// on a phone, a tap on the marker folds too
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 20})
	m.focusPanel("epics")
	x, y = at(t, m.View(), "▾ ")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if len(epics().rows) != 1 || m.ticket.id != "" {
		t.Fatalf("a tap on a card's ▾: %d rows, detail %q", len(epics().rows), m.ticket.id)
	}
}

// In a ticket the keys are those of Insights: j and k step through its related tickets
// (scrolled into sight, past them a line), tab and 1..9 move between its sections (the first
// related ticket of one selected), enter opens the selected ticket and back returns to it,
// still selected; without a selection enter goes back. A child shows where it is in the
// tree, and a tap there goes up.
func TestTicketViewWalksTheTree(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 120, 12)
	m.show("ep")
	key := func(k tea.KeyType) { m.Update(tea.KeyMsg{Type: k}) }
	run := func(r string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)}) }
	if v := ansi.Strip(m.View()); len(m.related()) != 5 || !strings.Contains(v, "↑↓: related") {
		t.Fatalf("links of the epic: %v\n%s", m.related(), v)
	}
	lineOf := func(i int) string { return strings.Split(m.View(), "\n")[m.related()[i].line-m.ticket.off] }
	if w := lipgloss.Width(lineOf(0)); w >= 120 {
		t.Fatalf("r's line is %d wide unselected", w)
	}
	key(tea.KeyDown)                              // the first on screen
	if w := lipgloss.Width(lineOf(0)); w != 120 { // the cursor spans the line (colours are off in tests)
		t.Fatalf("the selected line is not highlighted: %d wide", w)
	}
	key(tea.KeyDown)
	if m.ticket.sel != 1 || m.related()[1].id != "a" {
		t.Fatalf("down down: sel %d", m.ticket.sel)
	}
	key(tea.KeyEnter)
	if m.ticket.id != "a" || m.ticket.sel != -1 || !strings.Contains(ansi.Strip(m.View()), "↑ ep Big epic") {
		t.Fatalf("enter: detail %q sel %d\n%s", m.ticket.id, m.ticket.sel, ansi.Strip(m.View()))
	}
	key(tea.KeyEsc)
	if m.ticket.id != "ep" || m.ticket.sel != 1 {
		t.Fatalf("back: detail %q sel %d", m.ticket.id, m.ticket.sel)
	}
	run("k")
	run("k") // before the first: the page, which is at its top
	if m.ticket.sel != 0 || m.ticket.off != 0 {
		t.Fatalf("k past the first: sel %d off %d", m.ticket.sel, m.ticket.off)
	}
	for range 4 {
		run("j")
	}
	run("j") // past the last: a line down, z still selected while on screen
	if m.ticket.sel != 4 || m.ticket.off != 1 {
		t.Fatalf("j past the last: sel %d off %d", m.ticket.sel, m.ticket.off)
	}
	// tab: the sections, the first related ticket of one selected; 1 the top
	m.ticket.off, m.ticket.sel = 0, -1
	secs, _, _ := m.sectionsOf()
	key(tea.KeyTab)
	_, _, total := m.sectionsOf()
	if m.ticket.sec != 1 || m.ticket.off != min(secs[1], total-(m.h-1)) || m.related()[m.ticket.sel].id != "r" {
		t.Fatalf("tab: section %d off %d sel %d (sections %v)", m.ticket.sec, m.ticket.off, m.ticket.sel, secs)
	}
	key(tea.KeyShiftTab)
	if m.ticket.sec != 0 || m.ticket.off != 0 || m.ticket.sel != -1 {
		t.Fatalf("shift+tab: section %d off %d sel %d", m.ticket.sec, m.ticket.off, m.ticket.sel)
	}
	key(tea.KeyShiftTab) // around: the last section (relations: the epic has no log)
	if m.ticket.sec != len(secs)-1 {
		t.Fatalf("shift+tab around: section %d sel %d", m.ticket.sec, m.ticket.sel)
	}
	before := [3]int{m.ticket.sec, m.ticket.off, m.ticket.sel}
	run("9") // no such section: nothing changes
	if after := [3]int{m.ticket.sec, m.ticket.off, m.ticket.sel}; after != before {
		t.Fatalf("9 without a ninth section: %v, was %v", after, before)
	}
	run("2")
	if m.ticket.sec != 1 {
		t.Fatalf("2: section %d", m.ticket.sec)
	}
	key(tea.KeyEnter)
	if m.ticket.id != "r" {
		t.Fatalf("enter after 2: %q", m.ticket.id)
	}
	m.back()
	m.show("a") // a child: its path is in its top section, 1 selects it, a tap opens the parent
	run("1")
	if m.ticket.sel != 0 || m.related()[0].id != "ep" {
		t.Fatalf("1 in a child: sel %d", m.ticket.sel)
	}
	x, y := at(t, m.View(), "↑ ep")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.ticket.id != "ep" {
		t.Fatalf("a tap on the path opened %q", m.ticket.id)
	}
	m.ticket.sel = -1
	key(tea.KeyEnter) // nothing selected: back
	if m.ticket.id != "a" {
		t.Fatalf("enter without a selection: detail %q", m.ticket.id)
	}
	m.show("q-missing") // a ticket gone: j scrolls, tab has the top only
	m.relatedStep(1)
	m.sectionStep(1)
	if m.ticket.sel != -1 || m.ticket.sec != 0 {
		t.Fatalf("a missing ticket: sel %d section %d", m.ticket.sel, m.ticket.sec)
	}
}

// The edges of walking the tree: a selection below the screen scrolls into sight, one gone
// after a reload is dropped, no hint without related tickets, + without a row does nothing,
// children of the same priority keep a stable order.
func TestTreeEdges(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 120, 6)
	m.show("ep")
	for range 20 { // down to the last child: below a 5-line screen, j scrolls to them first
		if m.relatedStep(1); m.ticket.sel == 4 {
			break
		}
	}
	if m.ticket.sel != 4 || m.ticket.off == 0 {
		t.Fatalf("the last related ticket was not scrolled into sight: sel %d off %d", m.ticket.sel, m.ticket.off)
	}
	m.relatedStep(-1)
	m.ticket.off = 99 // scrolled away: k takes the last one on screen
	m.View()
	m.relatedStep(-1)
	m.relatedStep(1)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 12})
	m.ticket.off = 0
	m.ticket.sel = -1
	m.relatedStep(-1) // at the top, none selected, the first ones on screen: k takes the last on screen
	if m.ticket.sel < 0 {
		t.Fatal("k with none selected took none on screen")
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 6})
	m.ticket.sel, m.ticket.at = 4, m.related()[4].id
	m.View() // drawn where it is
	m.ticket.off = 0
	m.View()
	if m.ticket.sel != -1 { // the page scrolled away from it: dropped
		t.Fatalf("a selection past the related tickets stayed: %d", m.ticket.sel)
	}
	if relatedHint(0) != "" {
		t.Fatal("a hint without related tickets")
	}
	m.back()
	m.board.focus, m.list("epics").sel = "epics", 99
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("+")})
	if len(m.prefs.expanded) != 0 {
		t.Fatalf("+ without a row expanded %v", m.prefs.expanded)
	}
	x := &ticket.Ticket{ID: "x2", Priority: 2, Status: ticket.Open}
	y := &ticket.Ticket{ID: "x1", Priority: 2, Status: ticket.Open}
	ts := []*ticket.Ticket{x, y}
	sortChildren(ts)
	if ts[0].ID != "x1" {
		t.Fatalf("same priority: %s first", ts[0].ID)
	}
}

// j and k move on past the edge of a panel and through empty ones; they stop at the ends and
// at the More menu; inside a panel they move its rows.
func TestRowKeysCrossPanels(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 160, 40)
	rows := func(n int) []row { return make([]row, n) }
	ps := []panel{{key: "p1", rows: rows(2)}, {key: "empty"}, {key: "more", rows: rows(3)}, {key: "p2", rows: rows(3)}}
	order := []int{0, 1, 2, 3}
	m.board.lists = map[panelID]*listState{}
	if m.crossKey(ps, order, 0, "j") || m.crossKey(ps, order, 0, "x") {
		t.Fatal("j inside a panel, or another key, crossed")
	}
	m.list("p1").sel = 1
	if !m.crossKey(ps, order, 0, "j") || m.board.focus != "empty" {
		t.Fatalf("j past the last row: %q", m.board.focus)
	}
	if !m.crossKey(ps, order, 1, "down") || m.board.focus != "empty" {
		t.Fatalf("down into the More menu: %q", m.board.focus)
	}
	m.board.focus, m.list("p2").sel = "p2", 0
	if !m.crossKey(ps, order, 3, "k") || m.board.focus != "p2" {
		t.Fatalf("k back into the More menu: %q", m.board.focus)
	}
	m.board.focus = "empty"
	if !m.crossKey(ps, order, 1, "up") || m.board.focus != "p1" || m.list("p1").sel != 1 {
		t.Fatalf("up from an empty panel: %q sel %d", m.board.focus, m.list("p1").sel)
	}
	m.list("p1").sel = 0
	if !m.crossKey(ps, order, 0, "k") || m.board.focus != "p1" {
		t.Fatalf("k at the first panel left it: %q", m.board.focus)
	}
	m.list("p2").sel = 2
	m.board.focus = "p2"
	if !m.crossKey(ps, order, 3, "j") || m.board.focus != "p2" {
		t.Fatalf("j at the last panel left it: %q", m.board.focus)
	}
	// on the stacked board: down from in progress's only row to review, up back to it
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 40})
	m.focusPanel("active")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if m.board.focus != "review" {
		t.Fatalf("j on the last row of in progress: %q", m.board.focus)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if m.board.focus != "active" {
		t.Fatalf("up on the first row of review: %q", m.board.focus)
	}
}

// The tab bar shows the other panels after the primary ones while they fit, More always last;
// a focused panel without a tab names More.
func TestTabBarShowsMorePanelsWhileTheyFit(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 160, 20)
	tabs := func() string { return strings.Split(ansi.Strip(m.View()), "\n")[2] }
	if bar := tabs(); !strings.Contains(bar, "[Epics 1]") || !strings.HasSuffix(strings.TrimSpace(bar), "[More ▾]") || lipgloss.Width(bar) > 160 {
		t.Fatalf("wide tab bar: %q", bar)
	}
	m.focusPanel("epics")
	if bar := tabs(); !strings.HasSuffix(strings.TrimSpace(bar), "[More ▾]") {
		t.Fatalf("focused tab: %q", bar)
	}
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 40})
	m.focusPanel("ready")
	bar := tabs()
	if lipgloss.Width(bar) > 48 || !strings.Contains(bar, "More") {
		t.Fatalf("phone tab bar: %q", bar)
	}
	m.focusPanel("activity") // no room for its tab: More is named after it
	if bar := tabs(); strings.Contains(bar, "[Activity]") || !strings.Contains(bar, "[Activity ▾]") {
		t.Fatalf("a panel without a tab: %q", bar)
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20}) // primary in full, no other tab fits
	m.focusPanel("ready")
	if bar := tabs(); !strings.Contains(bar, "[In progress 1]") {
		t.Fatalf("100 columns: %q", bar)
	}
}

// At every width the panels with a tab are the board: tab and → visit exactly the tab bar's
// panels in its order, then More; the More menu lists only the panels without a tab; each
// panel with a tab is drawn as a box, as Now, Review and Next.
func TestTabsMenuAndOrderAgreeAtEveryWidth(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 160, 25)
	for w := 40; w <= 200; w += 4 {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 25})
		if !m.tabbed() {
			continue
		}
		ps := m.d.panels(m.board.filter, m.prefs)
		bar := m.tabLayout(ps)
		m.focusPanel(bar.keys[0])
		var walked []panelID
		for range len(bar.keys) {
			walked = append(walked, m.board.focus)
			m.View()
			if m.chrome.rects == nil { // stacked or alone, every tab is a box (25 lines: room for the stack)
				t.Fatalf("width %d: the %s tab is not drawn as a box", w, m.board.focus)
			}
			m.Update(tea.KeyMsg{Type: tea.KeyRight})
		}
		if !slices.Equal(walked, bar.keys) || m.board.focus != "more" {
			t.Fatalf("width %d: → walked %v then %q, the bar has %v", w, walked, m.board.focus, bar.keys)
		}
		all, _ := m.screen()
		for _, p := range all {
			if p.key != "more" {
				continue
			}
			for _, r := range p.rows {
				if slices.Contains(bar.keys, r.act.panel) {
					t.Fatalf("width %d: the More menu lists %q, which has a tab", w, r.act.panel)
				}
			}
		}
		// back on a panel with a tab is the board's: the quit button, again to quit
		m.focusPanel(bar.keys[len(bar.keys)-1])
		if v := ansi.Strip(m.View()); strings.Contains(v, "[◀ back]") {
			t.Fatalf("width %d: the %s tab has ◀ back", w, m.board.focus)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if !m.quitting() {
			t.Fatalf("width %d: esc on the %s tab did not ask to quit", w, m.board.focus)
		}
		m.chrome.quitAt = time.Time{}
	}
}

// tab in a ticket highlights the heading of the section it moved to; after the page scrolled,
// it goes on from the section at the top, not from the one it moved to before. A related
// ticket that is a parent shows how far its children are.
func TestTicketSectionsFollowTheScroll(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	if err := s.Mutate("long", func() error {
		d := &ticket.Ticket{ID: "d", Title: "Long one", Status: ticket.Open, Type: "task", Priority: 2, Parent: "ep", Created: now, Updated: now,
			Acceptance: "it works", Description: strings.Repeat("a line of the description\n\n", 30)}
		if err := s.Put(d); err != nil {
			return err
		}
		if err := s.Append(ticket.Entry{TS: now, Ticket: "d", Actor: "x", Kind: ticket.KindHandoff, Handoff: &ticket.Handoff{Done: []string{"half"}}}); err != nil {
			return err
		}
		for i := range 30 {
			if err := s.Append(ticket.Entry{TS: now.Add(time.Duration(i) * time.Second), Ticket: "d", Actor: "x", Kind: "progress", Msg: fmt.Sprintf("step %d", i)}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	defer lipgloss.SetColorProfile(lipgloss.ColorProfile())
	lipgloss.SetColorProfile(2) // termenv.ANSI: the cursor is drawn, and seen
	m := loaded(t, s, Options{}, 100, 20)
	m.show("d")
	if v := ansi.Strip(m.View()); !strings.Contains(v, "ep ▸1/6 Big epic") {
		t.Fatalf("the parent's progress is not shown:\n%s", v)
	}
	secs, _, _ := m.sectionsOf()
	all := ticketDoc(m.d, "d", m.w).out
	var heads []string
	for _, l := range secs[1:] {
		heads = append(heads, strings.Fields(ansi.Strip(all[l]))[1])
	}
	if strings.Join(heads, " ") != "Relations Handoff Acceptance Description Log" {
		t.Fatalf("the sections tab stops at: %v", heads)
	}
	m.ticket.sel = 99 // gone (the ticket changed): none selected
	m.View()
	if m.ticket.sel != -1 {
		t.Fatalf("a selection past the related tickets stays: %d", m.ticket.sel)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	head := func() string { return strings.Split(m.View(), "\n")[0] }
	marked := func(l string) bool { return strings.HasPrefix(l, sCursor.Render("──")[:4]) }
	if m.ticket.sec != 1 || !marked(head()) || !strings.Contains(ansi.Strip(head()), "Relations") {
		t.Fatalf("tab: section %d, top line %q", m.ticket.sec, ansi.Strip(head()))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")}) // the path above: the heading is no longer marked
	rel := ""
	for _, l := range strings.Split(m.View(), "\n") {
		if strings.Contains(ansi.Strip(l), "── Relations") {
			rel = l
		}
	}
	if marked(rel) || rel == "" {
		t.Fatalf("the heading stays marked after k: %q", ansi.Strip(rel))
	}
	for m.ticket.off < secs[len(secs)-1] { // page down into the log
		m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
		m.View()
	}
	m.Update(tea.KeyMsg{Type: tea.KeyShiftTab}) // from the log, not from Relations: the description
	if m.ticket.sec != len(secs)-2 {
		t.Fatalf("shift+tab after paging into the log: section %d of %v", m.ticket.sec, secs)
	}
	m.sectionJump(len(secs) - 1) // the last one, its start clamped below the top, is still the current one
	m.View()
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.ticket.sec != 0 {
		t.Fatalf("tab from the last section: %d", m.ticket.sec)
	}
}

// A panel with a tab takes taps and the wheel as Now does; the More menu's panels keep j and k
// to their own rows; the Scopes tab searches and opens as from the menu.
func TestSecondaryTabsAreBoardPanels(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	if err := s.Mutate("scoped", func() error {
		return s.Put(&ticket.Ticket{ID: "sc", Title: "Scoped", Status: ticket.Open, Type: "task", Priority: 3, Scope: "alpha", Created: now, Updated: now})
	}); err != nil {
		t.Fatal(err)
	}
	m := loaded(t, s, Options{}, 100, 30)
	if !slices.Contains(m.tabLayout(m.d.panels("", m.prefs)).keys, "epics") {
		t.Fatal("no Epics tab at 100 wide")
	}
	m.focusPanel("epics")
	v := m.View()
	x, y := at(t, v, "▸")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if !m.prefs.expanded["ep"] {
		t.Fatalf("a tap on ▸ in the Epics tab did not expand:\n%s", ansi.Strip(v))
	}
	m.Update(tea.MouseMsg{X: 10, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	x, y = at(t, m.View(), "Second step")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.ticket.id != "b" {
		t.Fatalf("taps on a child in the Epics tab opened %q", m.ticket.id)
	}
	m.back()

	// a panel only in the More menu: j past its last row stays
	ps, order := m.screen()
	bar := m.tabLayout(ps)
	var only panelID // one with rows and a panel after it
	for n, i := range order[:len(order)-1] {
		if k := ps[i].key; only == "" && k != "more" && !slices.Contains(bar.keys, k) && len(ps[i].rows) > 0 && n > 0 {
			only = k
		}
	}
	if only == "" {
		t.Fatalf("no panel in the More menu to try: %v", bar.keys)
	}
	m.focusPanel(only)
	m.list(only).sel = 1 << 20
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if m.board.focus != only {
		t.Fatalf("j past the last row of %s (More menu) moved to %s", only, m.board.focus)
	}

	m.Update(tea.WindowSizeMsg{Width: 260, Height: 25}) // wide and short: Scopes has a tab
	if !slices.Contains(m.tabLayout(m.d.panels("", m.prefs)).keys, "scopes") {
		t.Fatalf("no Scopes tab at 220x25: %v", m.tabLayout(m.d.panels("", m.prefs)).keys)
	}
	m.focusPanel("scopes")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if !m.board.scopeTyping {
		t.Fatal("/ on the Scopes tab does not search the scopes")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.board.focus == "scopes" || m.board.focus == "more" {
		t.Fatalf("enter on the Scopes tab stayed on %q", m.board.focus)
	}
}

// Warnings, when they have a tab, say so with "! " on it; when they do not, More carries the "!".
func TestWarningsTabOrMoreMark(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	if err := s.Mutate("broken", func() error {
		return s.Put(&ticket.Ticket{ID: "w", Title: "Broken", Status: ticket.Open, Type: "task", Priority: 2, Deps: []string{"gone"}, Created: now, Updated: now})
	}); err != nil {
		t.Fatal(err)
	}
	m := loaded(t, s, Options{}, 300, 25)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "[! Warn") || strings.Contains(v, "!More") {
		t.Fatalf("wide: no Warnings tab, or More still marked:\n%s", strings.Split(v, "\n")[2])
	}
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 25})
	if v := ansi.Strip(m.View()); !strings.Contains(v, "!More") {
		t.Fatalf("narrow: More is not marked:\n%s", strings.Split(v, "\n")[2])
	}
}

// The room the primary panels leave goes to the other panels with a tab, in the bar's order:
// in full, or the last with a few rows; focused, they are shown in that same stack; a panel
// with a tab that has no room in it is shown alone, as a box.
func TestStackTakesTheOtherTabsInItsRoom(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 100, 53)
	ps, _ := m.screen()
	keys := func(p panelID) []panelID {
		var ks []panelID
		i := slices.IndexFunc(ps, func(q panel) bool { return q.key == p })
		for _, q := range m.stacked(ps, ps[i]) {
			ks = append(ks, q.key)
		}
		return ks
	}
	bar := m.tabLayout(ps).keys
	if got := keys("ready"); len(got) <= 3 || !slices.Equal(got, bar[:len(got)]) {
		t.Fatalf("tall: the stack is %v, the bar %v", got, bar)
	}
	if got := keys(bar[3]); len(got) <= 3 {
		t.Fatalf("%s focused: stack %v", bar[3], got)
	}
	m.focusPanel(bar[3])
	if v := ansi.Strip(m.View()); !strings.Contains(v, "In progress (") || len(m.chrome.rects) <= 3 {
		t.Fatalf("%s focused is not shown in the stack:\n%s", bar[3], v)
	}
	// Now, Review, Ready and Epics want 4 lines each, Blocked 5; 4 go to the header and footer
	for _, c := range []struct {
		h    int
		want string
	}{
		{16, "active review ready"},                        // the primary ones exactly
		{20, "active review ready epics"},                  // Epics in full
		{24, "active review ready epics"},                  // 4 left for Blocked: not enough
		{26, "active review ready epics blocked"},          // 6 left: Blocked, scrolled
		{31, "active review ready epics blocked"},          // 6 left: too few for Critical's 3 rows and "+N more"
		{32, "active review ready epics blocked critical"}, // 7 left for Critical, which wants more
	} {
		m.Update(tea.WindowSizeMsg{Width: 100, Height: c.h})
		ps, _ = m.screen()
		if got := joinIDs(keys("ready"), " "); got != c.want {
			t.Fatalf("height %d: the stack is %q, want %q", c.h, got, c.want)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 16})
	ps, _ = m.screen()
	if got := keys("epics"); len(got) != 1 {
		t.Fatalf("no room, Epics focused: %v", got)
	}
}

// The review's findings: tab after scrolling goes on from the section at the top; * opens and
// closes every level and does nothing without children; a search filters the children shown;
// a reload that changes the links keeps the same ticket selected; the wheel ends the heading
// mark; the tab bar keeps only the room the More label needs.
func TestReviewFindingsTreeSectionsAndBar(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	put := func(x *ticket.Ticket) {
		t.Helper()
		x.Created, x.Updated, x.Type = now, now, cmp.Or(x.Type, "task")
		if err := s.Mutate("put", func() error { return s.Put(x) }); err != nil {
			t.Fatal(err)
		}
	}
	// in Blocked: p1, its closed child q1 (not in Blocked itself), and q1's closed child q2
	put(&ticket.Ticket{ID: "p1", Title: "Blocked parent", Status: ticket.Open, Priority: 2, Deps: []string{"b"}})
	put(&ticket.Ticket{ID: "q1", Title: "Done child", Status: ticket.Closed, Priority: 2, Parent: "p1"})
	put(&ticket.Ticket{ID: "q2", Title: "Done grandchild", Status: ticket.Closed, Priority: 2, Parent: "q1"})
	put(&ticket.Ticket{ID: "n1", Title: "Another leaf", Status: ticket.Open, Priority: 3})
	m := loaded(t, s, Options{}, 120, 40)

	// * on every level, and back
	m.board.focus = "blocked"
	bl := func() panel {
		ps, _ := m.screen()
		return ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == "blocked" })]
	}
	m.fold(bl(), foldAll)
	if !m.prefs.expanded["p1"] || !m.prefs.expanded["q1"] || !slices.ContainsFunc(bl().rows, func(r row) bool { return r.id == "q2" }) {
		t.Fatalf("* did not open every level: %v", m.prefs.expanded)
	}
	m.fold(bl(), foldAll)
	if len(m.prefs.expanded) != 0 {
		t.Fatalf("* left levels open: %v", m.prefs.expanded)
	}
	// no children in Ready (its rows are leaves here): * does nothing, the cursor stays
	m.board.focus = "ready"
	ps, _ := m.screen()
	rp := ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == "ready" })]
	if len(rp.rows) < 2 || slices.ContainsFunc(rp.rows, func(r row) bool { return r.kids }) {
		t.Fatalf("Ready for the no-op: %d rows", len(rp.rows))
	}
	m.list("ready").sel = 1
	m.fold(rp, foldAll)
	if len(m.prefs.expanded) != 0 || m.list("ready").sel != 1 {
		t.Fatalf("* without children: %v, cursor %d", m.prefs.expanded, m.list("ready").sel)
	}
	// a search filters the children
	m.prefs.expanded["ep"] = true
	m.board.filter = "Big" // the epic matches, its children do not
	m.board.focus = "epics"
	var ids []string
	ps, _ = m.screen()
	for _, p := range ps {
		if p.key == "found" {
			for _, r := range p.rows {
				ids = append(ids, r.id)
			}
		}
	}
	if !slices.Contains(ids, "ep") || slices.Contains(ids, "a") || slices.Contains(ids, "r") {
		t.Fatalf("children that do not match are shown: %v", ids)
	}
	m.board.filter = "step" // the epic does not match; its children that do are the ones * would open
	if ks := m.d.visibleChildren("ep", m.board.filter); len(ks) != 3 {
		t.Fatalf("the children matching step: %d", len(ks))
	}
	m.board.filter = ""

	// sections: scrolled up with the heading still on screen, tab goes on from the top
	m.show("a")
	m.sectionJump(1)
	m.ticket.off--
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.ticket.sec != 1 {
		t.Fatalf("tab after scrolling up: section %d", m.ticket.sec)
	}
	m.Update(tea.MouseMsg{X: 1, Y: 1, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	if m.ticket.head {
		t.Fatal("the wheel left the heading marked")
	}

	// the links change under the selection: the same ticket stays selected
	m.show("ep")
	for m.ticket.sel < 0 || m.related()[m.ticket.sel].id != "b" {
		m.relatedStep(1)
	}
	put(&ticket.Ticket{ID: "a0", Title: "Before them all", Status: ticket.Open, Priority: 0, Parent: "ep"})
	m.reload()
	m.View()
	if m.ticket.sel < 0 || m.related()[m.ticket.sel].id != "b" {
		t.Fatalf("after the links changed the selection is %d", m.ticket.sel)
	}
	if nearest(m.related(), "gone", 0) != -1 {
		t.Fatal("nearest found a missing ticket")
	}
	if ls := []link{{id: "x"}, {id: "y"}, {id: "x"}, {id: "x"}}; nearest(ls, "x", 1) != 0 || nearest(ls, "x", 3) != 3 || nearest(ls, "x", 9) != 3 {
		t.Fatal("nearest is not the nearest one, the first of two as near")
	}

	// the tab bar keeps no more room than More needs: every panel has a tab from exactly the
	// width of that bar on, More ▾ last, not from a wider one
	all := 0
	for _, p := range m.d.panels("", m.prefs) {
		if slices.Contains(tabbedKeys, p.key) || slices.Contains(secondaryTabs, p.key) {
			all++
		}
	}
	for w := 40; w <= 400; w++ {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 25})
		if bar := m.tabLayout(m.d.panels("", m.prefs)); len(bar.keys) == all {
			if need := barWidth(append(bar.labels, "More ▾")); need != w {
				t.Fatalf("every panel has a tab from %d wide, its bar is %d", w, need)
			}
			return
		}
	}
	t.Fatal("no width up to 400 gives every panel a tab")
}

// * on a tree with a parent cycle ends: each ticket once.
func TestStarOnACycleEnds(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	if err := s.Mutate("cycle", func() error {
		for _, x := range []*ticket.Ticket{
			{ID: "y1", Title: "One", Status: ticket.Open, Type: "task", Priority: 2, Parent: "y2", Deps: []string{"b"}},
			{ID: "y2", Title: "Two", Status: ticket.Closed, Type: "task", Priority: 2, Parent: "y1"},
		} {
			x.Created, x.Updated = now, now
			if err := s.Put(x); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	m := loaded(t, s, Options{}, 120, 40)
	ps, _ := m.screen()
	m.fold(ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == "blocked" })], foldAll)
	if !m.prefs.expanded["y1"] || !m.prefs.expanded["y2"] {
		t.Fatalf("* on a cycle: %v", m.prefs.expanded)
	}
}

// Rows use the width they get: the Scopes rows a longer bar, the same on every row, and the
// marks named when every row has room; the Epics rows a bar of an eighth of the line. A panel
// opened from the More menu is drawn in a box like the tabs.
func TestRowsUseTheWidth(t *testing.T) {
	m := loaded(t, scoped(t), Options{}, 100, 20)
	sp, ok := m.d.scopes(m.prefs.scopeFind)
	if !ok {
		t.Fatal("no scopes")
	}
	bars := func(w int) (map[int]bool, string) {
		lens, all := map[int]bool{}, ""
		for _, r := range sp.rows {
			l := ansi.Strip(r.fitted(w).line())
			if n := strings.Count(l, "█") + strings.Count(l, "░"); n > 0 {
				lens[n] = true
			}
			all += l + "\n"
		}
		return lens, all
	}
	narrow, _ := bars(40) // too narrow for a bar next to the rest: none, the rest stays
	wide, text := bars(240)
	if len(narrow) != 0 || len(wide) != 1 || wide[6] {
		t.Fatalf("bars: narrow %v, wide %v", narrow, wide)
	}
	if !strings.Contains(text, "open ·") || !strings.Contains(text, "in progress") {
		t.Fatalf("240 wide: the marks are not named:\n%s", text)
	}
	if _, text = bars(60); strings.Contains(text, "in progress") {
		t.Fatalf("60 wide: the marks are named:\n%s", text)
	}
	for _, r := range sp.rows { // the bar and named counts never push the row past the room it had
		if r.grow != nil {
			base := lipgloss.Width(r.lead + " " + r.suffix)
			for w := 30; w <= 240; w++ {
				l := r.fitted(w)
				if got := lipgloss.Width(l.lead + " " + l.suffix); got > max(w, base) {
					t.Fatalf("%d wide: bar and counts take %d (%d without growing)", w, got, base)
				}
			}
		}
	}

	ep := slices.IndexFunc(m.d.panels("", m.prefs), func(q panel) bool { return q.key == "epics" })
	for _, w := range []int{60, 200} {
		r := m.d.panels("", m.prefs)[ep].rows[0].fitted(w)
		if n := strings.Count(ansi.Strip(r.lead), "█") + strings.Count(ansi.Strip(r.lead), "░"); n != max(10, min(20, w/8)) {
			t.Fatalf("%d wide: the epic's bar is %d", w, n)
		}
	}

	// from the More menu: a box, the frame and the title in it
	bar := m.tabLayout(m.d.panels("", m.prefs))
	if slices.Contains(bar.keys, "scopes") {
		t.Fatalf("scopes has a tab at 100x20: %v", bar.keys)
	}
	m.focusPanel("scopes")
	v := ansi.Strip(m.View())
	if len(m.chrome.rects) != 1 || !strings.Contains(v, "│Scopes (") || !strings.Contains(v, "╭") {
		t.Fatalf("Scopes from the More menu is not a box:\n%s", v)
	}
	if !regexp.MustCompile(`│[ ▶] \S+ +[█░]{7,}`).MatchString(v) { // the box draws the rows for its width
		t.Fatalf("the Scopes box keeps the narrow bar:\n%s", v)
	}
	if !regexp.MustCompile(`✓ \d+ · `).MatchString(v) {
		t.Fatalf("the counts run into the rest:\n%s", v)
	}
}

// The second review: tab after back goes on from where the page is; a tap on a related
// ticket selects it, so back returns to it; a parent cycle is shown once; a reload that
// moves the selected ticket out of sight scrolls to it.
func TestReviewRoundTwo(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	put := func(x *ticket.Ticket) {
		t.Helper()
		x.Created, x.Updated, x.Type = now, now, cmp.Or(x.Type, "task")
		if err := s.Mutate("put", func() error { return s.Put(x) }); err != nil {
			t.Fatal(err)
		}
	}
	m := loaded(t, s, Options{}, 120, 12)

	// tab, enter, back, tab: on to the next section, not the same again (a short screen, so
	// that the sections move the page)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 6})
	m.show("ep")
	m.sectionJump(1)
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.sectionJump(0) // tab in the child: back must not take its place for the parent's
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.ticket.id != "ep" || m.ticket.secOff != -1 {
		t.Fatalf("back: %q, the child's section place %d kept", m.ticket.id, m.ticket.secOff)
	}
	secs, _, _ := m.sectionsOf()
	top := 0
	for i, l := range secs {
		if l <= m.ticket.off {
			top = i
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if want := (top + 1) % len(secs); top == 0 || m.ticket.sec != want {
		t.Fatalf("tab after back from section %d of %v: section %d, want %d", top, secs, m.ticket.sec, want)
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 12})

	// a tap selects
	m.show("ep")
	m.ticket.sel = -1
	x, y := at(t, m.View(), " a ")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.ticket.id != "a" {
		t.Fatalf("tap opened %q", m.ticket.id)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.ticket.sel < 0 || m.related()[m.ticket.sel].id != "a" {
		t.Fatalf("back after a tap: sel %d", m.ticket.sel)
	}

	// a reload moves the selection below the screen: scrolled to it
	m.show("ep")
	for m.ticket.sel < 0 || m.related()[m.ticket.sel].id != "z" {
		m.relatedStep(1)
	}
	m.ticket.off = 0
	for i := range 12 {
		put(&ticket.Ticket{ID: fmt.Sprintf("n%02d", i), Title: "New child", Status: ticket.Open, Priority: 0, Parent: "ep"})
	}
	m.reload()
	m.View()
	if m.ticket.sel < 0 || m.related()[m.ticket.sel].id != "z" || m.ticket.off == 0 {
		t.Fatalf("after the reload: sel %d off %d", m.ticket.sel, m.ticket.off)
	}

	// a parent cycle, both expanded: each once
	put(&ticket.Ticket{ID: "y1", Title: "One", Status: ticket.Open, Priority: 2, Parent: "y2", Deps: []string{"b"}})
	put(&ticket.Ticket{ID: "y2", Title: "Two", Status: ticket.Closed, Priority: 2, Parent: "y1"})
	m.reload()
	m.prefs.expanded = map[string]bool{"y1": true, "y2": true}
	ps, _ := m.screen()
	var ids []string
	for _, r := range ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == "blocked" })].rows {
		ids = append(ids, r.id)
	}
	if n := strings.Count(" "+strings.Join(ids, " ")+" ", " y1 "); n != 1 {
		t.Fatalf("y1 is shown %d times: %v", n, ids)
	}
}

// On the small board an action's question is in the footer, as on the dashboard; a new
// ticket's title goes after "--", so that one starting with "-" is not taken for a flag.
func TestAskOnTheSmallBoardAndADashTitle(t *testing.T) {
	s := fixture(t)
	var ran [][]string
	m := newModel(s, Options{Interval: time.Hour, Act: func(args ...string) (ActResult, error) {
		ran = append(ran, args)
		return ActResult{Out: "a\n", CreatedID: "a"}, nil
	}})
	var err error
	if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	m.focusPanel("ready")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m.act.ask == nil || !m.tabbed() {
		t.Fatal("n did not ask on the small board")
	}
	if foot := ansi.Strip(m.View()); !strings.Contains(foot[strings.LastIndex(foot, "\n")+1:], "title:") {
		t.Fatalf("the question is not in the small board's footer:\n%s", foot)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("-x first")})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(cmd())
	if len(ran) != 1 || ran[0][len(ran[0])-2] != "--" || ran[0][len(ran[0])-1] != "-x first" {
		t.Fatalf("ran %q", ran)
	}
}

// The third review: with Warnings the bar keeps More at every width; a box stores the
// cursor it clamped; a reload that moves the selected related ticket's line scrolls to it;
// * keeps the cursor on its ticket; the Epics bar is an eighth of the line after the marker.
func TestReviewRoundThree(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	put := func(x *ticket.Ticket) {
		t.Helper()
		x.Created, x.Updated, x.Type = now, now, cmp.Or(x.Type, "task")
		if err := s.Mutate("put", func() error { return s.Put(x) }); err != nil {
			t.Fatal(err)
		}
	}
	put(&ticket.Ticket{ID: "w", Title: "Broken", Status: ticket.Open, Priority: 2, Deps: []string{"gone"}})
	put(&ticket.Ticket{ID: "e2", Title: "Second epic", Status: ticket.Open, Priority: 3, Type: "epic"})
	put(&ticket.Ticket{ID: "e2a", Title: "Its child", Status: ticket.Open, Priority: 3, Parent: "e2"})
	m := loaded(t, s, Options{}, 100, 25)
	for w := 40; w <= 200; w++ {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 25})
		m.focusPanel("active")
		if bar := strings.Split(ansi.Strip(m.View()), "\n")[2]; !strings.Contains(bar, "▾]") {
			t.Fatalf("%d wide: More is not in the bar %q", w, bar)
		}
	}

	// * keeps the cursor on its ticket: e2 below ep, whose children open above it
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.board.focus = "epics"
	ep := func() panel {
		ps, _ := m.screen()
		return ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == "epics" })]
	}
	m.list("epics").sel = slices.IndexFunc(ep().rows, func(r row) bool { return r.id == "e2" })
	m.fold(ep(), foldAll)
	if r := ep().rows[m.list("epics").sel]; r.id != "e2" {
		t.Fatalf("* moved the cursor to %s", r.id)
	}
	m.list("epics").sel = slices.IndexFunc(ep().rows, func(r row) bool { return r.id == "e2a" })
	m.fold(ep(), foldAll) // folded away: its parent's row
	if r := ep().rows[m.list("epics").sel]; r.id != "e2" {
		t.Fatalf("* folding: the cursor is on %s", r.id)
	}

	// the Epics bar after the marker: (120 - 2) / 8
	if r := ep().rows[0].fitted(120); strings.Count(ansi.Strip(r.lead), "█")+strings.Count(ansi.Strip(r.lead), "░") != 14 {
		t.Fatalf("the epic's bar at 120: %q", ansi.Strip(r.lead))
	}

	// a box stores the cursor it clamped: one row less after a reload
	put(&ticket.Ticket{ID: "zz", Title: "Last of Ready", Status: ticket.Open, Priority: 4})
	m.reload()
	m.board.focus = "ready"
	ps, _ := m.screen()
	rows := ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == "ready" })].rows
	if len(rows) < 2 || rows[len(rows)-1].id != "zz" {
		t.Fatalf("Ready: %d rows", len(rows))
	}
	m.list("ready").sel = len(rows) - 1
	put(&ticket.Ticket{ID: "zz", Title: "Last of Ready", Status: ticket.Closed, Priority: 4})
	m.reload()
	m.View()
	if m.list("ready").sel != len(rows)-2 {
		t.Fatalf("after its last row went: cursor %d of %d", m.list("ready").sel, len(rows)-1)
	}

	// a reload that moves the selected related ticket's line: scrolled to it
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 8})
	m.show("a")
	parent := -1 // the parent line in Relations, below the title (not the path above it)
	for i, l := range m.related() {
		if l.id == "ep" {
			parent = i
		}
	}
	for m.ticket.sel != parent {
		m.relatedStep(1)
	}
	m.View()
	before := m.related()[m.ticket.sel].line
	put(&ticket.Ticket{ID: "a", Title: strings.Repeat("a much longer title ", 30), Status: ticket.Open, Priority: 1, Parent: "ep"})
	m.reload()
	m.View()
	if m.ticket.sel < 0 || m.related()[m.ticket.sel].id != "ep" {
		t.Fatalf("the reload dropped the selection (line %d)", before)
	}
	if l := m.related()[m.ticket.sel].line; l == before || l < m.ticket.off || l >= m.ticket.off+m.h-1 {
		t.Fatalf("line %d (was %d), page at %d", l, before, m.ticket.off)
	}
}

// The fourth review: a partly shown last panel does not take rows from the full ones above
// it; * keeps the cursor on a header row, and on the same copy of a ticket listed twice.
func TestReviewRoundFour(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	put := func(x *ticket.Ticket) {
		t.Helper()
		x.Created, x.Updated, x.Type = now, now, cmp.Or(x.Type, "task")
		if err := s.Mutate("put", func() error { return s.Put(x) }); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 8 {
		put(&ticket.Ticket{ID: fmt.Sprintf("act%d", i), Title: "Working", Status: ticket.InProgress, Priority: 2})
	}
	for i := range 5 {
		put(&ticket.Ticket{ID: fmt.Sprintf("blk%d", i), Title: "Waiting", Status: ticket.Open, Priority: 3, Deps: []string{"b"}})
	}
	put(&ticket.Ticket{ID: "bk", Title: "Child of b", Status: ticket.Open, Priority: 4, Parent: "b", Deps: []string{"blk0"}})
	m := loaded(t, s, Options{}, 100, 29)
	ps, _ := m.screen()
	bar := m.tabLayout(ps)
	need := 4 + 7 // header, tabs, footer; then 7 lines for the last one, which wants more
	for _, k := range bar.keys[:4] {
		need += want(ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == k })])
	}
	if last := ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == bar.keys[4] })]; want(last) <= 7 {
		t.Fatalf("%s wants only %d", last.key, want(last))
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: need}) // under 110 wide: tabs at any height
	m.focusPanel("active")
	m.View()
	if len(m.chrome.rects) < 5 {
		t.Fatalf("stacked %v", m.chrome.rects)
	}
	for _, r := range m.chrome.rects[:len(m.chrome.rects)-1] {
		if p := ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == r.key })]; r.h != want(p) {
			t.Fatalf("%s is %d tall, wants %d (the last one: %s)", r.key, r.h, want(p), m.chrome.rects[len(m.chrome.rects)-1].key)
		}
	}

	m.Update(tea.WindowSizeMsg{Width: 140, Height: 60})
	m.board.focus = "critical"
	crit := func() panel {
		ps, _ := m.screen()
		return ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == "critical" })]
	}
	rows := crit().rows
	h := slices.IndexFunc(rows, func(r row) bool { return strings.Contains(ansi.Strip(r.lead), "most unblocking") })
	if h < 0 || !slices.ContainsFunc(rows[:h], func(r row) bool { return r.kids }) {
		t.Fatalf("Critical: no header below a row with children: %d", h)
	}
	m.list("critical").sel = h
	m.fold(crit(), foldAll)
	if r := crit().rows[m.list("critical").sel]; !strings.Contains(ansi.Strip(r.lead), "most unblocking") {
		t.Fatalf("* moved the cursor off the header to %q", r.id)
	}
	// the second copy of a ticket that is on the path and among the most unblocking
	rows = crit().rows
	second := -1
	for i, r := range rows {
		if r.id != "" && r.depth == 0 && slices.ContainsFunc(rows[:i], func(q row) bool { return q.id == r.id && q.depth == 0 }) {
			second = i
			break
		}
	}
	if second < 0 {
		t.Fatal("no ticket listed twice in Critical")
	}
	m.list("critical").sel = second
	m.fold(crit(), foldAll)
	if got := m.list("critical").sel; crit().rows[got].id != rows[second].id || slices.IndexFunc(crit().rows, func(q row) bool { return q.id == rows[second].id }) == got {
		t.Fatalf("* moved the cursor from the second copy of %s to row %d", rows[second].id, got)
	}
	// bk in Blocked on its own, and under b once b opens above it: the cursor stays on its own row
	m.prefs.expanded = map[string]bool{}
	m.board.focus = "blocked"
	bl := func() panel {
		ps, _ := m.screen()
		return ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == "blocked" })]
	}
	own := slices.IndexFunc(bl().rows, func(r row) bool { return r.id == "bk" })
	if own < 0 || slices.IndexFunc(bl().rows, func(r row) bool { return r.id == "b" }) > own {
		t.Fatalf("Blocked: bk at %d, not below b", own)
	}
	m.list("blocked").sel = own
	m.fold(bl(), foldAll)
	if r := bl().rows[m.list("blocked").sel]; r.id != "bk" || r.under != "" {
		t.Fatalf("* moved the cursor to %s under %q", r.id, r.under)
	}
}

// The fifth review: a ticket's section headings fit a narrow screen; * keeps the cursor on
// its row when it opens a copy of the same parent and child above it.
func TestReviewRoundFive(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	put := func(x *ticket.Ticket) {
		t.Helper()
		x.Created, x.Updated, x.Type = now, now, cmp.Or(x.Type, "task")
		if err := s.Mutate("put", func() error { return s.Put(x) }); err != nil {
			t.Fatal(err)
		}
	}
	put(&ticket.Ticket{ID: "W", Title: "Outer epic", Status: ticket.Open, Priority: 0, Type: "epic"})
	put(&ticket.Ticket{ID: "X", Title: "Inner epic", Status: ticket.Open, Priority: 3, Type: "epic", Parent: "W"})
	put(&ticket.Ticket{ID: "Y", Title: "Leaf", Status: ticket.Open, Priority: 3, Parent: "X"})
	m := loaded(t, s, Options{}, 40, 30)
	m.show("a")
	for i, l := range strings.Split(m.View(), "\n") {
		if w := lipgloss.Width(l); w > 40 {
			t.Fatalf("line %d of a ticket is %d wide on a 40-wide screen: %q", i, w, ansi.Strip(l))
		}
	}
	m.back()

	m.Update(tea.WindowSizeMsg{Width: 140, Height: 60})
	m.board.focus = "epics"
	m.prefs.expanded = map[string]bool{"X": true}
	ep := func() panel {
		ps, _ := m.screen()
		return ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == "epics" })]
	}
	rows := ep().rows
	y := slices.IndexFunc(rows, func(r row) bool { return r.id == "Y" })
	w := slices.IndexFunc(rows, func(r row) bool { return r.id == "W" })
	if y < 0 || w < 0 || w > y || rows[y].under != "X" || rows[y].depth != 1 {
		t.Fatalf("Epics: W at %d, Y at %d", w, y)
	}
	m.list("epics").sel = y
	m.fold(ep(), foldAll) // opens W above, with X and Y under it
	if got := pathOf(ep().rows, m.list("epics").sel); strings.Join(got, "/") != "X/Y" {
		t.Fatalf("* moved the cursor to %v", got)
	}
}

// The sixth review: a 4-line stacked panel shows a row, not only "+N more"; the small
// board's footer keeps an action's question over a load error; back follows the selection
// a reload moved while a related ticket was open.
func TestReviewRoundSix(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	put := func(x *ticket.Ticket) {
		t.Helper()
		x.Created, x.Updated, x.Type = now, now, cmp.Or(x.Type, "task")
		if err := s.Mutate("put", func() error { return s.Put(x) }); err != nil {
			t.Fatal(err)
		}
	}
	put(&ticket.Ticket{ID: "c2", Title: "Also working", Status: ticket.InProgress, Priority: 2})
	m := loaded(t, s, Options{Act: func(...string) (ActResult, error) { return ActResult{}, nil }}, 100, 16)
	m.focusPanel("active")
	v := ansi.Strip(m.View())
	if len(m.chrome.rects) != 3 || m.chrome.rects[0].h != 4 {
		t.Fatalf("stacked %v", m.chrome.rects)
	}
	if m.list("active").span != 1 || !strings.Contains(v, "Third step") {
		t.Fatalf("a 4-line panel: span %d\n%s", m.list("active").span, v)
	}

	// an action's question stays in sight over a load error
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m.act.ask == nil {
		t.Fatal("n did not ask")
	}
	m.err = errors.New("the store is gone")
	if foot := ansi.Strip(m.View()); !strings.Contains(foot[strings.LastIndex(foot, "\n")+1:], "title:") {
		t.Fatalf("the question is hidden by the error:\n%s", foot)
	}
	m.act.ask, m.err = nil, nil

	// back follows a selection a reload moved while the related ticket was open
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 8})
	m.show("a")
	parent := -1
	for i, l := range m.related() {
		if l.id == "ep" {
			parent = i
		}
	}
	for m.ticket.sel != parent {
		m.relatedStep(1)
	}
	m.View()
	m.Update(tea.KeyMsg{Type: tea.KeyEnter}) // into ep
	m.View()
	put(&ticket.Ticket{ID: "a", Title: strings.Repeat("a much longer title ", 30), Status: ticket.Open, Priority: 1, Parent: "ep"})
	m.reload()
	m.View()
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.View()
	if m.ticket.id != "a" || m.ticket.sel < 0 || m.related()[m.ticket.sel].id != "ep" {
		t.Fatalf("back: %q, the selection %d was dropped", m.ticket.id, m.ticket.sel)
	}
}

// The seventh review: back after a tap follows a reload that moved the tapped ticket; a
// reload that moves the sections ends the heading mark and tab goes on from the top; the
// More menu fits a 10-wide screen.
func TestReviewRoundSeven(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	put := func(x *ticket.Ticket) {
		t.Helper()
		x.Created, x.Updated, x.Type = now, now, cmp.Or(x.Type, "task")
		if err := s.Mutate("put", func() error { return s.Put(x) }); err != nil {
			t.Fatal(err)
		}
	}
	put(&ticket.Ticket{ID: "d", Title: "Long one", Status: ticket.Open, Priority: 2, Parent: "ep",
		Acceptance: "it works", Description: strings.Repeat("a line of the description\n\n", 20)})
	m := loaded(t, s, Options{}, 60, 16)

	// a tap, a reload while the tapped ticket is open, back
	m.show("a")
	m.ticket.sel = -1
	var y int
	for i, l := range strings.Split(ansi.Strip(m.View()), "\n") {
		if strings.Contains(l, "parent") && strings.Contains(l, "ep") {
			y = i
		}
	}
	if y == 0 {
		t.Fatal("no parent line on screen")
	}
	m.Update(tea.MouseMsg{X: 12, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.ticket.id != "ep" {
		t.Fatalf("the tap opened %q", m.ticket.id)
	}
	m.View()
	put(&ticket.Ticket{ID: "a", Title: strings.Repeat("a much longer title ", 30), Status: ticket.Open, Priority: 1, Parent: "ep"})
	m.reload()
	m.View()
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.View()
	if m.ticket.id != "a" || m.ticket.sel < 0 || m.related()[m.ticket.sel].id != "ep" {
		t.Fatalf("back after a tap: %q, selection %d", m.ticket.id, m.ticket.sel)
	}

	// tab to Acceptance; a reload adds a dependency above it, so the page now starts in Relations
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 8})
	m.show("d")
	secs, _, _ := m.sectionsOf()
	acc := 0
	all := ticketDoc(m.d, "d", m.w).out
	for i, l := range secs {
		if strings.Contains(ansi.Strip(all[l]), "Acceptance") {
			acc = i
		}
	}
	m.sectionJump(acc)
	m.View()
	put(&ticket.Ticket{ID: "d", Title: "Long one", Status: ticket.Open, Priority: 2, Parent: "ep", Deps: []string{"b", "c"},
		Acceptance: "it works", Description: strings.Repeat("a line of the description\n\n", 20)})
	m.reload()
	if v := m.View(); m.ticket.head {
		t.Fatalf("the heading mark stayed after the sections moved:\n%s", ansi.Strip(v))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.ticket.sec != acc {
		t.Fatalf("tab after the reload: section %d, want %d (Acceptance again, below the top)", m.ticket.sec, acc)
	}

	// the More menu on a 10-wide screen
	m.back()
	m.Update(tea.WindowSizeMsg{Width: 10, Height: 30})
	m.focusPanel("more")
	for i, l := range strings.Split(m.View(), "\n") {
		if w := lipgloss.Width(l); w > 10 {
			t.Fatalf("line %d is %d wide on a 10-wide screen: %q", i, w, ansi.Strip(l))
		}
	}
}

// The eighth review: a ticket's children line fits a 25-wide screen; a ticket that
// disappears leaves no stack to go back through; a panel drawn alone fills the screen.
func TestReviewRoundEight(t *testing.T) {
	s := fixture(t)
	m := loaded(t, s, Options{}, 25, 30)
	m.show("ep")
	for i, l := range strings.Split(m.View(), "\n") {
		if w := lipgloss.Width(l); w > 25 {
			t.Fatalf("line %d is %d wide on a 25-wide screen: %q", i, w, ansi.Strip(l))
		}
	}
	m.show("b") // ep is on the stack
	m.relatedStep(1)
	if m.ticket.sel < 0 {
		t.Fatal("nothing selected in b")
	}
	m.ticket.id = "b-gone" // as if b went away in a reload (the store cannot delete yet)
	m.View()
	if m.ticket.id != "" || len(m.ticket.stack) != 0 || m.ticket.sel != -1 {
		t.Fatalf("after the ticket went: detail %q, stack %v, selection %d", m.ticket.id, m.ticket.stack, m.ticket.sel)
	}
	m.show("a")
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.ticket.id != "" {
		t.Fatalf("back from a ticket opened from the board went to %q", m.ticket.id)
	}

	m.Update(tea.WindowSizeMsg{Width: 48, Height: 45})
	ps := m.d.panels("", m.prefs)
	bar := m.tabLayout(ps)
	var only panelID
	for _, p := range ps { // a panel without a tab: alone, at full height
		if p.key != "more" && !slices.Contains(bar.keys, p.key) && want(p) < 45-4 {
			only = p.key
		}
	}
	m.focusPanel(only)
	m.View()
	if len(m.chrome.rects) != 1 || m.chrome.rects[0].h != 45-4 {
		t.Fatalf("%s alone: %v", only, m.chrome.rects)
	}
}

// The ninth review: tiny screens draw without a panic; - in Activity leaves the trees as
// they are; the More button stays in the bar when the panel shown has a long name.
func TestReviewRoundNine(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 48, 6)
	for h := 1; h <= 6; h++ {
		m.Update(tea.WindowSizeMsg{Width: 48, Height: h})
		for _, p := range m.d.panels("", m.prefs) {
			m.focusPanel(p.key)
			m.View() // no panic
		}
	}

	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.prefs.expanded = map[string]bool{"c": true} // as if c had children open elsewhere
	m.board.focus = "activity"
	ps, _ := m.screen()
	act := ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == "activity" })]
	i := slices.IndexFunc(act.rows, func(r row) bool { return r.id == "c" })
	if i < 0 {
		t.Fatal("no Activity row for c")
	}
	m.list("activity").sel = i
	m.fold(act, foldClose)
	if !m.prefs.expanded["c"] {
		t.Fatal("- in Activity folded c's tree")
	}

	for w := 30; w <= 109; w++ {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 25})
		ps := m.d.panels("", m.prefs)
		bar := m.tabLayout(ps)
		if barWidth(append(slices.Clone(bar.labels), "!More ▾")) > w {
			continue // too narrow for More next to the primary tabs at all (an older limit)
		}
		for _, p := range ps {
			if p.key == "more" || slices.Contains(bar.keys, p.key) {
				continue
			}
			m.focusPanel(p.key)
			if line := strings.Split(ansi.Strip(m.View()), "\n")[2]; !strings.Contains(line, "▾]") {
				t.Fatalf("%d wide, %s shown: no More button in %q", w, p.key, line)
			}
		}
	}
}

// The tenth review: no screen draws more lines than the terminal has.
func TestReviewRoundTen(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 48, 6)
	for _, w := range []int{48, 140} {
		for h := 1; h <= 9; h++ {
			m.Update(tea.WindowSizeMsg{Width: w, Height: h})
			for _, p := range append(m.d.panels("", m.prefs), panel{key: "more"}) {
				m.focusPanel(p.key)
				if n := strings.Count(m.View(), "\n") + 1; n > h {
					t.Fatalf("%dx%d, %s: %d lines", w, h, p.key, n)
				}
			}
			m.show("ep")
			if n := strings.Count(m.View(), "\n") + 1; n > h {
				t.Fatalf("%dx%d, a ticket: %d lines", w, h, n)
			}
			m.back()
		}
	}
}

// The eleventh review: opening a tree in one panel leaves the cursors of the others on their
// tickets; the More menu's "+N more" line fits the width, and a tap on it opens nothing.
func TestReviewRoundEleven(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	for _, x := range []*ticket.Ticket{
		{ID: "x", Title: "Blocker", Status: ticket.Open, Priority: 1},
		{ID: "p", Title: "Blocked parent", Status: ticket.Open, Priority: 1, Deps: []string{"x"}},
		{ID: "p1", Title: "Its first child", Status: ticket.Open, Priority: 2, Parent: "p"},
		{ID: "p2", Title: "Its second child", Status: ticket.Open, Priority: 2, Parent: "p"},
		{ID: "z", Title: "Also blocked", Status: ticket.Open, Priority: 2, Deps: []string{"x"}},
	} {
		x.Created, x.Updated, x.Type = now, now, "task"
		if err := s.Mutate("put", func() error { return s.Put(x) }); err != nil {
			t.Fatal(err)
		}
	}
	m := loaded(t, s, Options{}, 140, 40)
	ps, _ := m.screen()
	var a, b panel
	var id string
	for _, p := range ps { // a parent listed in two panels, with a row below it in the second
		for _, r := range p.rows {
			if !r.kids || r.depth > 0 {
				continue
			}
			for _, q := range ps {
				k := slices.IndexFunc(q.rows, func(x row) bool { return x.id == r.id })
				if q.key != p.key && k >= 0 && k < len(q.rows)-1 && id == "" {
					a, b, id = p, q, r.id
					m.list(b.key).sel = len(q.rows) - 1
				}
			}
		}
	}
	if id == "" {
		t.Fatal("no parent in two panels")
	}
	was := b.rows[m.list(b.key).sel].id
	m.list(a.key).sel = slices.IndexFunc(a.rows, func(x row) bool { return x.id == id })
	m.fold(a, foldOpen)
	ps, _ = m.screen()
	q := ps[slices.IndexFunc(ps, func(x panel) bool { return x.key == b.key })]
	if len(q.rows) == len(b.rows) {
		t.Fatalf("%s did not open %s in %s", a.key, id, b.key)
	}
	if got := q.rows[m.list(b.key).sel].id; got != was {
		t.Fatalf("+ on %s in %s moved %s's cursor from %s to %s", id, a.key, b.key, was, got)
	}

	for _, w := range []int{10, 16, 20, 48} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 8})
		m.focusPanel("more")
		lines := strings.Split(m.View(), "\n")
		for i, l := range lines {
			if lw := lipgloss.Width(l); lw > w {
				t.Fatalf("%dx8 More: line %d is %d wide: %q", w, i, lw, ansi.Strip(l))
			}
		}
		y := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(ansi.Strip(l), "… +") })
		if y < 0 {
			t.Fatalf("%dx8: no +N more line", w)
		}
		hidden := m.chrome.hits[slices.IndexFunc(m.chrome.hits, func(h hit) bool { return h.more })].idx
		m.Update(tea.MouseMsg{X: 1, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		if m.list("more").sel != hidden {
			t.Fatalf("%dx8: the tap on +N more selected %d, not the hidden entry %d", w, m.list("more").sel, hidden)
		}
		if m.board.focus != "more" || m.ticket.id != "" {
			t.Fatalf("%dx8: the tap on +N more opened %q %q", w, m.board.focus, m.ticket.id)
		}
	}
}

// The twelfth review: a Scopes row too narrow for the bar and its rest has no bar; folding a parent
// listed twice keeps a cursor on the copy it was under; back shows the restored selection
// after the screen shrank.
func TestReviewRoundTwelve(t *testing.T) {
	m := loaded(t, scoped(t), Options{}, 48, 45)
	sp, _ := m.d.scopes(m.prefs.scopeFind)
	for _, r := range sp.rows {
		if l := ansi.Strip(trunc(r.fitted(46).line(), 46)); strings.ContainsAny(l, "█░") {
			t.Fatalf("46 wide, a bar where the rest has no room: %q", l)
		}
	}

	rows := []row{{id: "p", kids: true}, {id: "c", depth: 1, under: "p"}, {id: "q"}, {id: "p", kids: true}, {id: "c", depth: 1, under: "p"}}
	at := placeOf(rows, 4) // c under the second p
	folded := []row{{id: "p", kids: true}, {id: "q"}, {id: "p", kids: true}}
	if j := at.find(folded); j != 2 {
		t.Fatalf("folded: the cursor went to row %d, want the second p (2)", j)
	}

	m = loaded(t, fixture(t), Options{}, 60, 30)
	m.show("ep")
	m.View()
	last := m.related()[len(m.related())-1]
	for m.ticket.sel < 0 || m.related()[m.ticket.sel].id != last.id {
		m.relatedStep(1)
	}
	m.View()
	if m.ticket.line < 6 {
		t.Fatalf("the last related ticket is on line %d: in sight on a 6-line screen", m.ticket.line)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.View()
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 6})
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.View()
	if m.ticket.id != "ep" || m.ticket.sel < 0 || m.related()[m.ticket.sel].id != last.id {
		t.Fatalf("back on a shrunk screen: %q, selection %d", m.ticket.id, m.ticket.sel)
	}
}

// The thirteenth review: + on the second copy of a ticket in one panel keeps the cursor on
// that copy; an empty panel's line is cut to the box, which keeps its height.
func TestReviewRoundThirteen(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	for _, x := range []*ticket.Ticket{
		{ID: "x", Title: "Blocker", Status: ticket.Open, Priority: 1},
		{ID: "p", Title: "Blocked parent", Status: ticket.Open, Priority: 1, Deps: []string{"x"}},
		{ID: "p1", Title: "Its first child", Status: ticket.Open, Priority: 2, Parent: "p"},
		{ID: "z", Title: "Waits on p", Status: ticket.Open, Priority: 1, Deps: []string{"p"}},
		{ID: "z2", Title: "Also waits on p", Status: ticket.Open, Priority: 1, Deps: []string{"p"}},
	} {
		x.Created, x.Updated, x.Type = now, now, "task"
		if err := s.Mutate("put", func() error { return s.Put(x) }); err != nil {
			t.Fatal(err)
		}
	}
	m := loaded(t, s, Options{}, 140, 60)
	ps, _ := m.screen()
	var p panel
	second := -1
	for _, q := range ps {
		seen := map[string]bool{}
		for i, r := range q.rows {
			if r.kids && seen[r.id] && second < 0 {
				p, second = q, i
			}
			seen[r.id] = r.kids
		}
	}
	if second < 0 {
		t.Fatal("no panel lists a parent twice")
	}
	id := p.rows[second].id
	m.list(p.key).sel = second
	m.fold(p, foldOpen)
	ps, _ = m.screen()
	q := ps[slices.IndexFunc(ps, func(x panel) bool { return x.key == p.key })]
	if j := m.list(p.key).sel; j == second || q.rows[j].id != id || placeOf(q.rows, j).nth[0] != 1 {
		t.Fatalf("+ on the second %s in %s: the cursor is on row %d (%q)", id, p.key, j, q.rows[j].id)
	}

	b := box(panel{key: "x", title: "Empty", empty: "no dependencies on other scopes at all"}, 25, 7, -1, 0, false)
	if n := strings.Count(b, "\n") + 1; n != 7 {
		t.Fatalf("an empty box 7 high has %d lines:\n%s", n, b)
	}
}

// The fourteenth review: the small board's footer shows the search being typed over an
// error; the More menu says "+N more" whenever entries are hidden below.
func TestReviewRoundFourteen(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 80, 24)
	m.err = errors.New("the store is gone")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("zq")})
	if v := ansi.Strip(m.View()); !strings.Contains(v[strings.LastIndex(v, "\n")+1:], "find: zq") {
		t.Fatalf("the search is hidden by the error:\n%s", v)
	}
	m.board.filtering, m.board.filter, m.err = false, "", nil

	for _, w := range []int{30, 48, 60, 95} {
		for h := 8; h <= 30; h++ { // from 8: the menu's least height fits
			m.Update(tea.WindowSizeMsg{Width: w, Height: h})
			m.focusPanel("more")
			for _, sel := range []int{0, 1, 2} {
				m.list("more").sel, m.list("more").off = sel, 0
				v := ansi.Strip(m.View())
				ps, _ := m.screen()
				n := len(ps[slices.IndexFunc(ps, func(q panel) bool { return q.key == "more" })].rows)
				if m.list("more").off+m.list("more").span < n && !strings.Contains(v, "… +") {
					t.Fatalf("%dx%d: %d of %d entries shown and no +N more:\n%s", w, h, m.list("more").span, n, v)
				}
			}
		}
	}
}

// The fifteenth review: a long search being typed fits the footer on both layouts, its
// end and cursor in sight.
func TestReviewRoundFifteen(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 48, 24)
	long := "a search much longer than the screen is wide xyz"
	for _, w := range []int{48, 80, 140} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 40})
		m.board.filtering, m.board.filter = true, long+strings.Repeat("q", w)
		v := m.View()
		foot := v[strings.LastIndex(v, "\n")+1:]
		if lw := lipgloss.Width(foot); lw > w || !strings.HasSuffix(ansi.Strip(foot), "qq█") {
			t.Fatalf("%d wide: the footer is %d wide: %q", w, lw, ansi.Strip(foot))
		}
		m.board.filter = "ab"
		if v := ansi.Strip(m.View()); !strings.Contains(v, "ab█  enter") {
			t.Fatalf("%d wide: a short search lost its hint", w)
		}
	}
}

// The sixteenth review: a button bar cuts its tail, never the last button; the scope search
// and an action's question keep the end of what is typed in sight; scrolling away and back
// to the same place still counts as scrolled for tab.
func TestReviewRoundSixteen(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	d := &ticket.Ticket{ID: "d", Title: "Long one", Status: ticket.Open, Priority: 2, Parent: "ep", Created: now, Updated: now, Type: "task",
		Acceptance: "it works", Description: "short"}
	if err := s.Mutate("put", func() error { return s.Put(d) }); err != nil {
		t.Fatal(err)
	}
	m := loaded(t, s, Options{Act: func(...string) (ActResult, error) { return ActResult{}, nil }}, 40, 24)
	for w := 30; w <= 130; w++ {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		v := ansi.Strip(m.View())
		foot := v[strings.LastIndex(v, "\n")+1:]
		if strings.Count(foot, "[") != strings.Count(foot, "]") {
			t.Fatalf("%d wide: a button is cut: %q", w, foot)
		}
	}

	labels := []string{"/ find", "s sync", "i stats", "? help", "q"}
	m.w = barWidth(labels) // the buttons end at the edge
	line := ansi.Strip(m.bar(0, labels, "tap: open · swipe: scroll", nil, func(int) button { return button{} }))
	if !strings.HasSuffix(line, "[q]") {
		t.Fatalf("%d wide: the tail cut the last button: %q", m.w, line)
	}

	m.Update(tea.WindowSizeMsg{Width: 48, Height: 24})
	long := strings.Repeat("x", 60) + "END"
	m.board.scopeTyping, m.prefs.scopeFind = true, long
	if v := ansi.Strip(m.View()); !strings.HasSuffix(v, "END█") {
		t.Fatalf("the scope search hides its end:\n%s", v[strings.LastIndex(v, "\n")+1:])
	}
	m.board.scopeTyping, m.prefs.scopeFind = false, ""
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m.act.ask == nil {
		t.Fatal("n did not ask")
	}
	m.act.ask.input = long
	if v := ansi.Strip(m.View()); !strings.HasSuffix(v, "END█") {
		t.Fatalf("the title being typed hides its end:\n%s", v[strings.LastIndex(v, "\n")+1:])
	}
	m.act.ask = nil

	m.Update(tea.WindowSizeMsg{Width: 100, Height: 12})
	m.show("d")
	secs, _, _ := m.sectionsOf()
	m.sectionJump(len(secs) - 1) // the last, clamped at the bottom: the top is an earlier section
	m.View()
	if m.ticket.off >= secs[len(secs)-1] {
		t.Fatalf("the last section is not clamped (off %d, section at %d)", m.ticket.off, secs[len(secs)-1])
	}
	m.Update(tea.MouseMsg{X: 1, Y: 3, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp})
	m.Update(tea.MouseMsg{X: 1, Y: 3, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	m.View()
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.ticket.sec != 1 {
		t.Fatalf("tab after scrolling away and back: section %d, want 1 (after the top, which is in sight)", m.ticket.sec)
	}
}

// The seventeenth review: a typed line keeps its cursor when even its label is too wide.
func TestReviewRoundSeventeen(t *testing.T) {
	for w := 3; w <= 20; w++ {
		l := typing(sTitle.Render("find scope: "), "abc", "  enter ok · esc clear", w)
		if lw := lipgloss.Width(l); lw > w || !strings.HasSuffix(ansi.Strip(l), "c█") {
			t.Fatalf("%d wide: %q (%d)", w, ansi.Strip(l), lw)
		}
	}
}

// The eighteenth review: a search on a short screen still stacks Now, Review and Next; a
// wide last character stays in sight with the cursor.
func TestReviewRoundEighteen(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 50, 18)
	m.board.filter = "step"
	m.focusPanel("active")
	m.View()
	var keys []panelID
	for _, r := range m.chrome.rects {
		keys = append(keys, r.key)
	}
	if len(keys) < 3 || !slices.Equal(keys[:3], []panelID{pActive, pReview, pReady}) {
		t.Fatalf("50x18 with a search: %v", keys)
	}
	m.focusPanel("found")
	m.View()
	if len(m.chrome.rects) == 0 || m.chrome.rects[0].key != "found" {
		t.Fatalf("the search results: %v", m.chrome.rects)
	}

	for w := 0; w <= 2; w++ {
		for _, text := range []string{"a", "界"} {
			if l := typing("", text, "", w); lipgloss.Width(l) > w {
				t.Fatalf("%d wide, %q: %q", w, text, l)
			}
		}
	}
	for w := 3; w <= 6; w++ {
		l := typing(sTitle.Render("find scope: "), "ab界", "", w)
		if lw := lipgloss.Width(l); lw > w || !strings.HasSuffix(ansi.Strip(l), "界█") {
			t.Fatalf("%d wide: %q (%d)", w, ansi.Strip(l), lw)
		}
	}
}

// Now, Review and Next are 1, 2 and 3 on every screen, the focus starts on Now, and each
// frame shows the digit that jumps to it; a box too narrow for the digit keeps its border.
func TestSameNumbersOnEveryScreen(t *testing.T) {
	for _, c := range []struct {
		sz     [2]int
		filter string
	}{{[2]int{140, 40}, ""}, {[2]int{110, 30}, ""}, {[2]int{100, 28}, ""}, {[2]int{60, 20}, ""}, {[2]int{40, 14}, ""},
		{[2]int{140, 40}, "step"}, {[2]int{60, 20}, "step"}, {[2]int{60, 40}, "step"}} {
		sz := c.sz
		m := loaded(t, fixture(t), Options{}, sz[0], sz[1])
		if m.board.focus != "active" {
			t.Fatalf("%v: the focus starts on %q", sz, m.board.focus)
		}
		m.board.filter = c.filter // searching: the results come after Now, Review and Next
		for d, want := range []panelID{pActive, pReview, pReady} {
			m.Update(keyNamed(string(rune('1' + d))))
			if m.board.focus != want {
				t.Fatalf("%v: %d focuses %q, want %q", sz, d+1, m.board.focus, want)
			}
		}
		v := ansi.Strip(m.View())
		for key, n := range m.chrome.nums { // the digit drawn on a frame is the one that focuses it
			if !strings.Contains(v, fmt.Sprintf("╭─(%d)", n)) {
				if slices.ContainsFunc(m.chrome.rects, func(r rect) bool { return r.key == key }) {
					t.Fatalf("%v: %s is drawn without its digit %d", sz, key, n)
				}
				continue
			}
			m.Update(keyNamed(fmt.Sprint(n)))
			if m.board.focus != key {
				t.Fatalf("%v: %d focuses %q, its frame says %s", sz, n, m.board.focus, key)
			}
		}
	}
	if b := numbered("╭───╮", 3); b != "╭───╮" {
		t.Fatalf("a narrow box: %q", b)
	}
}

// joinIDs joins panel ids as strings.Join joins strings.
func joinIDs(ids []panelID, sep string) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = string(id)
	}
	return strings.Join(s, sep)
}
