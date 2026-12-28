package monitor

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/ticket"
)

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
	pressDigitOf(t, m, "blocked")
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
	pressDigitOf(t, m, "ready")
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
	search(t, m, "Big") // the epic matches, its children do not
	pressDigitOf(t, m, "epics")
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
	pressDigitOf(t, m, "epics")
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
	pressDigitOf(t, m, "ready")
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
	pressDigitOf(t, m, "critical")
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
	pressDigitOf(t, m, "blocked")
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
	pressDigitOf(t, m, "epics")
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
	pressDigitOf(t, m, "activity")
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

	// More has its button from 22 wide on (28 with a filter's Found tab): the counts, then the
	// longer names make room, and no tab keeps its count once the primary ones dropped theirs
	for _, f := range []struct {
		filter string
		from   int
	}{{"", 22}, {"a", 28}} {
		m.board.filter = f.filter
		for w := f.from; w <= 109; w++ {
			m.Update(tea.WindowSizeMsg{Width: w, Height: 25})
			for _, p := range m.d.panels(f.filter, m.prefs) {
				m.focusPanel(p.key)
				line := strings.Split(ansi.Strip(m.View()), "\n")[2]
				if !strings.Contains(line, "▾]") {
					t.Fatalf("%d wide, %s shown: no More button in %q", w, p.key, line)
				}
				if strings.HasPrefix(line, "[Now]") && regexp.MustCompile(`\[[^]]* \d+\]`).MatchString(line) {
					t.Fatalf("%d wide: a tab keeps its count next to the bare ones in %q", w, line)
				}
			}
		}
	}
	m.board.filter = ""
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
		if x.ID == "p" { // in Epics and in Blocked
			x.Type = ticket.TypeEpic
		}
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
	if v := ansi.Strip(m.View()); !strings.HasSuffix(v, "END█  enter · esc cancel") {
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

// Once the primary tabs dropped their counts for More, a secondary tab that fits has none
// either: two-digit counts make room for Epics only without them.
func TestNarrowTabsHaveNoCounts(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 38, 25)
	ps := panelList{
		{key: pActive, short: "Now", n: 12}, {key: pReview, short: "Review", n: 10},
		{key: pReady, short: "Next", n: 15}, {key: pEpics, short: "Epics", n: 3},
	}
	bar := m.tabLayout(ps)
	if want := []string{"Now", "Review", "Next", "Epics"}; !slices.Equal(bar.labels, want) {
		t.Fatalf("38 wide: tabs %q, want %q", bar.labels, want)
	}
}

// On the wide dashboard Epics is under Ready, and a long Ready list keeps to readyRows while
// Epics wants room; with room to spare Ready shows every row.
func TestReadyLeavesEpicsRoom(t *testing.T) {
	rows := func(n int) []row { return make([]row, n) }
	col := []panel{{key: pActive, rows: rows(1)}, {key: pReview, rows: rows(1)}, {key: pReady, rows: rows(30)}, {key: pEpics, rows: rows(40)}}
	hs := share(col, 40, 4)
	if hs[2] != readyRows+boxChrome || hs[3] != 40-hs[0]-hs[1]-hs[2] {
		t.Fatalf("Ready and Epics get %d and %d of 40 lines (%v)", hs[2], hs[3], hs)
	}
	if hs := share(col, 120, 4); hs[2] != 30+boxChrome {
		t.Fatalf("with room to spare Ready gets %d lines, want all %d", hs[2], 30+boxChrome)
	}
	m := loaded(t, fixture(t), Options{}, 140, 40)
	ps := m.d.panels("", m.prefs)
	lay := makeLayout(ps, 140)
	if !slices.ContainsFunc(lay.cols[0], func(i int) bool { return ps[i].key == pEpics }) {
		t.Fatal("Epics is not in the dashboard's left column")
	}
}

// The stacked small board caps Ready too: a long list leaves room for Epics below it.
func TestStackedReadyLeavesRoom(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 100, 30)
	rows := func(n int) []row { return make([]row, n) }
	ps := panelList{
		{key: pActive, short: "Now", rows: rows(1), n: 1}, {key: pReview, short: "Review", rows: rows(1), n: 1},
		{key: pReady, short: "Next", rows: rows(30), n: 30}, {key: pEpics, short: "Epics", rows: rows(4), n: 4},
	}
	if band := panelList(m.stacked(ps, ps[2])); !band.has(pEpics) {
		t.Fatalf("30 high with 30 ready tickets: the stack is %d panels, without Epics", len(band))
	}
}
