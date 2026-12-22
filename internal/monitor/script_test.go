package monitor

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// The key scripts pin how the monitor answers keys, taps and resizes: each plays events
// through Update and records, after every one, the state that decides what comes next and
// the frame drawn. A refactoring that keeps the behaviour keeps these files as they are.

// event is one step of a script: its name in the record and the message, made from the
// model as it is then (a tap finds its target in the last frame). noView sends it without
// drawing a frame before the next one, as when keys arrive faster than the screen redraws.
type event struct {
	name   string
	msg    func(m *model) tea.Msg
	noView bool
	settle bool // run the command the event starts, an action, and hand its result back
}

func keyNamed(k string) tea.KeyMsg {
	names := map[string]tea.KeyType{"tab": tea.KeyTab, "shift+tab": tea.KeyShiftTab, "enter": tea.KeyEnter, "esc": tea.KeyEsc,
		"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight, "backspace": tea.KeyBackspace,
		"pgdown": tea.KeyPgDown, "pgup": tea.KeyPgUp, "home": tea.KeyHome, "end": tea.KeyEnd, "space": tea.KeySpace}
	if t, ok := names[k]; ok {
		return tea.KeyMsg{Type: t}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

// keys are key events, one per name; a name of several characters that is not a key's is typed.
func keys(ks ...string) []event {
	var es []event
	for _, k := range ks {
		es = append(es, event{name: "key " + k, msg: func(*model) tea.Msg { return keyNamed(k) }})
	}
	return es
}

func typed(text string) event {
	return event{name: "type " + text, msg: func(*model) tea.Msg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)} }}
}

func resize(w, h int) event {
	return event{name: fmt.Sprintf("resize %dx%d", w, h), msg: func(*model) tea.Msg { return tea.WindowSizeMsg{Width: w, Height: h} }}
}

func mouse(x, y int, b tea.MouseButton) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: b}
}

// tapRow taps the row i of a panel drawn as a box in the last frame.
func tapRow(key panelID, i int) event {
	return event{name: fmt.Sprintf("tap %s row %d", key, i), msg: func(m *model) tea.Msg {
		for _, r := range m.chrome.rects {
			if r.key == key && visible(m, key, i) {
				return mouse(r.x+3, r.y+2+i-m.list(key).off, tea.MouseButtonLeft)
			}
		}
		return nil // missed: the script fails
	}}
}

// visible says whether the row i of a panel was drawn in the last frame.
func visible(m *model, key panelID, i int) bool {
	ps, _ := m.screen()
	for _, p := range ps {
		if p.key == key {
			return i < len(p.rows) && i >= m.list(key).off && i < m.list(key).off+m.list(key).span
		}
	}
	return false
}

// tapMark taps the ▸/▾ marker of the row i of a panel drawn as a box in the last frame.
func tapMark(key panelID, i int) event {
	return event{name: fmt.Sprintf("tap %s marker %d", key, i), msg: func(m *model) tea.Msg {
		ps, _ := m.screen()
		for _, r := range m.chrome.rects {
			for _, p := range ps {
				if r.key == key && p.key == key && i < len(p.rows) && p.rows[i].kids && visible(m, key, i) {
					return mouse(r.x+1+2*p.rows[i].depth, r.y+2+i-m.list(key).off, tea.MouseButtonLeft)
				}
			}
		}
		return nil
	}}
}

// tapButton taps the first "[text" of the frame, a button or a tab, found from the bottom.
func tapButton(text string) event {
	return event{name: "tap button " + text, msg: func(m *model) tea.Msg {
		lines := strings.Split(ansi.Strip(m.View()), "\n")
		for y := len(lines) - 1; y >= 0; y-- {
			if i := strings.Index(lines[y], "["+text); i >= 0 {
				return mouse(ansi.StringWidth(lines[y][:i])+1, y, tea.MouseButtonLeft)
			}
		}
		return nil // missed: the script fails
	}}
}

// tapMore taps the "+N more" line of the More menu in the last frame.
func tapMore() event {
	return event{name: "tap +N more", msg: func(m *model) tea.Msg {
		for _, h := range m.chrome.hits {
			if h.more {
				return mouse(1, h.y0, tea.MouseButtonLeft)
			}
		}
		return nil // missed: the script fails
	}}
}

// wheel turns the wheel over the middle of a panel of the last frame (or the screen's).
func wheel(key panelID, down bool) event {
	b := tea.MouseButtonWheelUp
	if down {
		b = tea.MouseButtonWheelDown
	}
	return event{name: fmt.Sprintf("wheel %s down=%v", key, down), msg: func(m *model) tea.Msg {
		for _, r := range m.chrome.rects {
			if r.key == key {
				return mouse(r.x+r.w/2, r.y+r.h/2, b)
			}
		}
		if key != "" {
			return nil
		}
		return mouse(m.w/2, m.h/2, b)
	}}
}

func noView(es ...event) []event {
	for i := range es {
		es[i].noView = true
	}
	return es
}

// dump is the state that decides what the next event does, one field a line.
func (m *model) dump(acts []string) string {
	var b strings.Builder
	keys := func(field func(*listState) int) string { // a panel absent and one at 0 are alike
		var ks []string
		for k, l := range m.board.lists {
			if v := field(l); v != 0 {
				ks = append(ks, fmt.Sprintf("%s=%d", k, v))
			}
		}
		sort.Strings(ks)
		return strings.Join(ks, " ")
	}
	var exp []string
	for k, v := range m.prefs.expanded {
		if v {
			exp = append(exp, k)
		}
	}
	sort.Strings(exp)
	zoom := "" // only when zoomed: the scripts that never zoom stay as they were
	if m.zoomed() {
		zoom = " zoomed"
	}
	fmt.Fprintf(&b, "focus=%q layout=%d tabbed=%v help=%v insights=%v filter=%q filtering=%v scopeTyping=%v scopeFind=%q%s\n",
		m.board.focus, m.board.layout, m.tabbed(), m.chrome.help, m.ins.on, m.board.filter, m.board.filtering, m.board.scopeTyping, m.prefs.scopeFind, zoom)
	fmt.Fprintf(&b, "sel: %s\noff: %s\nspan: %s\n", keys(func(l *listState) int { return l.sel }),
		keys(func(l *listState) int { return l.off }), keys(func(l *listState) int { return l.span }))
	fmt.Fprintf(&b, "detail=%q off=%d sel=%d at=%q line=%d sec=%d head=%v secOff=%d secLine=%d back=%v stack=%v\n",
		m.ticket.id, m.ticket.off, m.ticket.sel, m.ticket.at, m.ticket.line, m.ticket.sec, m.ticket.head, m.ticket.secOff, m.ticket.secLine, m.ticket.back, m.ticket.stack)
	fmt.Fprintf(&b, "insSel=%d insOff=%d expanded=%v quitting=%v pick=%v all=%v\n",
		m.ins.sel, m.ins.off, exp, m.quitting(), m.prefs.pick != nil && *m.prefs.pick != "", m.o.All)
	if m.act.ask != nil {
		fmt.Fprintf(&b, "ask: %s %q create=%v input=%q\n", m.act.ask.a.Name, m.act.ask.id, m.act.ask.create, m.act.ask.input)
	}
	if m.chrome.pop != nil {
		b.WriteString("popup\n")
	}
	fmt.Fprintf(&b, "note=%q acting=%q err=%v acts=%v\n", m.chrome.note, m.act.running, m.err, acts)
	return b.String()
}

type script struct {
	name   string
	store  func(t *testing.T) *store.Store
	scope  bool
	w, h   int
	events []event
}

func (sc script) run(t *testing.T) string {
	t.Helper()
	var acts []string
	o := goldenOptions()
	st := sc.store(t)
	o.Act = func(args ...string) (ActResult, error) { // what gtix would do to the store, in short
		acts = append(acts, strings.Join(args, " "))
		to := map[string]ticket.Status{"close": ticket.Closed, "approve": ticket.Closed, "reopen": ticket.Open,
			"reject": ticket.InProgress, "review": ticket.InReview, "start": ticket.InProgress}
		return fakeAct(t, st, args, to)
	}
	if sc.scope {
		o.Scope = func() Origin { return Origin{Name: "f1", How: howPicked, Text: "picked"} }
	}
	m := loaded(t, st, o, sc.w, sc.h)
	var b strings.Builder
	frame := m.View() // drawn first: drawing settles the scroll, and the dump shows it as drawn
	fmt.Fprintf(&b, "### start %dx%d\n%s%s\n", sc.w, sc.h, m.dump(acts), frame)
	for _, e := range sc.events {
		msg := e.msg(m)
		if msg == nil {
			t.Fatalf("%s: its target is not on the screen", e.name)
		}
		_, cmd := m.Update(msg)
		if e.settle && cmd == nil {
			t.Fatalf("%s: started no action", e.name)
		}
		if e.settle {
			done, ok := cmd().(actDoneMsg)
			if !ok {
				t.Fatalf("%s: the command is not an action's", e.name)
			}
			m.Update(done)
		}
		frame := ""
		if !e.noView {
			frame = m.View() + "\n"
		}
		fmt.Fprintf(&b, "### %s (cmd=%v settled=%v)\n%s%s", e.name, cmd != nil, e.settle, m.dump(acts), frame)
	}
	return b.String()
}

func TestKeyScripts(t *testing.T) {
	defer func(loc *time.Location) { time.Local = loc }(time.Local)
	time.Local = time.UTC
	defer lipgloss.SetColorProfile(lipgloss.ColorProfile())
	lipgloss.SetColorProfile(termenv.Ascii)
	fix := func(t *testing.T) *store.Store {
		isolatedRepo(t) // a fixed branch and git config; the store at the relative path "store"
		s := fixtureIn(t, "store", goldenAt)
		s.Root = "store"
		return s
	}
	scp := func(t *testing.T) *store.Store {
		isolatedRepo(t)
		s := scopedIn(t, "store", goldenAt)
		s.Root = "store"
		return s
	}
	cat := func(ess ...[]event) []event { return slices.Concat(ess...) }
	scripts := []script{
		{"walk-dashboard", fix, false, 140, 40, cat(keys("tab", "tab", "tab", "tab", "tab", "tab", "tab", "tab", "shift+tab", "shift+tab"),
			keys("j", "j", "j", "k", "down", "up", "right", "left", "l", "h", "G", "g", "pgdown", "pgup"))},
		{"walk-tabbed", fix, false, 60, 20, cat(keys("right", "right", "right", "right", "right", "left", "tab", "shift+tab"),
			keys("j", "j", "j", "j", "k", "k", "k", "k", "1", "2", "3", "4", "5", "6", "7", "8", "9"))},
		{"walk-phone", fix, false, 40, 14, cat(keys("tab", "tab", "tab", "tab", "enter", "j", "j", "enter", "esc", "esc"))},
		{"filter", fix, false, 140, 40, cat(keys("/"), []event{typed("step")}, keys("backspace", "enter", "j", "/", "esc", "/"), []event{typed("zz")}, keys("enter", "esc"))},
		{"filter-tabbed", fix, false, 60, 20, cat(keys("/"), []event{typed("step")}, keys("enter", "j", "esc"))},
		{"scope-find", scp, true, 140, 40, cat(keys("S", "/"), []event{typed("f")}, keys("enter", "j", "enter", "S", "b", "S", "k", "enter", "S"))},
		{"fold", fix, false, 140, 40, cat(keys("4", "+", "j", "j", "-", "+", "*", "*", "-", "+", "k"))},
		{"fold-tabbed", fix, false, 60, 30, cat(keys("3", "+", "j", "-", "*", "*"))},
		{"fold-filtered", fix, false, 140, 40, cat(keys("/"), []event{typed("STEP")}, keys("enter", "*", "j", "*", "5", "*"))}, // the search goes to Found (no digit); 5 Blocked
		{"ticket", fix, false, 100, 20, cat(keys("3", "enter", "tab", "tab", "shift+tab", "2", "1", "j", "j", "j", "enter", "k", "enter", "esc", "esc", "esc"))},
		{"ticket-resize", fix, false, 100, 20, cat(keys("3", "enter", "j", "j"), []event{resize(60, 20)}, keys("j", "tab"), []event{resize(140, 40)}, keys("j", "tab", "k"), []event{resize(40, 14)}, keys("tab", "j", "esc"))},
		{"ticket-reload", fix, false, 100, 20, cat(keys("3", "enter", "tab", "j", "C"), []event{typed("why"), settled("enter")}, keys("j", "tab", "k", "enter", "esc", "esc"))},
		{"ticket-scroll", fix, false, 60, 10, cat(keys("3", "enter", "pgdown", "tab", "space", "j"), []event{wheel("", true), wheel("", true), wheel("", false)}, keys("y", "esc"))},
		{"insights", fix, false, 140, 40, cat(keys("i", "tab", "tab", "shift+tab", "j", "enter", "esc", "esc", "i", "i"))},
		{"quit", fix, false, 140, 40, cat(keys("q", "x"), keys("q", "q"))},
		{"actions", fix, false, 140, 40, cat(keys("1", "x", "esc", "3"), keys("C"), []event{typed("why"), settled("enter")}, keys("n"), []event{typed("New work"), settled("enter")}, keys("esc", "2", "enter", "x"), []event{typed("not yet"), settled("enter")}, keys("esc"))},
		{"resize", fix, false, 140, 40, cat(keys("j"), []event{resize(60, 20)}, keys("j", "right"), []event{resize(40, 14)}, keys("tab"), []event{resize(140, 40)}, keys("tab"))},
		{"mouse-dashboard", fix, false, 140, 40, []event{tapRow("ready", 0), keyNamed2("esc"), tapMark("epics", 0), tapMark("epics", 0), tapButton("? help"), keyNamed2("esc"), tapRow("epics", 0)}},
		{"mouse-dashboard-scroll", fix, false, 110, 30, []event{tapMark("epics", 0), wheel("epics", true), wheel("epics", true), wheel("epics", false), tapRow("epics", 3), keyNamed2("esc"), tapRow("epics", 2)}},
		{"mouse-tabbed", fix, false, 48, 12, []event{tapButton("Review"), tapButton("More"), tapMore(), wheel("", false), wheel("", false), wheel("", true), tapButton("Now"), tapRow("active", 0)}},
		{"no-view", fix, false, 140, 40, cat(noView(keys("j", "j", "j", "tab", "j")...), keys("j"), noView(resize(60, 20)), noView(keys("j", "j", "right", "j")...), keys("j"))},
		{"help-and-layout", fix, false, 140, 40, cat(keys("?", "j", "?", "?", "esc", "v", "v", "v", "v"))},
		// what wins when two screens or prompts are on at once (pinned for mode())
		{"mode-ticket-over-insights", fix, false, 140, 40, cat(keys("i", "3", "enter", "?", "j", "j", "tab", "y", "esc", "?", "esc", "esc"))},
		{"mode-insights-help", fix, false, 60, 20, cat(keys("i", "?", "x", "/"), []event{typed("st")}, keys("enter", "esc"))},
		{"mode-tap-while-filtering", fix, false, 140, 40, cat(keys("/"), []event{typed("s"), tapRow("active", 0)}, keys("j", "esc", "esc", "esc"))},
		{"mode-scope-typing-tap", scp, true, 140, 40, cat(keys("S", "/"), []event{typed("f"), tapRow("scopes", 0)}, keys("j", "esc"))},
		{"mode-ask-tabbed", fix, false, 60, 20, cat(keys("C"), []event{typed("w")}, keys("?", "backspace", "esc", "/"), []event{typed("x")}, keys("esc"))},
	}
	for _, sc := range scripts {
		t.Run(sc.name, func(t *testing.T) {
			golden(t, "script-"+sc.name+".txt", sc.run(t))
		})
	}
}

func keyNamed2(k string) event { return keys(k)[0] }

// fakeAct changes the store as the gtix command would: a status, or a new ticket "new1".
func fakeAct(t *testing.T, s *store.Store, args []string, to map[string]ticket.Status) (ActResult, error) {
	t.Helper()
	if args[0] == "create" {
		title := args[len(args)-1]
		err := s.Mutate("create", func() error {
			return s.Put(&ticket.Ticket{ID: "new1", Title: title, Status: ticket.Open, Type: "task", Priority: 2, Created: goldenNow, Updated: goldenNow})
		})
		return ActResult{Out: "new1\n", CreatedID: "new1"}, err
	}
	st, ok := to[args[0]]
	if !ok || len(args) < 2 {
		return ActResult{}, nil
	}
	err := s.Mutate(args[0], func() error {
		x, err := s.Get(args[1])
		if err != nil {
			return err
		}
		x.Status, x.Updated = st, goldenNow
		return s.Put(x)
	})
	return ActResult{}, err
}

// settled is the key k, the action it starts run to its end.
func settled(k string) event {
	e := keys(k)[0]
	e.settle = true
	return e
}
