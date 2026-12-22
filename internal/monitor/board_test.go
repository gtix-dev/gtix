package monitor

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/ticket"
)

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
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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
		if m.d, err = load(m.b, m.o, m.prefs); err != nil {
			t.Fatal(err)
		}
		m.Update(size)
		pressDigitOf(t, m, "ready")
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
		if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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

// The keys no other test presses: ctrl+c, editing the search, Insights' scope, sync and
// reload, c doing nothing, v switching the layout every press and a panel number on the board.
func TestRemainingKeys(t *testing.T) {
	s := scoped(t)
	m := newModel(s, Options{Interval: time.Hour, Scope: func() Origin { return Origin{Name: "f1", How: coderepo.HowBound, Text: "bound"} }})
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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
	key("A") // no key: the view is chosen in the Scopes panel only
	if m.o.All || !m.ins.on {
		t.Fatalf("A on Insights: all %v insights %v", m.o.All, m.ins.on)
	}
	key("s") // this store has no git: nothing to sync, Insights stays
	key("r")
	if !m.ins.on {
		t.Fatal("s or r left Insights")
	}
	key("i")
	key("A")

	focus := m.board.focus
	key("c") // no key: Closed is a panel like the others
	if m.board.focus != focus {
		t.Fatalf("c: focus %q", m.board.focus)
	}
	before := m.board.layout
	for i := range 4 { // every v switches what is shown: tabs, dashboard, tabs, ...
		tabbed := m.tabbed()
		key("v")
		if m.tabbed() == tabbed {
			t.Fatalf("v number %d did not switch the layout (tabbed %v)", i+1, tabbed)
		}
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

// A row whose ticket has children is marked ▸; + shows them under it (▾), open first, closed
// last, indented; - on a child folds its parent and selects it; * opens or folds them all; a
// tap on the marker folds, a tap on the row opens the ticket.
func TestBoardExpandsChildren(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 202, 54)
	pressDigitOf(t, m, "epics")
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
	pressDigitOf(t, m, "ready")
	key("+") // a row without children: says so
	if !strings.Contains(m.chrome.note, "has no children") {
		t.Fatalf("+ on a row without children: note %q", m.chrome.note)
	}
	pressDigitOf(t, m, "epics")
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
		if c.filter != "" { // searching: the results come after Now, Review and Next
			search(t, m, c.filter)
		}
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

// ctrl+c quits at once, also while a search is typed; the footer's last button quits only
// when there is nothing to go back from: with a search it goes back (clears it).
func TestCtrlCAndTheQuitButtonWithASearch(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 160, 40)
	m.Update(runeKey('/'))
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC}); cmd == nil {
		t.Fatal("ctrl+c while typing a search did not quit")
	}
	m.Update(runeKey('x'))
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if v := ansi.Strip(m.View()); strings.Contains(v, "[q quit]") || !strings.Contains(v, "[◀ back]") {
		t.Fatalf("with a search the last button must go back:\n%s", lastLine(v))
	}
	x, y := at(t, m.View(), "◀ back")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if v := ansi.Strip(m.View()); m.board.filter != "" || !strings.Contains(v, "[q quit]") {
		t.Fatalf("◀ back did not clear the search (%q):\n%s", m.board.filter, lastLine(v))
	}
}

// firstField is the first word without a trailing colon.
func TestFirstField(t *testing.T) {
	for in, want := range map[string]string{"": "", "   ": "", "blocker: disk full": "blocker", "  progress  x": "progress", "a:b c": "a:b"} {
		if got := firstField(in); got != want {
			t.Errorf("firstField(%q) = %q, want %q", in, got, want)
		}
	}
}

func lastLine(s string) string { return s[strings.LastIndex(s, "\n")+1:] }
