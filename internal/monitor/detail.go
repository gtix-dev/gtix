package monitor

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/render"
	"gtix.dev/internal/ticket"
)

var (
	sCode  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "30", Dark: "116"})
	sHead  = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	sLabel = lipgloss.NewStyle().Foreground(cReview)
	sBlack = lipgloss.NewStyle().Foreground(lipgloss.Color("0")).Bold(true)
)

// badge is the status as a coloured block: " IN PROGRESS ".
func badge(st ticket.Status) string {
	bg := map[ticket.Status]lipgloss.TerminalColor{ticket.Open: cDim, ticket.InProgress: cWarn, ticket.InReview: cReview, ticket.Closed: cOK}[st]
	return sBlack.Background(bg).Render(" " + strings.ToUpper(st.Label()) + " ")
}

// idBadge is the ticket id at the top of its page, on a bright background, so the eye finds
// it before the status next to it.
func idBadge(id string) string {
	return sBlack.Background(cAccent).Render(" " + id + " ")
}

// section is a full-width rule with a title: "── Depends on (2) ─────".
func section(title string, width int) string {
	t := "── " + title + " "
	return sHead.Render(t) + sDim.Render(strings.Repeat("─", max(0, width-lipgloss.Width(t))))
}

// wrapIndent word-wraps styled text, prefixing the first line with first and the others
// with rest.
func wrapIndent(s string, width int, first, rest string) []string {
	w := max(width-max(lipgloss.Width(first), lipgloss.Width(rest)), 8)
	lines := strings.Split(ansi.Wrap(s, w, ""), "\n")
	for i := range lines {
		if i == 0 {
			lines[i] = first + lines[i]
		} else {
			lines[i] = rest + lines[i]
		}
	}
	return lines
}

var (
	reCode   = regexp.MustCompile("`([^`]+)`")
	reBold   = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	reBullet = regexp.MustCompile(`^(\s*)([-*+]|\d+[.)])\s+(.*)$`)
	reHead   = regexp.MustCompile(`^#{1,6}\s+(.*)$`)
)

// inline renders code spans and bold. Code is verbatim: bold applies only between the spans,
// so the ** of `f(**kw)` stays.
func inline(s string) string {
	bold := func(t string) string {
		return reBold.ReplaceAllStringFunc(t, func(m string) string { return sBold.Render(strings.Trim(m, "*")) })
	}
	var b strings.Builder
	last := 0
	for _, loc := range reCode.FindAllStringSubmatchIndex(s, -1) {
		b.WriteString(bold(s[last:loc[0]]))
		b.WriteString(sCode.Render(s[loc[2]:loc[3]]))
		last = loc[1]
	}
	b.WriteString(bold(s[last:]))
	return b.String()
}

// markdown renders the common subset of markdown found in tickets: headings, bullets with
// hanging indent, fenced code, inline code and bold. Everything else is wrapped text.
func markdown(text string, width int, indent string) []string {
	var out []string
	code := false
	for raw := range strings.SplitSeq(strings.ReplaceAll(text, "\t", "    "), "\n") {
		l := strings.TrimRight(raw, " ")
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			code = !code
			continue
		}
		switch {
		case code:
			for c := range strings.SplitSeq(ansi.Hardwrap(l, max(width-len(indent)-2, 8), true), "\n") {
				out = append(out, indent+sCode.Render("│ "+c))
			}
		case l == "":
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
		case reHead.MatchString(l):
			out = append(out, wrapIndent(sHead.Render(reHead.FindStringSubmatch(l)[1]), width, indent, indent)...)
		case reBullet.MatchString(l):
			m := reBullet.FindStringSubmatch(l)
			lead := indent + m[1]
			mark := "• "
			if m[2][0] >= '0' && m[2][0] <= '9' {
				mark = m[2] + " "
			}
			out = append(out, wrapIndent(inline(m[3]), width, lead+sAccent.Render(mark), lead+strings.Repeat(" ", lipgloss.Width(mark)))...)
		default:
			out = append(out, wrapIndent(inline(strings.TrimSpace(l)), width, indent, indent)...)
		}
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

var sAccent = lipgloss.NewStyle().Foreground(cAccent)

// sLink marks text that opens something when tapped.
var sLink = lipgloss.NewStyle().Foreground(cAccent).Underline(true)

// link marks a detail line that opens a ticket when tapped.
type link struct {
	line int
	id   string
}

// detailLines renders a ticket: identity and state, relations (tappable), the last handoff,
// acceptance criteria, description, and the log newest first.
func (m *model) detailLines(t *ticket.Ticket) ([]string, []link) {
	l := &detailBuf{w: m.w}
	log := m.d.sn.Logs[t.ID]
	m.detailIdentity(l, t)
	m.detailRelations(l, t)
	m.detailHandoff(l, log) // the current working state: before the long texts
	detailTexts(l, t)
	m.detailLog(l, log)
	return l.out, l.links
}

// detailBuf collects the lines of the detail view and the ticket each tappable line opens.
type detailBuf struct {
	w     int
	out   []string
	links []link
}

func (l *detailBuf) add(ls ...string) { l.out = append(l.out, ls...) }

// blank separates sections: one empty line, none at the top.
func (l *detailBuf) blank() {
	if len(l.out) > 0 && l.out[len(l.out)-1] != "" {
		l.add("")
	}
}

// detailIdentity is the id, status, priority, type and scope, the title, labels, people and dates.
func (m *model) detailIdentity(l *detailBuf, t *ticket.Ticket) {
	w := l.w
	scope := ""
	if t.Scope != "" {
		scope = "  " + sScope.Faint(false).Render("◇"+t.Scope)
	}
	l.add(trunc(idBadge(t.ID)+"  "+badge(t.Status)+"  "+prio(t)+sDim.Render(" · "+t.Type)+scope, w))
	l.add(wrapIndent(sBold.Render(t.Title), w, "", "")...)
	if len(t.Labels) > 0 {
		var ls []string
		for _, l := range t.Labels {
			ls = append(ls, sLabel.Render("#"+l))
		}
		l.add(wrapIndent(strings.Join(ls, " "), w, "", "")...)
	}
	var who []string
	if t.Assignee != "" {
		who = append(who, sDim.Render("@")+t.Assignee)
	}
	if t.Branch != "" {
		who = append(who, sDim.Render("⎇ ")+t.Branch)
	}
	if t.Reviewer != "" {
		who = append(who, sDim.Render("reviewer ")+t.Reviewer)
	}
	if len(who) > 0 {
		l.add(wrapIndent(strings.Join(who, sDim.Render(" · ")), w, "", "")...)
	}
	when := fmt.Sprintf("created %s · updated %s ago", t.Created.Local().Format(time.DateOnly), ticket.Age(m.d.now.Sub(m.d.last[t.ID])))
	if !t.ClosedAt.IsZero() {
		when += " · closed " + t.ClosedAt.Local().Format(time.DateOnly)
	}
	l.add(trunc(sDim.Render(when), w))
}

// detailRelations lists parent, dependencies both ways and children; each line opens the
// ticket it names.
func (m *model) detailRelations(l *detailBuf, t *ticket.Ticket) {
	w, a := l.w, m.d.a
	rel := func(label string, id string) {
		r := a.ByID[id]
		text := sDim.Render(label) + " "
		if r == nil {
			l.add(trunc(text+sBad.Render(id+" (missing)"), w))
			return
		}
		l.links = append(l.links, link{len(l.out), id})
		title := r.Title
		if m.d.foreign(r) {
			title = m.d.tag(r) + " " + sDim.Render(r.Title)
		}
		l.add(trunc(text+statusMark(r.Status)+" "+sBold.Render(id)+" "+title, w))
	}
	children := a.Children(t.ID)
	dependents := a.Dependents(t.ID)
	if t.Parent != "" || len(t.Deps) > 0 || len(dependents) > 0 || len(children) > 0 {
		l.blank()
		l.add(section("Relations · tap to open", w))
		if t.Parent != "" {
			rel("parent  ", t.Parent)
		}
		for _, d := range t.Deps {
			rel("waits on", d)
		}
		for _, d := range dependents {
			rel("blocks  ", d.ID)
		}
		if len(children) > 0 {
			closed := 0
			for _, c := range children {
				if c.Status == ticket.Closed {
					closed++
				}
			}
			l.add(sDim.Render(fmt.Sprintf("children %d/%d closed ", closed, len(children))) + progressBar(ticket.Percent(closed, len(children)), 10))
			slices.SortFunc(children, func(x, y *ticket.Ticket) int {
				if (x.Status == ticket.Closed) != (y.Status == ticket.Closed) {
					if x.Status == ticket.Closed {
						return 1
					}
					return -1
				}
				return ticket.ByPriority(x, y)
			})
			for i, c := range children {
				if i == 12 {
					l.add(sDim.Render(fmt.Sprintf("         … +%d more", len(children)-i)))
					break
				}
				rel("  child ", c.ID)
			}
		}
	}
}

// detailHandoff is the last handoff of log.
func (m *model) detailHandoff(l *detailBuf, log []ticket.Entry) {
	w := l.w
	if h := render.LastHandoff(log); h != nil {
		l.blank()
		l.add(section(fmt.Sprintf("Handoff · %s · %s ago", h.Actor, ticket.Age(m.d.now.Sub(h.TS))), w))
		marks := []string{sOK.Render("✓ "), sWarn.Render("○ "), sReview.Render("◆ "), sBad.Render("? ")} // in the order of Sections
		for i, sec := range h.Handoff.Sections() {
			for _, it := range sec.Items {
				l.add(wrapIndent(inline(strings.Join(strings.Fields(it), " ")), w, marks[i], "  ")...)
			}
		}
	}
}

// detailTexts are the acceptance criteria and the description.
func detailTexts(l *detailBuf, t *ticket.Ticket) {
	w := l.w
	if t.Acceptance != "" {
		l.blank()
		l.add(section("Acceptance criteria", w))
		l.add(markdown(t.Acceptance, w, "")...)
	}
	if t.Description != "" {
		l.blank()
		l.add(section("Description", w))
		l.add(markdown(t.Description, w, "")...)
	}
}

// detailLog is the log, newest first, at most 30 entries.
func (m *model) detailLog(l *detailBuf, log []ticket.Entry) {
	w := l.w
	if len(log) > 0 {
		l.blank()
		shown := min(len(log), 30)
		l.add(section(fmt.Sprintf("Log · newest first · %d of %d", shown, len(log)), w))
		for i := len(log) - 1; i >= len(log)-shown; i-- {
			e := log[i]
			r := m.d.activityRow(e)
			head := sDim.Render(fmt.Sprintf("%s ago", ticket.Age(m.d.now.Sub(e.TS)))) + " " + r.suffix
			l.add(trunc(head, w))
			switch {
			case e.To != "":
				l.add(wrapIndent(sWarn.Render(fmt.Sprintf("%s → %s", e.From, e.To))+" "+inline(strings.Join(strings.Fields(e.Msg), " ")), w, "  ", "  ")...)
			case e.Kind == ticket.KindHandoff:
				l.add("  " + sDim.Render(render.EntryMsg(e)))
			case e.Msg != "":
				l.add(markdown(e.Msg, w, "  ")...)
			}
		}
	}
}

// detailView shows the open ticket with a footer of buttons.
func (m *model) detailView() string {
	t := m.d.a.ByID[m.detail]
	if t == nil {
		m.detail = ""
		return "ticket disappeared"
	}
	lines, links := m.detailLines(t)
	view := max(m.h-1, 1)
	m.detailOff = max(0, min(m.detailOff, len(lines)-view))
	end := min(len(lines), m.detailOff+view)
	m.links = nil
	for _, l := range links {
		if l.line >= m.detailOff && l.line < end {
			m.links = append(m.links, link{line: l.line - m.detailOff, id: l.id})
		}
	}
	back := "◀ back"
	if len(m.stack) > 0 {
		back = "◀ " + m.stack[len(m.stack)-1].id
	}
	labels, keys := m.actionButtons(t)
	keys = append([]tea.KeyMsg{{Type: tea.KeyEsc}, {Type: tea.KeyPgUp}, {Type: tea.KeyPgDown}}, keys...)
	foot := m.buttonBar(view, append([]string{back, "▲", "▼"}, labels...), keys,
		m.tail(fmt.Sprintf("%d-%d/%d", m.detailOff+1, end, len(lines))))
	if m.ask != nil {
		foot = trunc(m.askLine(), m.w)
	}
	return strings.Join(lines[m.detailOff:end], "\n") + strings.Repeat("\n", view-(end-m.detailOff)) + "\n" + foot
}
