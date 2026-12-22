package monitor

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/ticket"
)

func TestPhoneLayoutUsesTabsCardsAndMenu(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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

// On a small screen the primary panels are stacked, full width and each as tall as its rows,
// so in progress, in review and next are all in sight: a tap opens a ticket in any of them,
// and the wheel scrolls the panel under the pointer. A screen too short for three falls back
// to one panel at a time, and the More menu still opens one panel.
func TestSmallScreenStacksThePrimaryPanels(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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
	pressDigitOf(t, m, "active")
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
	search(t, m, "step")
	pressDigitOf(t, m, "active")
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
	pressDigitOf(t, m, "active")
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 14})
	view = ansi.Strip(m.View())
	if len(m.chrome.rects) != 1 || strings.Contains(view, "In review (") {
		t.Fatalf("a short screen stacked:\n%s", view)
	}
	// there the panel's title names the search, and moving down keeps the selected row in sight
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 10}) // wide enough for the title, too short to stack
	search(t, m, "step")
	if m.board.focus != pFound { // a search goes to its results; Found has no digit
		t.Fatalf("after a search: %q", m.board.focus)
	}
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
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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

// Back from the More menu returns to the tab left for it (or for a panel without a tab); a
// panel without a tab goes back to the menu first. More has no digit; a panel's digit is the
// same at every width.
func TestBackFromMoreAndFixedDigits(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 60, 20)
	m.View()
	press := func(keys ...string) {
		for _, k := range keys {
			m.Update(keyNamed(k))
			m.View()
		}
	}
	press("2", "m")
	if m.board.focus != pMore {
		t.Fatalf("m: %q", m.board.focus)
	}
	press("esc")
	if m.board.focus != pReview {
		t.Fatalf("back from More opened on Review: %q", m.board.focus)
	}
	press("m", "j", "enter") // a panel from the menu
	if m.board.focus == pMore || m.hasTab(m.board.focus) {
		t.Fatalf("the menu did not open a panel without a tab: %q", m.board.focus)
	}
	press("esc")
	if m.board.focus != pMore {
		t.Fatalf("back from a menu panel: %q", m.board.focus)
	}
	press("esc")
	if m.board.focus != pReview {
		t.Fatalf("back from More, after a menu panel: %q", m.board.focus)
	}
	press("5", "esc") // Blocked has no tab: back goes to the menu, then to Review, the tab left
	if m.board.focus != pMore {
		t.Fatalf("back from Blocked: %q", m.board.focus)
	}
	press("esc")
	if m.board.focus != pReview {
		t.Fatalf("back from More after Blocked: %q", m.board.focus)
	}
	press("9", "m", "esc") // m on Activity (no tab): the tab left is still Review
	if m.board.focus != pReview {
		t.Fatalf("back from More opened on Activity: %q", m.board.focus)
	}
	press("4", "right") // Epics, the last tab: → goes to More
	if m.board.focus != pMore {
		t.Fatalf("right from Epics: %q", m.board.focus)
	}
	press("esc")
	if m.board.focus != pEpics {
		t.Fatalf("back from More opened on Epics: %q", m.board.focus)
	}
	for _, w := range []int{200, 100, 60, 40} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		m.View()
		want := map[panelID]int{pActive: 1, pReview: 2, pReady: 3, pEpics: 4, pBlocked: 5, pCritical: 6, pScopes: 7, pWarnings: 8, pActivity: 9}
		for k, n := range m.chrome.nums {
			if want[k] != n {
				t.Errorf("width %d: %s has %d, want %d (%v)", w, k, n, want[k], m.chrome.nums)
			}
		}
		if m.chrome.nums[pEpics] != 4 || m.chrome.nums[pActivity] != 9 {
			t.Errorf("width %d: digits %v", w, m.chrome.nums)
		}
		press("4")
		if m.board.focus != pEpics {
			t.Errorf("width %d: 4 focused %q", w, m.board.focus)
		}
	}
}

// The tab left for More has no tab any more (a narrower screen): back from More goes to Next,
// also when the screen narrowed while that panel was focused.
func TestBackFromMoreWhenTheTabIsGone(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 60, 20)
	m.View()
	for _, k := range []string{"4", "m"} { // Epics has a tab at 60 columns
		m.Update(keyNamed(k))
		m.View()
	}
	if m.board.focus != pMore || m.board.moreFrom != pEpics {
		t.Fatalf("focus %q from %q", m.board.focus, m.board.moreFrom)
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 14}) // the phone: Now, Review, Next and More
	m.View()
	m.Update(keyNamed("esc"))
	if m.board.focus != pReady {
		t.Fatalf("back from More: %q", m.board.focus)
	}
	m = loaded(t, fixture(t), Options{}, 60, 20) // narrowed while on Epics, then back twice
	m.View()
	for _, k := range []string{"2", "m", "esc", "4"} {
		m.Update(keyNamed(k))
		m.View()
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 14})
	m.View()
	for _, k := range []string{"esc", "esc"} {
		m.Update(keyNamed(k))
		m.View()
	}
	if m.board.focus != pReady {
		t.Fatalf("back from More after the screen narrowed on Epics: %q", m.board.focus)
	}
}

// Back from More also returns to a tab the focus reached without a key: the first panel at
// the start, or after the dashboard layout.
func TestBackFromMoreToAFocusSetByTheFrame(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 60, 20)
	m.View()
	press := func(keys ...string) {
		for _, k := range keys {
			m.Update(keyNamed(k))
			m.View()
		}
	}
	start := m.board.focus
	press("m", "esc")
	if m.board.focus != start {
		t.Fatalf("back from More at the start: %q, came from %q", m.board.focus, start)
	}
	press("2", "m")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30}) // the dashboard resets the focus
	m.View()
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	m.View()
	now := m.board.focus
	press("m", "esc")
	if m.board.focus != now {
		t.Fatalf("back from More after the dashboard: %q, came from %q", m.board.focus, now)
	}
}

// A panel focused on the dashboard layout counts as where you came from: back from More
// returns to it if it has a tab on the small board, else to Next.
func TestBackFromMoreAfterTheDashboard(t *testing.T) {
	for _, c := range []struct {
		digit string
		want  panelID
	}{{"6", pReady}, {"2", pReview}} { // Critical has no tab at 60 columns, Review has
		m := loaded(t, fixture(t), Options{}, 60, 20)
		m.View()
		for _, k := range []string{"4", "v", "v", c.digit, "v", "m", "esc"} { // tabs, dashboard, back to auto
			m.Update(keyNamed(k))
			m.View()
		}
		if m.board.focus != c.want {
			t.Errorf("%s on the dashboard, then More and back: %q, want %q", c.digit, m.board.focus, c.want)
		}
	}
}

// The popup is drawn on the phone layout too, and keeps the screen's size.
func TestMonitorPopupOnPhone(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour})
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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

// joinIDs joins panel ids as strings.Join joins strings.
func joinIDs(ids []panelID, sep string) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = string(id)
	}
	return strings.Join(s, sep)
}
