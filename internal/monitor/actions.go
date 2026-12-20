package monitor

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// An action changes the selected ticket through a gtix command (Options.Act), so the
// monitor checks, logs and commits exactly as the command line does. Nothing is pushed:
// that stays with sync.
type action struct {
	key, verb string
	from      []ticket.Status // statuses it applies to; nil: any but closed
	reason    int             // 0 runs at once, 1 asks for an optional one, 2 needs one
}

// Actions without a reason run at once; reject and close ask for theirs first.
var actions = []action{
	{"a", "approve", []ticket.Status{ticket.InReview}, 0},
	{"x", "reject", []ticket.Status{ticket.InReview}, 2},
	{"R", "review", []ticket.Status{ticket.InProgress}, 0},
	{"C", "close", nil, 2},
	{"O", "reopen", []ticket.Status{ticket.Closed}, 0},
}

func (a action) fits(t *ticket.Ticket) bool {
	if a.from == nil {
		return t.Status != ticket.Closed
	}
	return slices.Contains(a.from, t.Status)
}

// ask is an action waiting for its confirmation (and reason) in the footer.
type ask struct {
	a      action
	id     string // the ticket it acts on; for create, the epic the new ticket goes under
	input  string
	create bool // input is the title of a new ticket
}

type actDoneMsg struct {
	verb, id, out string
	err           error
}

// selected is the ticket an action applies to: the open one, else the focused row's.
func (m *model) selected() *ticket.Ticket {
	if m.detail != "" {
		return m.d.full.ByID[m.detail]
	}
	if m.insights {
		return nil
	}
	ps, order := m.screen()
	p := ps[order[m.focusIndex(ps, order)]]
	if i := m.sel[p.key]; i < len(p.rows) {
		return m.d.full.ByID[p.rows[i].id]
	}
	return nil
}

// actionKey starts the action of key on the selected ticket; it reports whether key is one.
func (m *model) actionKey(key string) (tea.Cmd, bool) {
	switch key {
	case "y", "Y":
		t := m.selected()
		if t == nil {
			return nil, true
		}
		text, what := t.ID, "id"
		if key == "Y" {
			text, what = ticketMarkdown(t), "ticket as markdown"
		}
		m.flash(sOK.Render(fmt.Sprintf("copied the %s of %s", what, t.ID)))
		return copyCmd(text), true
	case "n":
		if m.o.Act == nil {
			m.flash(sBad.Render("this monitor cannot change tickets"))
			return nil, true
		}
		q := &ask{a: action{key: "n", verb: "create", reason: 2}, create: true}
		if t := m.selected(); t != nil && t.Type == "epic" && t.Status != ticket.Closed {
			q.id = t.ID
		}
		m.ask = q
		return nil, true
	case "e":
		t := m.selected()
		if t == nil || m.o.Edit == nil || m.busy() {
			return nil, true
		}
		id := t.ID
		m.acting = "edit " + id
		return tea.ExecProcess(m.o.Edit(id), func(err error) tea.Msg {
			return actDoneMsg{verb: "edit", id: id, err: err}
		}), true
	}
	for _, a := range actions {
		if a.key != key {
			continue
		}
		t := m.selected()
		switch {
		case m.busy():
		case t == nil:
			m.flash(sDim.Render("select a ticket first"))
		case m.o.Act == nil:
			m.flash(sBad.Render("this monitor cannot change tickets"))
		case !a.fits(t):
			m.flash(sBad.Render(fmt.Sprintf("%s is %s: cannot %s it", t.ID, strings.ReplaceAll(string(t.Status), "_", " "), a.verb)))
		case a.reason == 0:
			return m.run(a.verb, t.ID, []string{a.verb, t.ID}), true
		default:
			m.ask = &ask{a: a, id: t.ID}
		}
		return nil, true
	}
	return nil, false
}

// askKey edits the reason of a pending action: enter runs it, esc cancels.
func (m *model) askKey(k tea.KeyMsg) tea.Cmd {
	q := m.ask
	switch k.Type {
	case tea.KeyEsc:
		m.ask = nil
		m.flash(sDim.Render(q.a.verb + " cancelled"))
	case tea.KeyEnter:
		reason := strings.TrimSpace(q.input)
		if q.a.reason == 2 && reason == "" {
			m.flash(sBad.Render(q.a.verb + " needs " + map[bool]string{true: "a title", false: "a reason"}[q.create]))
			return nil
		}
		if m.busy() { // keep what was typed: enter again once the running action is done
			return nil
		}
		m.ask = nil
		args := []string{q.a.verb, q.id}
		switch {
		case q.create:
			args = []string{"create", reason}
			if q.id != "" {
				args = append(args, "--parent", q.id)
			}
		case reason != "":
			args = append(args, "--reason", reason)
		}
		return m.run(q.a.verb, q.id, args)
	case tea.KeyBackspace:
		if r := []rune(q.input); len(r) > 0 {
			q.input = string(r[:len(r)-1])
		}
	case tea.KeyRunes, tea.KeySpace:
		q.input += string(k.Runes)
	}
	return nil
}

// busy says whether an action still runs, in the footer too: a second press of a, or a tap
// while the first approve runs, must not act again, nor on the ticket that moved up after it.
func (m *model) busy() bool {
	if m.acting != "" {
		m.flash(sDim.Render(m.acting + " still runs…"))
		return true
	}
	return false
}

// run runs the command of an action in the background; done shows how it went.
func (m *model) run(verb, id string, args []string) tea.Cmd {
	if m.busy() {
		return nil
	}
	m.acting = verb + " " + id
	act := m.o.Act
	m.flash(sDim.Render(verb + " " + id + "…"))
	return func() tea.Msg {
		out, err := act(args...)
		return actDoneMsg{verb: verb, id: id, out: out, err: err}
	}
}

// done shows the outcome of an action and the store as it is now. A failure opens a popup
// with all the command said, not only a line in the footer that goes away.
func (m *model) done(msg actDoneMsg) {
	m.acting = ""
	m.reload()
	if msg.err != nil && msg.verb == "edit" { // the editor had the terminal: what it said is there
		m.popup(sBad, "edit "+msg.id+" failed", []string{msg.err.Error(), "",
			"What gtix said is on the terminal under the monitor (scroll back after q). A change",
			"saved but not committed (a signing key not loaded) is committed by the next change or sync."})
		m.flash(sBad.Render("edit " + msg.id + " failed"))
		return
	}
	if msg.err != nil {
		text := strings.TrimSpace(msg.out)
		if text == "" {
			text = msg.err.Error()
		}
		var lines []string
		for _, l := range strings.Split(text, "\n") {
			lines = append(lines, strings.TrimPrefix(l, "gtix: "))
		}
		what := strings.TrimSpace(msg.verb + " " + msg.id)
		if strings.Contains(text, store.Saved) {
			lines = append(lines, "", "The monitor cannot ask for a passphrase. Unlock the key as above, or run the command in a terminal.")
			m.popup(sWarn, what+": saved, not committed yet", lines)
			m.flash(sWarn.Render(what + ": saved, not committed yet"))
			return
		}
		m.popup(sBad, what+" failed", lines)
		m.flash(sBad.Render(what + " failed: " + firstLine(lines[0])))
		return
	}
	switch {
	case msg.verb == "edit":
		m.flash(sOK.Render("edited " + msg.id))
	case msg.verb == "create":
		id := ""
		for _, l := range strings.Split(msg.out, "\n") { // the id; notes start with gtix:
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "gtix:") {
				id = l
			}
		}
		if m.d.full.ByID[id] != nil {
			m.show(id) // the new ticket, to check it or edit it (e)
		}
		m.flash(sOK.Render("created " + id + " · s commits and syncs · e edits it"))
	default:
		st := ""
		if t := m.d.full.ByID[msg.id]; t != nil {
			st = " → " + strings.ReplaceAll(string(t.Status), "_", " ")
		}
		note := sOK.Render(fmt.Sprintf("%s %s%s · s commits and syncs", pastTense(msg.verb), msg.id, st))
		for _, l := range strings.Split(msg.out, "\n") { // what the command noted, e.g. an unmerged commit
			if n, ok := strings.CutPrefix(strings.TrimSpace(l), "gtix: note: "); ok {
				note += " · " + sWarn.Render(n)
			}
		}
		m.flash(note)
	}
}

func pastTense(verb string) string {
	switch verb {
	case "approve":
		return "approved"
	case "review":
		return "submitted"
	case "reject", "reopen":
		return verb + "ed"
	case "close":
		return "closed"
	}
	return verb
}

// askLine is the footer while an action waits for confirmation.
func (m *model) askLine() string {
	q := m.ask
	need := map[int]string{0: "", 1: " · reason (optional): ", 2: " · reason: "}[q.a.reason]
	head := q.a.verb + " " + q.id
	if q.create {
		head, need = "new ticket", " · title: "
		if q.id != "" {
			head += " under " + q.id
		}
	}
	line := sTitle.Render(head) + need
	if q.a.reason > 0 {
		line += q.input + "█"
	}
	return line + sDim.Render("  enter "+q.a.verb+" · esc cancel")
}

// actionButtons are the actions the open ticket allows, as footer buttons.
func (m *model) actionButtons(t *ticket.Ticket) ([]string, []tea.KeyMsg) {
	var labels []string
	var keys []tea.KeyMsg
	if m.o.Act != nil {
		for _, a := range actions {
			if a.fits(t) {
				labels, keys = append(labels, a.key+" "+a.verb), append(keys, runeKey(rune(a.key[0])))
			}
		}
	}
	if m.o.Edit != nil {
		labels, keys = append(labels, "e edit"), append(keys, runeKey('e'))
	}
	return append(labels, "y copy id"), append(keys, runeKey('y'))
}

// copyCmd puts text on the clipboard of the terminal (OSC 52), which also works over ssh.
func copyCmd(text string) tea.Cmd {
	return func() tea.Msg {
		seq := fmt.Sprintf("\x1b]52;c;%s\a", base64.StdEncoding.EncodeToString([]byte(text)))
		if tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0); err == nil { // the terminal, even when stderr is redirected
			defer tty.Close()
			tty.WriteString(seq)
			return nil
		}
		os.Stderr.WriteString(seq)
		return nil
	}
}

func ticketMarkdown(t *ticket.Ticket) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s: %s\n\n%s · %s · %s", t.ID, t.Title, t.Status, t.PriorityLabel(), t.Type)
	if len(t.Labels) > 0 {
		fmt.Fprintf(&b, " · %s", strings.Join(t.Labels, ", "))
	}
	b.WriteString("\n")
	if t.Description != "" {
		b.WriteString("\n" + strings.TrimSpace(t.Description) + "\n")
	}
	if t.Acceptance != "" {
		b.WriteString("\n## Acceptance criteria\n\n" + strings.TrimSpace(t.Acceptance) + "\n")
	}
	return b.String()
}

// SelfCommand runs this program with args in the current directory, for Options.Act and
// Options.Edit.
func SelfCommand(args ...string) *exec.Cmd {
	self, err := os.Executable()
	if err != nil {
		self = os.Args[0]
	}
	return exec.Command(self, args...)
}
