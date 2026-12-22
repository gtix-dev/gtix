package monitor

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/ticket"
)

func TestDetailEndKeyGoesToBottom(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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
		if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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

// Y copies a ticket as markdown: a heading with the id and title, a line with status,
// priority, type and labels, then the description and the acceptance criteria.
func TestTicketMarkdown(t *testing.T) {
	full := &ticket.Ticket{ID: "gt-1", Title: "Fix the parser", Status: ticket.InReview, Priority: 1, Type: "bug",
		Labels: []string{"parser", "m1"}, Description: "\nIt breaks on `x`.\n\n", Acceptance: "- parses x\n- no panic\n"}
	want := "# gt-1: Fix the parser\n\nin_review · P1 · bug · parser, m1\n\nIt breaks on `x`.\n\n## Acceptance criteria\n\n- parses x\n- no panic\n"
	if got := ticketMarkdown(full); got != want {
		t.Errorf("full ticket:\n got %q\nwant %q", got, want)
	}
	bare := &ticket.Ticket{ID: "gt-2", Title: "Bare", Status: ticket.Open, Priority: 3, Type: "task"}
	if got := ticketMarkdown(bare); got != "# gt-2: Bare\n\nopen · P3 · task\n" {
		t.Errorf("bare ticket: %q", got)
	}
}

// The ticket view renders the markdown subset tickets use: headings, bullets and numbered
// items with a hanging indent, fenced code kept verbatim with a bar, runs of blank lines
// collapsed, and trailing blank lines dropped.
func TestMarkdownRendering(t *testing.T) {
	text := "## Plan\n\n\n" +
		"- first item that is long enough to wrap at this width\n" +
		"  * nested\n" +
		"2) second\n" +
		"plain **bold** and `code`\n" +
		"```go\n" +
		"x := 1\tdone\n" +
		"```\n\n\n"
	got := markdown(text, 30, "> ")
	var plain []string
	for _, l := range got {
		plain = append(plain, ansi.Strip(l))
	}
	want := []string{
		"> Plan",
		"",
		"> • first item that is long",
		">   enough to wrap at this",
		">   width",
		">   • nested",
		"> 2) second",
		"> plain bold and code",
		"> │ x := 1    done",
	}
	if strings.Join(plain, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(plain, "\n"), strings.Join(want, "\n"))
	}
	if !strings.Contains(got[7], sBold.Render("bold")) || !strings.Contains(got[7], sCode.Render("code")) {
		t.Errorf("inline styles missing: %q", got[7])
	}
	if out := markdown("\n\n", 30, ""); len(out) != 0 {
		t.Errorf("blank text rendered %q", out)
	}
}

// A long code line is hard-wrapped, each part with the bar.
func TestMarkdownWrapsLongCode(t *testing.T) {
	got := markdown("```\n"+strings.Repeat("x", 25)+"\n```", 20, "")
	if len(got) != 2 {
		t.Fatalf("got %q", got)
	}
	for _, l := range got {
		if !strings.HasPrefix(ansi.Strip(l), "│ x") {
			t.Errorf("code part without its bar: %q", ansi.Strip(l))
		}
	}
}

// Inline code is shown verbatim, even when it contains ** (Python's **kwargs).
func TestInlineCodeKeepsStars(t *testing.T) {
	if got := ansi.Strip(inline("call `f(**kw)` or `g(**kw)`")); got != "call f(**kw) or g(**kw)" {
		t.Fatalf("got %q", got)
	}
	if got := ansi.Strip(inline("**bold** then `a**b` and **more**")); got != "bold then a**b and more" {
		t.Fatalf("got %q", got)
	}
}

// A ticket created in the background opens while a filter is typed: typing ends, so the keys
// go to the ticket.
func TestCreatedTicketOpensOverTyping(t *testing.T) {
	m := loaded(t, fixture(t), Options{Act: func(...string) (ActResult, error) { return ActResult{}, nil }}, 140, 40)
	m.Update(runeKey('/'))
	m.Update(actDoneMsg{verb: verbCreate, res: ActResult{CreatedID: "a"}})
	if m.ticket.id != "a" || m.board.filtering {
		t.Fatalf("detail %q filtering %v", m.ticket.id, m.board.filtering)
	}
	m.back()
	m.board.scopeTyping = true // a scope search typed meanwhile
	m.Update(actDoneMsg{verb: verbCreate, res: ActResult{CreatedID: "b"}})
	if m.ticket.id != "b" || m.board.scopeTyping {
		t.Fatalf("detail %q scopeTyping %v", m.ticket.id, m.board.scopeTyping)
	}
}
