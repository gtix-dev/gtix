package monitor

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"gtix.dev/internal/ticket"
)

// An action changes the selected ticket through a gtix command (Options.Act), so the
// monitor checks, logs and commits exactly as the command line does. Nothing is pushed:
// that stays with sync.
type action struct {
	key string
	ticket.Transition
	past string // what the footer says once it is done: "approved"
}

// Actions without a reason run at once; reject and close ask for theirs first.
var actions = []action{
	{"a", ticket.Approve, "approved"},
	{"x", ticket.Reject, "rejected"},
	{"R", ticket.Review, "submitted"},
	{"C", ticket.Close, "closed"},
	{"O", ticket.Reopen, "reopened"},
}

// verb names what an action does: a transition's name, or one of these.
type verb string

const (
	verbEdit   verb = "edit"   // the editor on the ticket
	verbCreate verb = "create" // a new ticket
	verbIDs    verb = "ids"    // short ids on or off (Settings)
)

// past is the verb as the footer reports it done.
func (v verb) past() string {
	for _, a := range actions {
		if verb(a.Name) == v {
			return a.past
		}
	}
	return string(v)
}

func (a action) fits(t *ticket.Ticket) bool { return a.Allows(t.Status) }

// ask is an action waiting for its confirmation (and reason) in the footer.
type ask struct {
	a      action
	id     string // the ticket it acts on; for create, the epic the new ticket goes under
	input  string
	create bool // input is the title of a new ticket
	// confirm: no input, enter runs args (a store setting); the text says what happens
	confirm string
	args    []string
}

type actDoneMsg struct {
	verb verb
	id   string
	res  ActResult
	err  error
}

// ActResult is what the gtix command an action ran said (Options.Act reads it from its output).
type ActResult struct {
	Out       string   // all it printed: a failure's popup shows it
	Notes     []string // what it noted for the user (an unmerged commit), for the footer
	Saved     bool     // it failed after saving the change: only the commit is missing
	CreatedID string   // create: the new ticket's id
}

// selected is the ticket an action applies to: the open one, else the focused row's.
func (m *model) selected() *ticket.Ticket {
	switch m.mode() {
	case modeTicket:
		return m.d.full.ByID[m.ticket.id]
	case modeInsights:
		return nil
	}
	ps, order := m.screen()
	p := ps[order[m.focusIndex(ps, order)]]
	if i := m.list(p.key).sel; i < len(p.rows) {
		return m.d.full.ByID[p.rows[i].id]
	}
	return nil
}

// actionKey starts the action of key on the selected ticket; it reports whether key is one.
func (m *model) actionKey(key string) (tea.Cmd, bool) {
	switch key {
	case "y", "Y", "M":
		t := m.selected()
		if t == nil {
			return nil, true
		}
		text, what := t.ID, "the id of "+t.ID
		switch key {
		case "y": // one id: a list Y adds to starts from it
			m.act.picked = []string{t.ID}
		case "Y": // the id added to the list, or taken out of it; the list copied
			if i := slices.Index(m.act.picked, t.ID); i >= 0 {
				m.act.picked = slices.Delete(m.act.picked, i, i+1)
				if len(m.act.picked) == 0 { // nothing to copy: an empty one would wipe the clipboard
					m.flash(sDim.Render(fmt.Sprintf("took %s out: the list is empty (the clipboard is unchanged)", t.ID)))
					return nil, true
				}
			} else {
				m.act.picked = append(m.act.picked, t.ID)
			}
			text, what = strings.Join(m.act.picked, " "), idList(m.act.picked)
		case "M":
			text, what = ticketMarkdown(t), "the ticket as markdown of "+t.ID
		}
		m.flash(sDim.Render(fmt.Sprintf("copying %s…", what))) // copied once it ran (copyDoneMsg)
		return copyCmd(text, what), true
	case "n":
		if m.o.Act == nil {
			m.flash(sBad.Render("this monitor cannot change tickets"))
			return nil, true
		}
		q := &ask{a: action{key: "n", Transition: ticket.Transition{Name: string(verbCreate), NeedsReason: true}}, create: true}
		if t := m.selected(); t != nil && t.Type == ticket.TypeEpic && t.Status != ticket.Closed {
			q.id = t.ID
		}
		m.act.ask = q
		return nil, true
	case "e":
		t := m.selected()
		if t == nil || m.o.Edit == nil || m.busy() {
			return nil, true
		}
		id := t.ID
		m.act.running = "edit " + id
		return tea.ExecProcess(m.o.Edit(id), func(err error) tea.Msg {
			return actDoneMsg{verb: verbEdit, id: id, err: err}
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
			m.flash(sBad.Render(fmt.Sprintf("%s is %s: cannot %s it", t.ID, t.Status.Label(), a.Name)))
		case !a.NeedsReason:
			return m.run(verb(a.Name), t.ID, []string{a.Name, t.ID}), true
		default:
			m.act.ask = &ask{a: a, id: t.ID}
		}
		return nil, true
	}
	return nil, false
}

// askKey edits the reason of a pending action: enter runs it, esc cancels.
func (m *model) askKey(k tea.KeyMsg) tea.Cmd {
	q := m.act.ask
	if q.confirm != "" { // nothing to type: y and n answer too, and q does not seem dead
		switch k.String() {
		case "y":
			k = tea.KeyMsg{Type: tea.KeyEnter}
		case "n", "q":
			k = tea.KeyMsg{Type: tea.KeyEsc}
		}
	}
	switch k.Type {
	case tea.KeyEsc:
		m.act.ask = nil
		m.flash(sDim.Render(q.a.Name + " cancelled"))
	case tea.KeyEnter:
		if q.confirm != "" {
			if m.busy() {
				return nil
			}
			m.act.ask = nil
			return m.run(verb(q.a.Name), q.id, q.args)
		}
		reason := strings.TrimSpace(q.input)
		if q.a.NeedsReason && reason == "" {
			what := "a reason"
			if q.create {
				what = "a title"
			}
			m.flash(sBad.Render(q.a.Name + " needs " + what))
			return nil
		}
		if m.busy() { // keep what was typed: enter again once the running action is done
			return nil
		}
		m.act.ask = nil
		args := []string{q.a.Name, q.id}
		switch {
		case q.create:
			args = []string{"create"}
			if q.id != "" {
				args = append(args, "--parent", q.id)
			}
			args = append(args, "--", reason) // last, after "--": a title may start with "-"
		case reason != "":
			args = append(args, "--reason", reason)
		}
		return m.run(verb(q.a.Name), q.id, args)
	default:
		if q.confirm == "" {
			q.input, _ = editText(q.input, k)
		}
	}
	return nil
}

// busy says whether an action still runs, in the footer too: a second press of a, or a tap
// while the first approve runs, must not act again, nor on the ticket that moved up after it.
func (m *model) busy() bool {
	if m.act.running != "" {
		m.flash(sDim.Render(m.act.running + " still runs…"))
		return true
	}
	return false
}

// run runs the command of an action in the background; done shows how it went.
func (m *model) run(v verb, id string, args []string) tea.Cmd {
	if m.busy() {
		return nil
	}
	m.act.running = string(v) + " " + id
	act := m.o.Act
	m.flash(sDim.Render(string(v) + " " + id + "…"))
	return func() tea.Msg {
		res, err := act(args...)
		return actDoneMsg{verb: v, id: id, res: res, err: err}
	}
}

// done shows the outcome of an action and the store as it is now. A failure opens a popup
// with all the command said, not only a line in the footer that goes away.
func (m *model) done(msg actDoneMsg) {
	m.act.running = ""
	m.reload()
	if msg.err != nil && msg.verb == verbEdit { // the editor had the terminal: what it said is there
		m.popup(sBad, "edit "+msg.id+" failed", []string{msg.err.Error(), "",
			"What gtix said is on the terminal under the monitor (scroll back after q). A change",
			"saved but not committed (a signing key not loaded) is committed by the next change or sync."})
		m.flash(sBad.Render("edit " + msg.id + " failed"))
		return
	}
	if msg.err != nil {
		text := strings.TrimSpace(msg.res.Out)
		if text == "" {
			text = msg.err.Error()
		}
		var lines []string
		for l := range strings.SplitSeq(text, "\n") {
			lines = append(lines, strings.TrimPrefix(l, "gtix: "))
		}
		what := strings.TrimSpace(string(msg.verb) + " " + msg.id)
		if msg.res.Saved {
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
	case msg.verb == verbEdit:
		m.flash(sOK.Render("edited " + msg.id))
	case msg.verb == verbIDs:
		say := "short ids: off · new ids are long again"
		if msg.id == "short" {
			out := strings.Split(strings.TrimSpace(msg.res.Out), "\n")
			say = out[len(out)-1] // short ids: on, N tickets renamed
		}
		m.flash(sOK.Render(say))
	case msg.verb == verbCreate:
		id := msg.res.CreatedID
		if m.d.full.ByID[id] != nil {
			m.show(id) // the new ticket, to check it or edit it (e)
		}
		m.flash(sOK.Render("created " + id + " · s commits and syncs · e edits it"))
	default:
		st := ""
		if t := m.d.full.ByID[msg.id]; t != nil {
			st = " → " + t.Status.Label()
		}
		var note strings.Builder
		note.WriteString(sOK.Render(fmt.Sprintf("%s %s%s · s commits and syncs", msg.verb.past(), msg.id, st)))
		for _, n := range msg.res.Notes { // what the command noted, e.g. an unmerged commit
			note.WriteString(" · " + sWarn.Render(n))
		}
		m.flash(note.String())
	}
}

// askLine is the footer while an action waits for confirmation.
func (m *model) askLine() string {
	q := m.act.ask
	if q.confirm != "" {
		// the keys first: what is cut off at the edge must not be how to answer
		return trunc(sWarn.Bold(true).Render("enter confirms · esc cancels")+"  "+sTitle.Render(q.confirm), m.w)
	}
	need := " · reason: "
	head := q.a.Name + " " + q.id
	if q.create {
		head, need = "new ticket", " · title: "
		if q.id != "" {
			head += " under " + q.id
		}
	}
	label, hint := sTitle.Render(head)+need, "  enter "+q.a.Name+" · esc cancel"
	if lipgloss.Width(label+q.input+"█"+hint) > m.w { // narrow: shorter, but still how to answer
		hint = "  enter · esc cancel"
	}
	if lipgloss.Width(label+q.input+"█"+hint) > m.w && q.create && q.input == "" {
		label = sTitle.Render(head) + ": "
	}
	// a long reason gives way to the keys: its end and the cursor show
	if room := m.w - lipgloss.Width(hint); room >= 20 && lipgloss.Width(label+q.input+"█") > room {
		return typing(label, q.input, "", room) + sDim.Render(hint)
	}
	return typing(label, q.input, hint, m.w)
}

// actionButtons are the actions the open ticket allows, as footer buttons.
func (m *model) actionButtons(t *ticket.Ticket) []footButton {
	var bs []footButton
	if m.o.Act != nil {
		for _, a := range actions {
			if a.fits(t) {
				bs = append(bs, keyButton(a.key+" "+a.Name, runeKey(rune(a.key[0]))))
			}
		}
	}
	if m.o.Edit != nil {
		bs = append(bs, keyButton("e edit", runeKey('e')))
	}
	return append(bs, keyButton("y copy id", runeKey('y')))
}

// copyDoneMsg says how copying what ("the id of gt-1", "2 ids: gt-2 gt-1") went.
type copyDoneMsg struct {
	what string
	err  error
}

// copyCmd puts text on the clipboard of the terminal (OSC 52), which also works over ssh;
// what names it in the note that says how it went.
func copyCmd(text, what string) tea.Cmd {
	return func() tea.Msg {
		seq := fmt.Sprintf("\x1b]52;c;%s\a", base64.StdEncoding.EncodeToString([]byte(text)))
		return copyDoneMsg{what: what, err: writeTerm(seq)}
	}
}

// idList names the ids Y collected, for the note, the last added first, so the one just
// added shows even where a long list is cut off: "2 ids: gt-2 gt-1". The clipboard has
// them in the order added.
func idList(ids []string) string {
	if len(ids) == 1 {
		return "1 id: " + ids[0]
	}
	newest := slices.Clone(ids)
	slices.Reverse(newest)
	return fmt.Sprintf("%d ids: %s", len(ids), strings.Join(newest, " "))
}

// writeTerm writes to the terminal: writeTerminal, or a test's stand-in.
var writeTerm = writeTerminal

// writeTerminal writes seq to the terminal, even when stderr is redirected; to stderr when
// there is none.
func writeTerminal(seq string) error {
	if tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0); err == nil {
		_, werr := tty.WriteString(seq)
		return errors.Join(werr, tty.Close())
	}
	_, err := os.Stderr.WriteString(seq)
	return err
}

// copied says how a copy went. The terminal cannot say whether it took the text: what the
// note can say is that it was sent.
func (m *model) copied(msg copyDoneMsg) {
	if msg.err != nil {
		why := strings.ReplaceAll(msg.err.Error(), "\n", "; ") // a failed write and close: one line
		m.flash(sBad.Render(fmt.Sprintf("copying %s failed: %s", msg.what, why)))
		return
	}
	m.flash(sOK.Render("copied " + msg.what))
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
