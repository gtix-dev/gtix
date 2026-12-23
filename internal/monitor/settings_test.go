package monitor

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// withFinishedScopes is the scoped fixture plus a scope finished three days ago (old) and
// one finished ten minutes ago (fresh).
func withFinishedScopes(t *testing.T, now time.Time) *model {
	t.Helper()
	m, _ := finishedScopes(t, now)
	return m
}

func finishedScopes(t *testing.T, now time.Time) (*model, *store.Store) {
	t.Helper()
	s := scopedAt(t, now)
	err := s.Mutate("done", func() error {
		for _, x := range []struct {
			id, scope string
			at        time.Time
		}{{"o1", "old", now.Add(-72 * time.Hour)}, {"n1", "fresh", now.Add(-10 * time.Minute)}} {
			if err := s.Put(&ticket.Ticket{ID: x.id, Title: "done in " + x.scope, Status: ticket.Closed, Type: "task", Priority: 2, Scope: x.scope, Created: x.at, Updated: x.at}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return loaded(t, s, Options{Interval: time.Hour, HideFinishedScopes: 24 * time.Hour,
		Scope: func() Origin { return Origin{Name: "f1", How: coderepo.HowBound, Text: "bound"} }}, 202, 54), s
}

func scopeNames(m *model, find string) (names []string, title string) {
	sc, _ := m.d.scopes(find)
	for _, r := range sc.rows {
		names = append(names, r.scope)
	}
	return names, ansi.Strip(sc.title)
}

// A scope whose tickets are all closed leaves the Scopes panel once it has been idle for
// the setting; the title says how many, a search still finds it, the scope in view stays.
func TestFinishedScopesLeaveTheScopesPanel(t *testing.T) {
	m := withFinishedScopes(t, time.Now().UTC())
	names, title := scopeNames(m, "")
	if strings.Contains(strings.Join(names, " "), "old") || !strings.Contains(strings.Join(names, " "), "fresh") ||
		!strings.Contains(title, "Scopes (4, 1 finished hidden)") {
		t.Fatalf("1d: %v %q", names, title)
	}
	if names, _ := scopeNames(m, "ol"); len(names) != 1 || names[0] != "old" {
		t.Fatalf("a search finds a hidden scope: %v", names)
	}
	old := "old"
	m.pickScope(&old)
	if names, _ := scopeNames(m, ""); !strings.Contains(strings.Join(names, " "), "old") {
		t.Fatalf("the scope in view is hidden: %v", names)
	}
}

// The Settings screen (, or More ▾ → Settings): each change applies at once and is saved;
// a failed save says so, without one the change is for the session.
func TestSettingsScreen(t *testing.T) {
	m := withFinishedScopes(t, time.Now().UTC())
	var saved []string
	m.o.Save = func(key, value string) error { saved = append(saved, key+"="+value); return nil }
	press := func(k string) tea.Cmd { _, cmd := m.Update(keyNamed(k)); m.View(); return cmd }
	press(",")
	if m.mode() != modeSettings || !strings.Contains(ansi.Strip(m.View()), "Hide finished scopes after") {
		t.Fatalf(", did not open Settings:\n%s", ansi.Strip(m.View()))
	}
	press("enter") // 1d → 7d: old (3 days) is back
	if m.o.HideFinishedScopes != 7*24*time.Hour || strings.Join(saved, " ") != "hideFinishedScopes=7d" {
		t.Fatalf("enter: %v saved %v", m.o.HideFinishedScopes, saved)
	}
	if names, _ := scopeNames(m, ""); !strings.Contains(strings.Join(names, " "), "old") {
		t.Fatalf("7d still hides old: %v", names)
	}
	if !strings.Contains(ansi.Strip(m.chrome.note), "saved (git config --global gtix.monitor.hideFinishedScopes)") {
		t.Fatalf("note %q", ansi.Strip(m.chrome.note))
	}
	press("left")
	press("left") // 7d → 1d → 1h: fresh (10 minutes) stays
	if m.o.HideFinishedScopes != time.Hour {
		t.Fatalf("left twice: %v", m.o.HideFinishedScopes)
	}
	x, y := at(t, m.View(), " never ") // a tap takes that value
	m.Update(tea.MouseMsg{X: x + 1, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.o.HideFinishedScopes != 0 {
		t.Fatalf("tap on never: %v", m.o.HideFinishedScopes)
	}
	// the layout applies now; sync starts its timer
	for m.set.sel != 3 {
		press("j")
	}
	press("enter") // auto → tabs
	if m.board.layout != 1 || !m.tabbed() {
		t.Fatalf("layout tabs: %d", m.board.layout)
	}
	press("k")
	if cmd := press("enter"); m.o.SyncEvery != time.Minute || cmd == nil { // off → 1m
		t.Fatalf("sync 1m: %v cmd %v", m.o.SyncEvery, cmd != nil)
	}
	m.o.Save = func(string, string) error { return errors.New("not saved: no home") }
	press("enter")
	if !strings.Contains(ansi.Strip(m.chrome.note), "not saved: no home") || m.o.SyncEvery != 5*time.Minute {
		t.Fatalf("a failed save: %q %v", ansi.Strip(m.chrome.note), m.o.SyncEvery)
	}
	m.o.Save = nil
	press("enter")
	if !strings.Contains(ansi.Strip(m.chrome.note), "(this session)") {
		t.Fatalf("no Save: %q", ansi.Strip(m.chrome.note))
	}
	press("?")
	if !strings.Contains(ansi.Strip(m.View()), "gtix monitor · Settings") {
		t.Fatalf("help on Settings:\n%s", ansi.Strip(m.View()))
	}
	press("x")
	press("esc")
	if m.mode() != modeBoard {
		t.Fatalf("esc left Settings open: %v", m.mode())
	}
	// on a phone: More ▾ → Settings, and back to the menu
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 40})
	press("m")
	x, y = at(t, m.View(), "Settings")
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.mode() != modeSettings {
		t.Fatalf("More ▾ → Settings:\n%s", ansi.Strip(m.View()))
	}
	x, y = at(t, m.View(), " 30d ") // the choices on a line of their own
	m.Update(tea.MouseMsg{X: x + 1, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.o.HideFinishedScopes != 30*24*time.Hour || m.set.sel != 0 {
		t.Fatalf("a tap on 30d on a phone: %v, setting %d", m.o.HideFinishedScopes, m.set.sel)
	}
	press("esc")
	if m.mode() != modeBoard || m.board.focus != pMore {
		t.Fatalf("back from Settings opened from More: %v %q", m.mode(), m.board.focus)
	}
}

// Saved settings apply where no flag was given; a bad value is named and skipped.
func TestApplySettings(t *testing.T) {
	o := Options{Stale: 48 * time.Hour}
	saved := map[string]string{"hideFinishedScopes": "never", "stale": "7d", "sync": "soon", "layout": "dashboard", "invertScroll": "on"}
	err := ApplySettings(&o, func(k string) (string, bool) { v, ok := saved[k]; return v, ok }, func(k string) bool { return k == "stale" })
	if err == nil || !strings.Contains(err.Error(), "gtix.monitor.sync") || strings.Contains(err.Error(), "layout") {
		t.Fatalf("err %v", err)
	}
	if o.HideFinishedScopes != 0 || o.Stale != 48*time.Hour || o.SyncEvery != 0 || o.Layout != "dashboard" || !o.InvertScroll {
		t.Fatalf("%+v", o)
	}
	for _, c := range []struct {
		in   string
		want time.Duration
	}{{"1d", 24 * time.Hour}, {"12h", 12 * time.Hour}, {"90m", 90 * time.Minute}, {"off", 0}} {
		var d time.Duration
		if err := setSpan(&d, c.in, true); err != nil || d != c.want {
			t.Fatalf("%s: %v %v", c.in, d, err)
		}
	}
	if err := setSpan(new(time.Duration), "never", false); err == nil {
		t.Fatal("stale may not be never")
	}
	if got := formatSpan(36*time.Hour, "off") + " " + formatSpan(72*time.Hour, "off") + " " + formatSpan(0, "off"); got != "36h 3d off" {
		t.Fatal(got)
	}
	if strings.Join(SettingKeys(), " ") != "hideFinishedScopes stale sync layout updateCheck squash invertScroll" {
		t.Fatal(SettingKeys())
	}
}

// A finished scope with no time of activity stays; one hidden on a reload does not move the
// Scopes cursor off its scope; cleared, a search on a hidden scope leaves the cursor on the view.
func TestHidingScopesKeepsTheCursor(t *testing.T) {
	now := time.Now().UTC()
	m, s := finishedScopes(t, now)
	if err := s.Mutate("undated", func() error {
		if err := s.Put(&ticket.Ticket{ID: "p1", Title: "open, after old", Status: ticket.Open, Type: "task", Priority: 2, Scope: "pp", Created: now, Updated: now}); err != nil {
			return err
		}
		return s.Put(&ticket.Ticket{ID: "u1", Title: "no time", Status: ticket.Closed, Type: "task", Priority: 2, Scope: "nodate"})
	}); err != nil {
		t.Fatal(err)
	}
	m.reload()
	if names, _ := scopeNames(m, ""); !strings.Contains(strings.Join(names, " "), "nodate") {
		t.Fatalf("a finished scope without a time is hidden: %v", names)
	}
	m.o.HideFinishedScopes = 7 * 24 * time.Hour
	m.reload()
	press := func(k string) { m.Update(keyNamed(k)); m.View() }
	press("S")
	for m.scopeOn() != "pp" { // old sorts before it
		press("j")
	}
	m.o.HideFinishedScopes = 24 * time.Hour // old (3 days) leaves on the next reload
	m.reload()
	if on := m.scopeOn(); on != "pp" {
		t.Fatalf("a hidden scope moved the cursor to %q", on)
	}
	press("/")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("old")})
	press("enter")
	if m.scopeOn() != "old" {
		t.Fatalf("the search did not find old: %q", m.scopeOn())
	}
	press("esc")
	if on := m.scopeOn(); on != "f1" {
		t.Fatalf("cleared on a hidden scope: the cursor on %q, not the view", on)
	}
}

// A flag's value, none of the choices, sits among them by duration: the next and previous
// are its neighbours. A question left open by a tap on More is dropped by Settings, and a
// short screen scrolls the selected setting into view.
func TestSettingsEdges(t *testing.T) {
	m := withFinishedScopes(t, time.Now().UTC())
	m.o.SyncEvery = 2 * time.Minute
	if got := strings.Join(settings[2].choices(settings[2].get(&m.o)), " "); got != "off 1m 2m 5m 15m" {
		t.Fatal(got)
	}
	m.set.sel = 2
	m.choose(2, 1, "")
	if m.o.SyncEvery != 5*time.Minute {
		t.Fatalf("next of 2m: %v", m.o.SyncEvery)
	}
	m.o.SyncEvery = 2 * time.Minute
	m.choose(2, -1, "")
	if m.o.SyncEvery != time.Minute {
		t.Fatalf("previous of 2m: %v", m.o.SyncEvery)
	}
	m.act.ask = &ask{}
	m.perform(intent{kind: doSettings})
	if m.act.ask != nil || m.prompt(searchFirst) == promptAsk {
		t.Fatal("a question stayed open under Settings")
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 14})
	for range len(settings) {
		m.Update(keyNamed("j"))
	}
	if v := ansi.Strip(m.View()); !strings.Contains(v, "Invert scroll") || !strings.Contains(v, " on ") || len(strings.Split(v, "\n")) != 14 {
		t.Fatalf("the last setting on a short screen:\n%s", v)
	}
	x, y := -1, -1 // its choices: the first off/on under its label
	past := false
	for i, l := range strings.Split(ansi.Strip(m.View()), "\n") {
		past = past || strings.Contains(l, "Invert scroll")
		if j := strings.Index(l, " off   on "); past && j >= 0 && y < 0 {
			x, y = j, i
		}
	}
	m.Update(tea.MouseMsg{X: x + 8, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if !m.o.InvertScroll {
		t.Fatal("a tap on a setting scrolled into view missed")
	}
	for range len(settings) {
		m.Update(keyNamed("k"))
	}
	if v := ansi.Strip(m.View()); !strings.Contains(v, "Hide finished scopes after") {
		t.Fatalf("back at the first setting:\n%s", v)
	}
}

// Settings draws on any height, and a tap on the value a setting has changes nothing (also
// one no choice can set, as a stale of 0 from --stale 0).
func TestSettingsOnTinyScreensAndCurrentValues(t *testing.T) {
	m := withFinishedScopes(t, time.Now().UTC())
	m.Update(keyNamed(","))
	m.set.sel = len(settings) - 1
	for _, h := range []int{0, 1, 2, 3} {
		m.Update(tea.WindowSizeMsg{Width: 40, Height: h})
		m.View()
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.o.Stale = 0
	m.chrome.note = ""
	m.View()
	tapped := false
	for _, z := range m.set.zones { // Stale's never (the first never on screen is another's)
		if z.i == 1 && z.value == "never" {
			m.Update(tea.MouseMsg{X: z.x0 + 1, Y: z.y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
			tapped = true
			break
		}
	}
	if !tapped || m.o.Stale != 0 || m.chrome.note != "" {
		t.Fatalf("a tap on the current value: tapped %v stale %v note %q", tapped, m.o.Stale, ansi.Strip(m.chrome.note))
	}
}
