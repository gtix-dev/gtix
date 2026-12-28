package monitor

import (
	"encoding/base64"
	"errors"
	"io"
	"os"
	"os/exec"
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
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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

	pressDigitOf(t, m, "review")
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

	pressDigitOf(t, m, "active") // c is in progress: approve does not fit, review does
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

	for range 20 { // recently closed: a panel like the others, no key of its own; z can be reopened, not closed
		if m.board.focus == "closed" {
			break
		}
		m.Update(keyNamed("tab"))
	}
	if m.board.focus != "closed" {
		t.Fatalf("tab never reached Closed: %q", m.board.focus)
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
	pressDigitOf(t, ro, "review")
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
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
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
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.View()
	pressDigitOf(t, m, "review")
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
	pressDigitOf(t, m, "review")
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
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	m.View()
	pressDigitOf(t, m, "review")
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

// copyCmd sends the text as an OSC 52 clipboard sequence: to /dev/tty when there is one,
// else to stderr. Without a terminal the sequence is captured on stderr and checked.
func TestCopyCmdWritesOSC52(t *testing.T) {
	if tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0); err == nil {
		tty.Close()
		t.Skip("run from a terminal: the sequence would go to its clipboard")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	msg := copyCmd("gt-1 ✓", "the id of gt-1")()
	os.Stderr = orig
	w.Close()
	got, _ := io.ReadAll(r)
	if d, ok := msg.(copyDoneMsg); !ok || d.err != nil || d.what != "the id of gt-1" {
		t.Fatalf("copy said %#v", msg)
	}
	want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte("gt-1 ✓")) + "\a"
	if string(got) != want {
		t.Fatalf("sequence %q, want %q", got, want)
	}
}

// y copies the selected ticket's id and starts a list over from it; Y adds the id to that
// list, or takes it out, and copies the list; M copies the ticket as markdown. They work in
// the board and in the ticket view; each says what it is copying (copied once the command
// ran: TestCopyReportsTheOutcome). The terminal write is a stand-in here: a developer's
// clipboard stays as it is.
func TestCopyKeysFlashWhatTheyCopy(t *testing.T) {
	var clip string
	writeTerm = func(seq string) error {
		b, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(seq, "\x1b]52;c;"), "\a"))
		clip = string(b)
		return err
	}
	t.Cleanup(func() { writeTerm = writeTerminal })
	m := loaded(t, fixture(t), Options{}, 200, 50)
	press := func(k rune, note, copied string) {
		t.Helper()
		clip = "(not copied)"
		_, cmd := m.Update(runeKey(k))
		if !strings.Contains(m.chrome.note, note) {
			t.Fatalf("%c: note %q, want %q", k, m.chrome.note, note)
		}
		if cmd != nil {
			m.Update(cmd())
		}
		if clip != copied {
			t.Fatalf("%c: copied %q, want %q", k, clip, copied)
		}
	}
	pressDigitOf(t, m, "review")
	press('Y', "copying 1 id: r…", "r")
	press('y', "copying the id of r…", "r")
	m.show("c")
	press('Y', "copying 2 ids: c r…", "r c") // the note: the last added first
	if !strings.Contains(m.chrome.note, "copied 2 ids: c r") {
		t.Fatalf("once copied: %q", m.chrome.note)
	}
	press('M', "copying the ticket as markdown of c…", ticketMarkdown(m.d.full.ByID["c"]))
	if m.ticket.id != "c" {
		t.Fatal("Y or M closed the ticket view")
	}
	press('Y', "copying 1 id: r…", "r") // again: taken out
	m.Update(keyNamed("esc"))
	press('Y', "took r out: the list is empty (the clipboard is unchanged)", "(not copied)")
	press('Y', "copying 1 id: r…", "r")
	m.show("c")
	press('y', "copying the id of c…", "c") // starts the list over
	press('Y', "took c out: the list is empty", "(not copied)")
}

// With nothing selected (an empty store), the keys that act on a ticket do nothing or say
// to select one; none of them returns a command.
func TestActionKeysWithNothingSelected(t *testing.T) {
	s, _, err := store.InitWith(store.InitOptions{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ran := 0
	m := loaded(t, s, Options{Act: func(...string) (ActResult, error) { ran++; return ActResult{}, nil },
		Edit: func(string) *exec.Cmd { return exec.Command("true") }}, 160, 40)
	for _, k := range "yYMe" {
		if _, cmd := m.Update(runeKey(k)); cmd != nil || m.chrome.note != "" || m.act.running != "" {
			t.Errorf("%c with nothing selected: cmd %v note %q acting %q", k, cmd, m.chrome.note, m.act.running)
		}
	}
	for _, k := range "axRCO" {
		m.chrome.note = ""
		if _, cmd := m.Update(runeKey(k)); cmd != nil || m.act.ask != nil || !strings.Contains(m.chrome.note, "select a ticket first") {
			t.Errorf("%c with nothing selected: cmd %v ask %v note %q", k, cmd, m.act.ask, m.chrome.note)
		}
	}
	if ran != 0 {
		t.Fatalf("ran %d commands", ran)
	}
}

// A monitor without Act or Edit only shows: n says it cannot change tickets, e does nothing.
func TestReadOnlyMonitorRefusesNewAndEdit(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 200, 50)
	pressDigitOf(t, m, "review")
	if _, cmd := m.Update(runeKey('n')); cmd != nil || m.act.ask != nil || !strings.Contains(m.chrome.note, "this monitor cannot change tickets") {
		t.Fatalf("n read-only: cmd %v ask %v note %q", cmd, m.act.ask, m.chrome.note)
	}
	m.chrome.note = ""
	if _, cmd := m.Update(runeKey('e')); cmd != nil || m.act.running != "" || m.chrome.note != "" {
		t.Fatalf("e without Edit: cmd %v acting %q note %q", cmd, m.act.running, m.chrome.note)
	}
	m.chrome.note = ""
	if _, cmd := m.Update(runeKey('x')); cmd != nil || m.act.ask != nil || !strings.Contains(m.chrome.note, "cannot change tickets") {
		t.Fatalf("x read-only: cmd %v ask %v note %q", cmd, m.act.ask, m.chrome.note)
	}
}

// n puts the new ticket under the selected epic only when it is an open epic; on a task or
// a closed epic the new ticket has no parent.
func TestNewTicketParent(t *testing.T) {
	s := fixture(t)
	m := loaded(t, s, Options{Act: func(...string) (ActResult, error) { return ActResult{}, nil }}, 200, 50)
	m.show("a") // a task
	m.Update(runeKey('n'))
	if m.act.ask == nil || !m.act.ask.create || m.act.ask.id != "" || !strings.Contains(ansi.Strip(m.View()), "new ticket · title:") {
		t.Fatalf("n on a task: %+v", m.act.ask)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.d.full.ByID["ep"].Status = ticket.Closed
	m.show("ep")
	m.Update(runeKey('n'))
	if m.act.ask == nil || m.act.ask.id != "" {
		t.Fatalf("n on a closed epic must not use it as parent: %+v", m.act.ask)
	}
}

// e hands the terminal to the editor and counts as a running action: a second action waits
// until the editor returns, and the editor's return reloads and says the ticket was edited.
func TestEditRunsOneAtATime(t *testing.T) {
	s := fixture(t)
	var edited []string
	ran := 0
	m := loaded(t, s, Options{Act: func(...string) (ActResult, error) { ran++; return ActResult{}, nil },
		Edit: func(id string) *exec.Cmd { edited = append(edited, id); return exec.Command("true") }}, 200, 50)
	pressDigitOf(t, m, "review")
	_, cmd := m.Update(runeKey('e'))
	if cmd == nil || m.act.running != "edit r" || len(edited) != 1 || edited[0] != "r" {
		t.Fatalf("e: cmd %v acting %q edited %v", cmd, m.act.running, edited)
	}
	if _, again := m.Update(runeKey('e')); again != nil || len(edited) != 1 || !strings.Contains(m.chrome.note, "edit r still runs") {
		t.Fatalf("second e while editing: %v %v %q", again, edited, m.chrome.note)
	}
	if _, a := m.Update(runeKey('a')); a != nil || ran != 0 || !strings.Contains(m.chrome.note, "edit r still runs") {
		t.Fatalf("a while editing: %v ran %d %q", a, ran, m.chrome.note)
	}
	m.Update(actDoneMsg{verb: verbEdit, id: "r"})
	if m.act.running != "" || !strings.Contains(m.chrome.note, "edited r") {
		t.Fatalf("after the editor: acting %q note %q", m.act.running, m.chrome.note)
	}
}

// A new ticket's title typed while another action runs is not lost: the prompt stays open
// with the title until that action is done, and enter then creates the ticket.
func TestNewTicketWhileAnActionRuns(t *testing.T) {
	s := fixture(t)
	var ran [][]string
	m := loaded(t, s, Options{Act: func(args ...string) (ActResult, error) { ran = append(ran, args); return ActResult{}, nil }}, 200, 50)
	pressDigitOf(t, m, "review")
	_, approve := m.Update(runeKey('a')) // runs in the background, not finished yet
	if approve == nil {
		t.Fatal("a did not start the approve")
	}
	m.Update(runeKey('n'))
	if m.act.ask == nil {
		t.Fatalf("n while an action runs: no prompt, note %q", m.chrome.note)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Keep me")})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || m.act.ask == nil || m.act.ask.input != "Keep me" || !strings.Contains(m.chrome.note, "still runs") {
		t.Fatalf("enter while the approve runs: cmd %v, ask %+v, note %q", cmd != nil, m.act.ask, m.chrome.note)
	}
	m.Update(approve()) // the approve is done; enter now creates the ticket with the typed title
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter after the approve did not create the ticket")
	}
	m.Update(cmd())
	if len(ran) != 2 || strings.Join(ran[1], "|") != "create|--|Keep me" {
		t.Fatalf("ran %q", ran)
	}
}

// Each action reports itself done in the words it always used.
func TestActionPastTense(t *testing.T) {
	want := map[verb]string{"approve": "approved", "reject": "rejected", "review": "submitted",
		"close": "closed", "reopen": "reopened", verbEdit: "edit", verbCreate: "create"}
	for v, w := range want {
		if got := v.past(); got != w {
			t.Errorf("%s: %q, want %q", v, got, w)
		}
	}
	if len(actions) != 5 {
		t.Errorf("%d actions: name the past tense of the new one here", len(actions))
	}
}

// A copy says it was copied once it ran, and says when the terminal could not be written.
func TestCopyReportsTheOutcome(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 120, 40)
	m.Update(copyDoneMsg{what: "the id of a"})
	if got := ansi.Strip(m.chrome.note); got != "copied the id of a" {
		t.Fatalf("after a copy: %q", got)
	}
	m.Update(copyDoneMsg{what: "the id of a", err: errors.New("write /dev/tty: input/output error")})
	if got := ansi.Strip(m.chrome.note); got != "copying the id of a failed: write /dev/tty: input/output error" {
		t.Fatalf("after a failed copy: %q", got)
	}
	m.Update(copyDoneMsg{what: "the id of a", err: errors.Join(errors.New("write failed"), errors.New("close failed"))})
	if got := ansi.Strip(m.chrome.note); got != "copying the id of a failed: write failed; close failed" {
		t.Fatalf("two errors, not on one line: %q", got)
	}
}

// The note names the collected ids the last added first; the list itself keeps its order.
func TestIDListNewestFirst(t *testing.T) {
	ids := []string{"a", "b", "c"}
	if got := idList(ids); got != "3 ids: c b a" {
		t.Fatalf("idList: %q", got)
	}
	if !slices.Equal(ids, []string{"a", "b", "c"}) {
		t.Fatalf("the list changed: %v", ids)
	}
}

// Whatever the monitor asks, how to answer is on the screen at the usual widths.
func TestEveryQuestionSaysHowToAnswer(t *testing.T) {
	asks := map[string]*ask{
		"new ticket":            {a: action{Transition: ticket.Transition{Name: string(verbCreate), NeedsReason: true}}, create: true},
		"new ticket in an epic": {a: action{Transition: ticket.Transition{Name: string(verbCreate), NeedsReason: true}}, create: true, id: "gt-1a2b3c4d5e"},
	}
	for _, a := range actions {
		asks[a.Name] = &ask{a: a, id: "gt-1a2b3c4d5e"}
	}
	for name, q := range asks {
		for _, w := range []int{40, 50, 60, 80, 120} {
			for _, text := range []string{"", "a reason", strings.Repeat("a long reason ", 12) + "end"} {
				m := &model{w: w, h: 30}
				q.input = text
				m.act.ask = q
				l := ansi.Strip(m.askLine())
				if !strings.Contains(l, "enter ") || !strings.Contains(l, "esc cancel") || lipgloss.Width(l) > w || text != "" && !strings.Contains(l, text[len(text)-1:]+"█") {
					t.Errorf("%s at %d columns: %q", name, w, l)
				}
			}
		}
	}
}
