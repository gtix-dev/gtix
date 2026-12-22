package monitor

import (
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
	"gtix.dev/internal/ticket"
)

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
	for _, want := range []string{"◇ f1 · 5 of 8", "Boundary (2)", "we wait on (1):", "waiting on us (1):", "⟵ a◇f2", "◇f2"} {
		if !strings.Contains(plain, want) {
			t.Errorf("dashboard lacks %q:\n%s", want, plain)
		}
	}
	if !strings.Contains(plain, "Ready (0)") || strings.Contains(plain, "▶ P1 ○ a") {
		t.Errorf("ready must be computed over the whole plan (b waits on a of f2) and hide f2's a:\n%s", plain)
	}

	m := newModel(s, o)
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 45})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	if v := ansi.Strip(m.View()); strings.Contains(v, "All scopes") || strings.Contains(v, "All tickets") {
		t.Fatalf("the More menu offers scopes; only the Scopes panel does:\n%s", v)
	}
	// the Scopes panel: All tickets first, marked while it is the view, the cursor on it
	press := func(k string) { m.Update(keyNamed(k)); m.View() }
	press("S")
	scopesRow := func() row {
		ps, _ := m.screen()
		p := ps[ps.index(pScopes)]
		return p.rows[m.list(pScopes).sel]
	}
	if r := scopesRow(); r.scope != "f1" {
		t.Fatalf("the cursor is not on the scope in view: %q", r.scope)
	}
	for scopesRow().scope != allTickets {
		press("k")
	}
	press("enter")
	if !m.d.a.View.All || m.d.a.Total != 8 || !strings.Contains(ansi.Strip(m.View()), "◇ all scopes") {
		t.Fatalf("All tickets must show every ticket: all=%v total=%d", m.d.a.View.All, m.d.a.Total)
	}
	press("S")
	if r := scopesRow(); r.scope != allTickets || !strings.Contains(ansi.Strip(r.lead), "▶ All tickets") {
		t.Fatalf("reopened, the Scopes panel does not show All tickets as the view: %q %q", r.scope, ansi.Strip(r.lead))
	}
	for scopesRow().scope != "f1" {
		press("j")
	}
	press("enter")
	if m.d.a.View.All || m.d.a.Total != 5 {
		t.Errorf("choosing f1 must return to the scope")
	}
	press("A") // no key: the view is chosen in the Scopes panel only
	if m.d.a.View.All {
		t.Error("A still switches to all tickets")
	}

	// no scope: no hint unless the branch is unbound
	m = newModel(s, Options{Interval: time.Hour, Scope: func() Origin {
		return Origin{Name: "", How: coderepo.HowUnbound, Text: "branch main is not bound: gtix scope <name>"}
	}})
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 202, Height: 54})
	if v := ansi.Strip(m.View()); !strings.Contains(v, "◇ no scope · gtix scope <name>") || !strings.Contains(v, "Unscoped chore") || m.o.All {
		t.Errorf("unbound branch:\n%s", v)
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
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 202, Height: 54})
	view := ansi.Strip(m.View())
	for _, want := range []string{"Scopes (3) · enter - view · b - set default for ⎇f1-base", "▶ f1", "  f2", "(unscoped)", "⎇ f1-base", "blocks us 1", "waits on us 1", "  All tickets"} {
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
	if m.d.a.View.Scope != "f2" || !strings.Contains(view, "◇ f2 · 2 of 8 · viewing, branch ◇f1") || strings.Contains(view, "↩ branch scope") {
		t.Fatalf("enter must view f2 for the session:\n%s", view)
	}
	if info, _ := coderepo.CurrentScope(); info.Name != "f1" {
		t.Fatalf("viewing must not change the binding: %+v", info)
	}
	// choosing a scope goes back to the board, on what is next, and says what is in view
	if m.board.focus != "ready" || !strings.Contains(view, "now viewing ◇f2 · S to switch") {
		t.Fatalf("after choosing f2: focus %q\n%s", m.board.focus, view)
	}
	// S finds the cursor on f2, the scope in view; b binds the branch to it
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
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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
	// not the scope search (7: Scopes in its place, Ready beside it)
	key("7")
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
	search(t, m, "zz")
	pressDigitOf(t, m, "scopes")
	x, y = at(t, m.View(), "✕ zz")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.board.filter != "" || m.prefs.scopeFind != "f" {
		t.Fatalf("the filter chip: filter %q scope find %q", m.board.filter, m.prefs.scopeFind)
	}
	pressDigitOf(t, m, "scopes")
	special(tea.KeyEsc)
	pressDigitOf(t, m, "ready")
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
	pressDigitOf(t, m, "ready")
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
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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
	m.Update(tea.KeyMsg{Type: tea.KeyEnter}) // the first row: All tickets, which the branch shows
	if m.board.focus != "ready" || m.d.a.View.Active() || !strings.Contains(ansi.Strip(m.chrome.note), "now viewing all tickets") {
		t.Fatalf("back to the branch: focus %q scope %q note %q", m.board.focus, m.d.a.View.Scope, ansi.Strip(m.chrome.note))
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

// b binds the branch only on a branch and to a valid scope name; otherwise it says why and
// leaves the git config alone.
func TestBindScopeRefusals(t *testing.T) {
	repo := isolatedRepo(t)
	m := loaded(t, fixture(t), Options{}, 160, 40)

	m.bindScope("-x") // a name git would take as an option
	if !strings.Contains(m.chrome.note, "invalid scope") {
		t.Fatalf("invalid name: note %q", m.chrome.note)
	}
	if out, err := exec.Command("git", "-C", repo, "config", "--get-regexp", "gtixscope").CombinedOutput(); err == nil {
		t.Fatalf("an invalid name was written to the config: %s", out)
	}

	gitIn(t, repo, "checkout", "-q", "--detach")
	if m.bindScope("f1") || !strings.Contains(m.chrome.note, "not on a branch: nothing to bind") {
		t.Fatalf("detached HEAD: note %q", m.chrome.note)
	}
}

// b in the scopes panel that cannot bind stays in the panel with the error, instead of
// taking the user to the board.
func TestFailedBindStaysInTheScopesPanel(t *testing.T) {
	repo := isolatedRepo(t)
	s := scoped(t)
	m := newModel(s, Options{Interval: time.Hour, Scope: func() Origin { return Origin{Name: "f1", How: coderepo.HowBound, Text: "bound"} }})
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 202, Height: 54})
	gitIn(t, repo, "checkout", "-q", "--detach")
	m.Update(runeKey('S'))
	for range 10 { // a scope row: one that b binds
		if sc, _ := m.d.scopes(m.prefs.scopeFind); sc.rows[m.list("scopes").sel].act.bind {
			break
		}
		m.Update(runeKey('j'))
	}
	m.Update(runeKey('b'))
	if m.board.focus != "scopes" || !strings.Contains(m.chrome.note, "not on a branch") {
		t.Fatalf("failed bind: focus %q note %q", m.board.focus, m.chrome.note)
	}
}

// The Scopes panel opens with the cursor on what the board shows, ▶ on it, also when the
// scope has no tickets (the branch is bound to it): it can then be chosen again after All
// tickets. A scope search kept does not stop it.
func TestScopesPanelOpensOnTheView(t *testing.T) {
	s := scoped(t)
	m := loaded(t, s, Options{Interval: time.Hour, Scope: func() Origin { return Origin{Name: "ghost", How: coderepo.HowBound, Text: "bound"} }}, 202, 54)
	press := func(k string) { m.Update(keyNamed(k)); m.View() }
	on := func() row {
		sc, _ := m.d.scopes(m.prefs.scopeFind)
		return sc.rows[m.list(pScopes).sel]
	}
	press("S")
	if r := on(); r.scope != "ghost" || !strings.Contains(ansi.Strip(r.lead), "▶ ghost") {
		t.Fatalf("a scope without tickets in view: the cursor on %q %q", r.scope, ansi.Strip(r.lead))
	}
	for on().scope != allTickets {
		press("k")
	}
	press("enter")
	if !m.d.a.View.All {
		t.Fatalf("All tickets: %+v", m.d.a.View)
	}
	press("S")
	if r := on(); r.scope != allTickets || !strings.Contains(ansi.Strip(r.lead), "▶ All tickets") {
		t.Fatalf("reopened after All tickets: %q %q", r.scope, ansi.Strip(r.lead))
	}
	for on().scope != "ghost" {
		press("j")
	}
	press("enter")
	if v := m.d.a.View; v.All || v.Scope != "ghost" {
		t.Fatalf("the branch's scope without tickets could not be chosen again: %+v", v)
	}
	// a scope search kept: the cursor still opens on the view when the search shows it
	f2 := "f2"
	m.pickScope(&f2)
	press("S")
	press("/")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("f")})
	press("enter")
	press("k")
	if on().scope == "f2" {
		t.Fatal("the cursor did not move off f2")
	}
	pressDigitOf(t, m, "ready")
	press("S")
	if r := on(); m.prefs.scopeFind != "f" || r.scope != "f2" {
		t.Fatalf("reopened with the search %q: the cursor on %q", m.prefs.scopeFind, r.scope)
	}
}

// With a branch bound to no scope, All tickets follows the branch again, also when every
// ticket was shown already: a later branch with a scope shows its scope.
func TestAllTicketsOnAnUnboundBranchFollowsTheBranch(t *testing.T) {
	s := scoped(t)
	scope := "f1"
	m := loaded(t, s, Options{Interval: time.Hour, Scope: func() Origin {
		if scope == "" {
			return Origin{How: coderepo.HowNone, Text: "bound to no scope"}
		}
		return Origin{Name: scope, How: coderepo.HowBound, Text: "bound"}
	}}, 202, 54)
	m.viewAll()
	scope = ""
	m.reload()
	m.viewAll() // every ticket is shown already
	if m.o.All || m.prefs.pick != nil {
		t.Fatalf("All tickets on an unbound branch kept the choice: all %v pick %v", m.o.All, m.prefs.pick)
	}
	scope = "f2"
	m.reload()
	if v := m.d.a.View; v.All || v.Scope != "f2" {
		t.Fatalf("a branch bound to f2 afterwards: %+v", v)
	}
}

// An agent's new branch without a scope (or a detached HEAD) keeps the scope the monitor
// showed, and the header says so; a branch with a scope takes over again; a branch bound to
// no scope ends it.
func TestScopeKeptOnABranchWithoutOne(t *testing.T) {
	s := scoped(t)
	how, scope := coderepo.HowBound, "f1"
	m := loaded(t, s, Options{Interval: time.Hour, Scope: func() Origin {
		return Origin{Name: scope, How: how, Text: string(how)}
	}}, 202, 54)
	m.reload()
	head := func() string { return strings.Split(ansi.Strip(m.View()), "\n")[0] }
	for h, says := range map[coderepo.How]string{coderepo.HowUnbound: "kept: branch has no scope (7 b binds it)", coderepo.HowDetached: "kept: detached HEAD"} {
		how, scope = h, ""
		m.reload()
		if v := m.d.a.View; v.Scope != "f1" || !strings.Contains(head(), "◇ f1") || !strings.Contains(head(), says) {
			t.Fatalf("%s: view %+v, header %q", h, v, head())
		}
	}
	how, scope = coderepo.HowInherited, "f2"
	m.reload()
	how, scope = coderepo.HowUnbound, ""
	m.reload()
	if v := m.d.a.View; v.Scope != "f2" {
		t.Fatalf("the scope after an inherited one: %+v", v)
	}
	how = coderepo.HowNone
	m.reload()
	if v := m.d.a.View; v.Scope != "" || strings.Contains(head(), "kept") {
		t.Fatalf("bound to no scope: %+v, %q", v, head())
	}
	how = coderepo.HowUnbound
	m.reload()
	if v := m.d.a.View; v.Scope != "" {
		t.Fatalf("unbound after no scope: %+v", v)
	}

	// a monitor started on a branch without a scope shows every ticket
	m = loaded(t, s, Options{Interval: time.Hour, Scope: func() Origin { return Origin{How: coderepo.HowUnbound} }}, 202, 54)
	m.reload()
	if v := m.d.a.View; v.Scope != "" {
		t.Fatalf("started unbound: %+v", v)
	}
}

// The header names the branch checked out, and where the tickets are only when that is not
// this repository's gtix branch.
func TestHeaderNamesTheCheckedOutBranch(t *testing.T) {
	d := &data{at: storePlace{Git: true, Repo: "/w/db.ice", Branch: "gtix.dev"}, branch: "rr.iceberg.quick-followups", a: &ticket.Analysis{}, full: &ticket.Analysis{}}
	if got := ansi.Strip(d.fullTitle(synced{})); !strings.HasPrefix(got, "gtix db.ice · ⎇ rr.iceberg.quick-followups") || !strings.HasSuffix(got, "· tickets: gtix.dev") {
		t.Fatalf("%q", got)
	}
	d.at.Branch = "gtix"
	if got := ansi.Strip(d.fullTitle(synced{})); strings.Contains(got, "tickets:") {
		t.Fatalf("the usual branch named: %q", got)
	}
}
