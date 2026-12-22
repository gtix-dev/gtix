package monitor

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

func TestInsightsPageFitsAndIsReachable(t *testing.T) {
	s := fixture(t)
	for _, size := range [][2]int{{48, 45}, {100, 30}, {202, 54}} {
		m := newModel(s, Options{Interval: time.Hour})
		var err error
		if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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
	d, err := load(newBackend(s), Options{}, prefs{})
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
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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

// The Insights page is navigated as the board is: every box is a stop (its items, or the
// title of a box without any), tab, ←/→ and the digits move between boxes, j/k between
// items, enter opens; a selection is always there and stays on screen while scrolling.
func TestInsightsKeyboardSelection(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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

// The scroll keys work in the ticket view (page = height-2) and on the insights page
// (page = height-4).
func TestScrollKeysInTicketAndInsights(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 120, 22)
	m.show("a")
	steps := []struct {
		k    tea.KeyMsg
		want int
	}{
		{tea.KeyMsg{Type: tea.KeyCtrlD}, 10}, {runeKey('u'), 0}, {tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}, 20},
		{tea.KeyMsg{Type: tea.KeyPgUp}, 0}, {tea.KeyMsg{Type: tea.KeyEnd}, 1 << 30}, {runeKey('g'), 0},
	}
	for _, s := range steps {
		m.Update(s.k)
		if m.ticket.id != "a" || m.ticket.off != s.want {
			t.Fatalf("ticket view %q: off %d want %d (detail %q)", s.k.String(), m.ticket.off, s.want, m.ticket.id)
		}
	}
	m.back()
	m.Update(runeKey('i'))
	if !m.ins.on {
		t.Fatal("i did not open insights")
	}
	m.Update(runeKey('d'))
	if m.ins.off != 9 {
		t.Fatalf("insights d: off %d", m.ins.off)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	if m.ins.off != 0 {
		t.Fatalf("insights ctrl+u: off %d", m.ins.off)
	}
}

// scrollKey moves a line offset like the panels: one line, half a page, a page, the ends;
// it never goes above the top and reports keys it does not know.
func TestScrollKey(t *testing.T) {
	cases := []struct {
		key        string
		start, end int
	}{
		{"j", 5, 6}, {"down", 5, 6}, {"k", 5, 4}, {"up", 0, 0},
		{"ctrl+d", 0, 5}, {"d", 3, 8}, {"ctrl+u", 8, 3}, {"u", 2, 0},
		{"pgdown", 1, 11}, {"f", 0, 10}, {" ", 0, 10}, {"pgup", 15, 5}, {"b", 4, 0},
		{"g", 7, 0}, {"home", 7, 0}, {"G", 0, 1 << 30}, {"end", 0, 1 << 30},
	}
	for _, c := range cases {
		off := c.start
		if !scrollKey(&off, c.key, 10) || off != c.end {
			t.Errorf("%q from %d: got %d, want %d", c.key, c.start, off, c.end)
		}
	}
	off := 4
	if scrollKey(&off, "x", 10) || off != 4 {
		t.Errorf("unknown key: used, off %d", off)
	}
}
