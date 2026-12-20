package monitor

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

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
	return sBlack.Background(bg).Render(" " + strings.ToUpper(strings.ReplaceAll(string(st), "_", " ")) + " ")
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
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\t", "    "), "\n") {
		l := strings.TrimRight(raw, " ")
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			code = !code
			continue
		}
		switch {
		case code:
			for _, c := range strings.Split(ansi.Hardwrap(l, max(width-len(indent)-2, 8), true), "\n") {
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
	w := m.w
	a := m.d.a
	var out []string
	var links []link
	add := func(ls ...string) { out = append(out, ls...) }
	blank := func() {
		if len(out) > 0 && out[len(out)-1] != "" {
			add("")
		}
	}

	// Identity and state.
	scope := ""
	if t.Scope != "" {
		scope = "  " + sScope.Faint(false).Render("◇"+t.Scope)
	}
	add(ansi.Truncate(idBadge(t.ID)+"  "+badge(t.Status)+"  "+prio(t)+sDim.Render(" · "+t.Type)+scope, w, "…"))
	add(wrapIndent(sBold.Render(t.Title), w, "", "")...)
	if len(t.Labels) > 0 {
		var ls []string
		for _, l := range t.Labels {
			ls = append(ls, sLabel.Render("#"+l))
		}
		add(wrapIndent(strings.Join(ls, " "), w, "", "")...)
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
		add(wrapIndent(strings.Join(who, sDim.Render(" · ")), w, "", "")...)
	}
	when := fmt.Sprintf("created %s · updated %s ago", t.Created.Local().Format("2006-01-02"), ticket.Age(m.d.now.Sub(m.d.last[t.ID])))
	if !t.ClosedAt.IsZero() {
		when += " · closed " + t.ClosedAt.Local().Format("2006-01-02")
	}
	add(ansi.Truncate(sDim.Render(when), w, "…"))

	// Relations: each line opens the ticket it names.
	rel := func(label string, id string) {
		r := a.ByID[id]
		text := sDim.Render(label) + " "
		if r == nil {
			add(ansi.Truncate(text+sBad.Render(id+" (missing)"), w, "…"))
			return
		}
		links = append(links, link{len(out), id})
		title := r.Title
		if m.d.foreign(r) {
			title = m.d.tag(r) + " " + sDim.Render(r.Title)
		}
		add(ansi.Truncate(text+statusMark(r.Status)+" "+sBold.Render(id)+" "+title, w, "…"))
	}
	var children []*ticket.Ticket
	for _, c := range a.ByID {
		if c.Parent == t.ID {
			children = append(children, c)
		}
	}
	dependents := a.Dependents(t.ID)
	if t.Parent != "" || len(t.Deps) > 0 || len(dependents) > 0 || len(children) > 0 {
		blank()
		add(section("Relations · tap to open", w))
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
			add(sDim.Render(fmt.Sprintf("children %d/%d closed ", closed, len(children))) + progressBar(closed*100/len(children), 10))
			slices.SortFunc(children, func(x, y *ticket.Ticket) int {
				if (x.Status == ticket.Closed) != (y.Status == ticket.Closed) {
					if x.Status == ticket.Closed {
						return 1
					}
					return -1
				}
				// a total order: map iteration is random, ties must not reshuffle per refresh
				return cmp.Or(cmp.Compare(x.Priority, y.Priority), x.Created.Compare(y.Created), cmp.Compare(x.ID, y.ID))
			})
			for i, c := range children {
				if i == 12 {
					add(sDim.Render(fmt.Sprintf("         … +%d more", len(children)-i)))
					break
				}
				rel("  child ", c.ID)
			}
		}
	}

	// The last handoff is the current working state, so it comes before the long texts.
	log := m.d.sn.Logs[t.ID]
	if h := render.LastHandoff(log); h != nil {
		blank()
		add(section(fmt.Sprintf("Handoff · %s · %s ago", h.Actor, ticket.Age(m.d.now.Sub(h.TS))), w))
		for _, g := range []struct {
			mark  string
			items []string
		}{{sOK.Render("✓ "), h.Handoff.Done}, {sWarn.Render("○ "), h.Handoff.Remaining}, {sReview.Render("◆ "), h.Handoff.Decisions}, {sBad.Render("? "), h.Handoff.Uncertain}} {
			for _, it := range g.items {
				add(wrapIndent(inline(strings.Join(strings.Fields(it), " ")), w, g.mark, "  ")...)
			}
		}
	}
	if t.Acceptance != "" {
		blank()
		add(section("Acceptance criteria", w))
		add(markdown(t.Acceptance, w, "")...)
	}
	if t.Description != "" {
		blank()
		add(section("Description", w))
		add(markdown(t.Description, w, "")...)
	}

	if len(log) > 0 {
		blank()
		shown := min(len(log), 30)
		add(section(fmt.Sprintf("Log · newest first · %d of %d", shown, len(log)), w))
		for i := len(log) - 1; i >= len(log)-shown; i-- {
			e := log[i]
			r := m.d.activityRow(e)
			head := sDim.Render(fmt.Sprintf("%s ago", ticket.Age(m.d.now.Sub(e.TS)))) + " " + r.suffix
			add(ansi.Truncate(head, w, "…"))
			switch {
			case e.To != "":
				add(wrapIndent(sWarn.Render(fmt.Sprintf("%s → %s", e.From, e.To))+" "+inline(strings.Join(strings.Fields(e.Msg), " ")), w, "  ", "  ")...)
			case e.Kind == ticket.KindHandoff:
				add("  " + sDim.Render(render.EntryMsg(e)))
			case e.Msg != "":
				add(markdown(e.Msg, w, "  ")...)
			}
		}
	}
	return out, links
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
	foot := m.buttonBar(view, append([]string{back, "▲", "▼"}, labels...), append([]tea.KeyMsg{{Type: tea.KeyEsc}, {Type: tea.KeyPgUp}, {Type: tea.KeyPgDown}}, keys...),
		m.tail(fmt.Sprintf("%d-%d/%d", m.detailOff+1, end, len(lines))))
	if m.ask != nil {
		foot = ansi.Truncate(m.askLine(), m.w, "…")
	}
	return strings.Join(lines[m.detailOff:end], "\n") + strings.Repeat("\n", view-(end-m.detailOff)) + "\n" + foot
}
