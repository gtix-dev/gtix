package monitor

import (
	"encoding/base64"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// loaded is a monitor over s, loaded and sized, the way the other tests set one up.
func loaded(t *testing.T, s *store.Store, o Options, w, h int) *model {
	t.Helper()
	if o.Interval == 0 {
		o.Interval = time.Hour
	}
	m := newModel(s, o)
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m.View()
	return m
}

// isolatedRepo makes a throwaway code repository with one commit, points git at a throwaway
// global config and moves into the repository, so nothing reaches the user's git.
func isolatedRepo(t *testing.T) string {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	content := "[user]\n\tname = tester\n\temail = tester@example.invalid\n[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n"
	if err := os.WriteFile(cfg, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GTIX_DIR", "")
	t.Setenv(store.DeferEnv, "")
	repo := filepath.Join(t.TempDir(), "code")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(repo))
	gitIn(t, repo, "init", "-q")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "code")
	t.Chdir(repo)
	return repo
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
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
	msg := copyCmd("gt-1 ✓", "id", "gt-1")()
	os.Stderr = orig
	w.Close()
	got, _ := io.ReadAll(r)
	if d, ok := msg.(copyDoneMsg); !ok || d.err != nil || d.id != "gt-1" {
		t.Fatalf("copy said %#v", msg)
	}
	want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte("gt-1 ✓")) + "\a"
	if string(got) != want {
		t.Fatalf("sequence %q, want %q", got, want)
	}
}

// y copies the selected ticket's id and Y the ticket as markdown, in the board and in the
// ticket view; each says what it is copying (copied once the command ran:
// TestCopyReportsTheOutcome). (The commands are not run here: on a developer's terminal that
// would overwrite the clipboard.)
func TestCopyKeysFlashWhatTheyCopy(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 200, 50)
	m.board.focus = "review"
	_, cmd := m.Update(runeKey('y'))
	if cmd == nil || !strings.Contains(m.chrome.note, "copying the id of r…") {
		t.Fatalf("y: cmd %v note %q", cmd, m.chrome.note)
	}
	m.show("c")
	_, cmd = m.Update(runeKey('Y'))
	if cmd == nil || !strings.Contains(m.chrome.note, "copying the ticket as markdown of c…") {
		t.Fatalf("Y: cmd %v note %q", cmd, m.chrome.note)
	}
	if m.ticket.id != "c" {
		t.Fatal("Y closed the ticket view")
	}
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
	for _, k := range "yYe" {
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
	m.board.focus = "review"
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
	m.board.focus = "review"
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
	m.board.focus = "review"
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

// s in a store without a remote commits the changes the actions left pending, in one
// commit named after them, and the header stops counting them.
func TestSyncWithoutRemoteCommitsPending(t *testing.T) {
	isolatedRepo(t)
	s, _, err := store.InitWith(store.InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tk := &ticket.Ticket{ID: "gt-1", Title: "Pending work", Status: ticket.InReview, Type: "task", Priority: 2, Created: now, Updated: now}
	if err := s.Mutate("create gt-1", func() error { return s.Put(tk) }); err != nil {
		t.Fatal(err)
	}
	t.Setenv(store.DeferEnv, "1")
	if err := s.Mutate("approve gt-1", func() error {
		tk.Status = ticket.Closed
		return s.Put(tk)
	}); err != nil {
		t.Fatal(err)
	}
	if p := s.Pending(); len(p) != 1 {
		t.Fatalf("pending %v", p)
	}
	head := gitIn(t, s.Root, "rev-parse", "HEAD")

	m := loaded(t, s, Options{}, 200, 50)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "no remote") || !strings.Contains(v, "✎ 1 to commit (s)") {
		t.Fatalf("header does not count the pending change:\n%s", firstLine(v))
	}
	if _, quit := m.Update(runeKey('q')); quit != nil || !strings.Contains(m.chrome.note, "1 change(s) not committed yet") {
		t.Fatalf("q with a change pending quit at once: note %q", m.chrome.note)
	}
	_, cmd := m.Update(runeKey('s'))
	if cmd == nil || !m.sync.running || !strings.Contains(m.sync.shown.msg, "committing…") {
		t.Fatalf("s: cmd %v syncing %v msg %q", cmd, m.sync.running, m.sync.shown.msg)
	}
	if _, again := m.Update(runeKey('s')); again != nil {
		t.Fatal("a second s while the first runs started another")
	}
	msg := cmd()
	if d, ok := msg.(syncDoneMsg); !ok || !d.local || d.committed != 1 || d.err != nil || !d.asked {
		t.Fatalf("sync message %+v", msg)
	}
	m.Update(msg)
	if m.sync.running || !strings.Contains(m.chrome.note, "committed 1 change(s) · no remote to push to") {
		t.Fatalf("after s: syncing %v note %q", m.sync.running, m.chrome.note)
	}
	if v := ansi.Strip(m.View()); strings.Contains(firstLine(v), "✎") {
		t.Fatalf("header still counts uncommitted changes:\n%s", firstLine(v))
	}
	if p := s.Pending(); len(p) != 0 {
		t.Fatalf("still pending: %v", p)
	}
	if st := gitIn(t, s.Root, "status", "--porcelain"); st != "" {
		t.Fatalf("store not clean after s:\n%s", st)
	}
	if subj := gitIn(t, s.Root, "log", "-1", "--format=%s"); subj != "approve gt-1" || gitIn(t, s.Root, "rev-parse", "HEAD~1") != head {
		t.Fatalf("expected one commit named after the pending change, got %q", subj)
	}

	_, cmd = m.Update(runeKey('s')) // nothing left: says so, instead of "committed 0"
	m.Update(cmd())
	if !strings.Contains(m.chrome.note, "nothing to commit") {
		t.Fatalf("s with nothing pending: %q", m.chrome.note)
	}
	if _, quit := m.Update(runeKey('q')); quit != nil || !strings.Contains(m.chrome.note, "again to quit") {
		t.Fatalf("one q quit, or did not say how: %q", m.chrome.note)
	}
	if _, quit := m.Update(runeKey('q')); quit == nil {
		t.Fatal("q q with nothing pending did not quit")
	} else if _, ok := quit().(tea.QuitMsg); !ok {
		t.Fatal("q returned something else than quit")
	}
}

// A plain store has nothing to sync: s does nothing, and starting the monitor with a sync
// period still schedules its reloads.
func TestSyncInPlainStoreAndTicks(t *testing.T) {
	m := loaded(t, fixture(t), Options{SyncEvery: time.Minute}, 160, 40)
	if _, cmd := m.Update(runeKey('s')); cmd != nil || m.sync.running {
		t.Fatalf("s in a plain store: %v syncing %v", cmd, m.sync.running)
	}
	if m.Init() == nil {
		t.Fatal("Init scheduled nothing")
	}
	if msg := tick(time.Millisecond)(); func() bool { _, ok := msg.(tickMsg); return !ok }() {
		t.Fatalf("tick sent %T", msg)
	}
	if _, cmd := m.Update(tickMsg(time.Now())); cmd == nil {
		t.Fatal("a reload did not schedule the next one")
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

// firstField is the first word without a trailing colon.
func TestFirstField(t *testing.T) {
	for in, want := range map[string]string{"": "", "   ": "", "blocker: disk full": "blocker", "  progress  x": "progress", "a:b c": "a:b"} {
		if got := firstField(in); got != want {
			t.Errorf("firstField(%q) = %q, want %q", in, got, want)
		}
	}
}

// With a remote, s commits the pending changes and pushes them in the same sync, and says
// how much it exchanged.
func TestSyncWithRemotePushesPending(t *testing.T) {
	repo := isolatedRepo(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitIn(t, filepath.Dir(remote), "init", "-q", "--bare", remote)
	gitIn(t, repo, "remote", "add", "origin", remote)
	gitIn(t, repo, "push", "-q", "origin", "HEAD")
	s, _, err := store.InitWith(store.InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	t.Setenv(store.DeferEnv, "1")
	if err := s.Mutate("create gt-1", func() error {
		return s.Put(&ticket.Ticket{ID: "gt-1", Title: "Shared", Status: ticket.Open, Type: "task", Created: now, Updated: now})
	}); err != nil {
		t.Fatal(err)
	}
	m := loaded(t, s, Options{}, 200, 50)
	if v := firstLine(ansi.Strip(m.View())); !strings.Contains(v, "✎ 1 to commit (s)") || strings.Contains(v, "no remote") {
		t.Fatalf("header: %s", v)
	}
	_, cmd := m.Update(runeKey('s'))
	if cmd == nil || !strings.Contains(m.sync.shown.msg, "syncing…") {
		t.Fatalf("s: cmd %v msg %q", cmd, m.sync.shown.msg)
	}
	msg := cmd()
	if d, ok := msg.(syncDoneMsg); !ok || d.err != nil || d.local || d.res.Pushed == 0 {
		t.Fatalf("sync message %+v", msg)
	}
	m.Update(msg)
	v := firstLine(ansi.Strip(m.View()))
	if strings.Contains(v, "✎") || !strings.Contains(v, "pushed") || m.sync.shown.at.IsZero() {
		t.Fatalf("after s: %s", v)
	}
	if got := gitIn(t, remote, "log", "-1", "--format=%s", store.DefaultBranch); got != "create gt-1" {
		t.Fatalf("remote has %q", got)
	}
}

func lastLine(s string) string { return s[strings.LastIndex(s, "\n")+1:] }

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

// The filter, the scope search and an action's reason edit their text alike: by characters,
// not bytes, and backspace on nothing changes nothing.
func TestTextInputsEditByCharacter(t *testing.T) {
	isolatedRepo(t) // the scoped store reads the branch
	s := scoped(t)
	runes := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }
	bs := tea.KeyMsg{Type: tea.KeyBackspace}
	for _, c := range []struct {
		name  string
		start func(m *model)
		text  func(m *model) string
	}{
		{"filter", func(m *model) { m.Update(runeKey('/')) }, func(m *model) string { return m.board.filter }},
		{"scope find", func(m *model) {
			m.Update(runeKey('S'))
			if m.Update(runeKey('/')); !m.board.scopeTyping {
				t.Fatal("/ in Scopes does not search the scopes")
			}
		}, func(m *model) string { return m.prefs.scopeFind }},
		{"reason", func(m *model) { m.Update(runeKey('C')) }, func(m *model) string { return m.act.ask.input }},
	} {
		m := newModel(s, Options{Interval: time.Hour, Act: func(...string) (ActResult, error) { return ActResult{}, nil }})
		var err error
		if m.d, err = load(m.b, m.o, m.prefs); err != nil {
			t.Fatal(err)
		}
		m.w, m.h = 140, 40
		m.View()
		c.start(m)
		m.Update(bs) // nothing to take: still typing, still empty
		m.Update(runes("ä界"))
		m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
		m.Update(runes("x"))
		if got := c.text(m); got != "ä界 x" {
			t.Fatalf("%s: typed %q", c.name, got)
		}
		for _, want := range []string{"ä界 ", "ä界", "ä", "", ""} {
			m.Update(bs)
			if got := c.text(m); got != want {
				t.Fatalf("%s: backspace left %q, want %q", c.name, got, want)
			}
		}
	}
}

// A tap hits a zone from its first column and line up to, not including, its end; cards and
// related tickets take the whole line.
func TestZoneEdges(t *testing.T) {
	type at struct{ x, y int }
	for _, c := range []struct {
		name    string
		z       zone
		in, out []at
	}{
		{"rect", rect{x: 10, y: 5, w: 4, h: 3}, []at{{10, 5}, {13, 7}}, []at{{9, 5}, {14, 5}, {10, 4}, {10, 8}}},
		{"button", button{x0: 3, x1: 9, y: 20}, []at{{3, 20}, {8, 20}}, []at{{2, 20}, {9, 20}, {3, 19}, {3, 21}}},
		{"card", hit{y0: 4, y1: 7}, []at{{0, 4}, {500, 6}}, []at{{0, 3}, {0, 7}}},
		{"link", link{line: 12}, []at{{0, 12}, {500, 12}}, []at{{0, 11}, {0, 13}}},
		{"insights item", itarget{line: 8, x0: 2, x1: 30}, []at{{2, 8}, {29, 8}}, []at{{1, 8}, {30, 8}, {2, 7}, {2, 9}}},
	} {
		for _, p := range c.in {
			if !c.z.area().has(p.x, p.y) {
				t.Errorf("%s: %v misses", c.name, p)
			}
		}
		for _, p := range c.out {
			if c.z.area().has(p.x, p.y) {
				t.Errorf("%s: %v hits", c.name, p)
			}
		}
	}
}

// With a search and an action's prompt both on (no key leads there today), the keys and the
// dashboard's footer go to the search, the small board's footer shows the action's prompt.
func TestPromptOrderPerCaller(t *testing.T) {
	s := fixture(t)
	m := newModel(s, Options{Interval: time.Hour, Act: func(...string) (ActResult, error) { return ActResult{}, nil }})
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.board.filtering = true
	m.act.ask = &ask{a: actions[3], id: "c"}
	m.w, m.h = 140, 40
	if f := ansi.Strip(m.footer(39)); !strings.HasPrefix(f, "filter: ") {
		t.Fatalf("dashboard footer: %q", f)
	}
	m.w, m.h = 60, 20
	if f := ansi.Strip(m.compactFooter(19, nil)); !strings.HasPrefix(f, "close c") {
		t.Fatalf("small board footer: %q", f)
	}
	m.Update(runeKey('z'))
	if m.board.filter != "z" || m.act.ask.input != "" {
		t.Fatalf("the key went to %q / %q", m.board.filter, m.act.ask.input)
	}
}

// A copy says it was copied once it ran, and says when the terminal could not be written.
func TestCopyReportsTheOutcome(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 120, 40)
	m.Update(copyDoneMsg{what: "id", id: "a"})
	if got := ansi.Strip(m.chrome.note); got != "copied the id of a" {
		t.Fatalf("after a copy: %q", got)
	}
	m.Update(copyDoneMsg{what: "id", id: "a", err: errors.New("write /dev/tty: input/output error")})
	if got := ansi.Strip(m.chrome.note); got != "copying the id of a failed: write /dev/tty: input/output error" {
		t.Fatalf("after a failed copy: %q", got)
	}
	m.Update(copyDoneMsg{what: "id", id: "a", err: errors.Join(errors.New("write failed"), errors.New("close failed"))})
	if got := ansi.Strip(m.chrome.note); got != "copying the id of a failed: write failed; close failed" {
		t.Fatalf("two errors, not on one line: %q", got)
	}
}

// Only a tap on a panel ends typing a filter: one that closes a popup or hits nothing (the
// header) leaves it, so the next letter still goes into the filter, not to an action.
func TestTapThatHitsNothingKeepsFiltering(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 140, 40)
	m.Update(runeKey('/'))
	m.View()
	m.popup(sBad, "sync failed", []string{"remote unreachable"})
	m.View()
	tap := func(x, y int) {
		m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		m.View()
	}
	tap(5, 5) // closes the popup
	if m.chrome.pop != nil || !m.board.filtering {
		t.Fatalf("closing the popup: pop=%v filtering=%v", m.chrome.pop != nil, m.board.filtering)
	}
	tap(70, 0) // the header
	if !m.board.filtering {
		t.Fatal("a tap on the header ended typing")
	}
	m.Update(runeKey('a'))
	if m.board.filter != "a" || m.act.ask != nil {
		t.Fatalf("a went to the board: filter %q ask %v", m.board.filter, m.act.ask)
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
	press("7", "m", "esc") // m on Activity (no tab): the tab left is still Review
	if m.board.focus != pReview {
		t.Fatalf("back from More opened on Activity: %q", m.board.focus)
	}
	press("6", "right") // Epics, the last tab: → goes to More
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
		if m.chrome.nums[pMore] != 0 || m.chrome.nums[pCritical] != 4 && m.chrome.nums[pCritical] != 0 {
			t.Errorf("width %d: digits %v", w, m.chrome.nums)
		}
		press("6")
		if m.board.focus != pEpics {
			t.Errorf("width %d: 6 focused %q", w, m.board.focus)
		}
	}
}

// The tab left for More has no tab any more (a narrower screen): back from More goes to Next,
// also when the screen narrowed while that panel was focused.
func TestBackFromMoreWhenTheTabIsGone(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 60, 20)
	m.View()
	for _, k := range []string{"6", "m"} { // Epics has a tab at 60 columns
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
	for _, k := range []string{"2", "m", "esc", "6"} {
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
	}{{"4", pReady}, {"2", pReview}} { // Critical has no tab at 60 columns, Review has
		m := loaded(t, fixture(t), Options{}, 60, 20)
		m.View()
		for _, k := range []string{"6", "v", "v", c.digit, "v", "m", "esc"} { // tabs, dashboard, back to auto
			m.Update(keyNamed(k))
			m.View()
		}
		if m.board.focus != c.want {
			t.Errorf("%s on the dashboard, then More and back: %q, want %q", c.digit, m.board.focus, c.want)
		}
	}
}
