package export

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"gtix.dev/internal/ticket"
)

// mdEscaper escapes the characters that would turn a one-line field (a title, a label, a
// name) into markup: emphasis, links, headings, tables and inline HTML.
var mdEscaper = strings.NewReplacer(`\`, `\\`, "`", "\\`", `*`, `\*`, `_`, `\_`, `[`, `\[`, `]`, `\]`,
	`<`, `&lt;`, `>`, `&gt;`, `#`, `\#`, `|`, `\|`)

func md(s string) string { return mdEscaper.Replace(strings.Join(strings.Fields(s), " ")) }

// quote renders free text (a description, acceptance criteria) as a blockquote: it is
// markdown already, and quoted its headings cannot break the outline of the document.
func quote(s string) string {
	var b strings.Builder
	for l := range strings.SplitSeq(strings.TrimRight(s, "\n"), "\n") {
		if l = strings.TrimRight(l, " \t"); l == "" {
			b.WriteString(">\n")
		} else {
			b.WriteString("> " + l + "\n")
		}
	}
	return b.String()
}

// viewName says which tickets the export holds, for the documents' subtitle.
func viewName(a *ticket.Analysis) string {
	if a.View.Active() {
		return "scope " + ticket.ScopeTitle(a.View.Scope)
	}
	return "all scopes"
}

// Markdown writes one document: a summary of the counts, then the tickets by section (in
// progress, in review, open, blocked, closed) with their fields, description and acceptance
// criteria.
func Markdown(w io.Writer, d Data) error {
	a := d.analysis()
	gs := groups(&d)
	var b bytes.Buffer
	title := "Tickets"
	if d.Project != "" {
		title = md(d.Project) + " tickets"
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "Generated %s by gtix, %s, %d ticket(s) listed.\n\n", d.Generated.Format(ticket.TimeLayout+" MST"), viewName(a), len(d.Tickets))

	b.WriteString("## Summary\n\n| Status | Tickets |\n|---|---:|\n")
	for _, g := range gs {
		fmt.Fprintf(&b, "| %s | %d |\n", g.Title, g.Count)
	}
	fmt.Fprintf(&b, "| **Total** | **%d** |\n\n", total(gs))

	for _, g := range gs {
		fmt.Fprintf(&b, "## %s (%d)\n\n", g.Title, g.Count)
		if n := g.Unlisted(); n > 0 {
			fmt.Fprintf(&b, "_%d not listed in this export (-c lists closed tickets)._\n\n", n)
		}
		if g.Count == 0 {
			b.WriteString("_None._\n\n")
			continue
		}
		for _, t := range g.Tickets {
			mdTicket(&b, a, t)
		}
	}
	_, err := w.Write(b.Bytes())
	return err
}

func mdTicket(b *bytes.Buffer, a *ticket.Analysis, t *ticket.Ticket) {
	fmt.Fprintf(b, "### %s: %s\n\n", t.ID, md(t.Title))
	fields := []string{"**" + t.PriorityLabel() + "**", md(string(t.Type))}
	if t.Status == ticket.Open && isReady(a, t) {
		fields = append(fields, "ready")
	}
	if t.Assignee != "" {
		fields = append(fields, "@"+md(t.Assignee))
	}
	if t.Reviewer != "" {
		fields = append(fields, "reviewer @"+md(t.Reviewer))
	}
	if len(t.Labels) > 0 {
		ls := make([]string, len(t.Labels))
		for i, l := range t.Labels {
			ls[i] = "`" + strings.ReplaceAll(l, "`", "'") + "`"
		}
		fields = append(fields, strings.Join(ls, " "))
	}
	if t.Scope != "" {
		fields = append(fields, "scope "+md(t.Scope))
	}
	if t.Parent != "" {
		fields = append(fields, "parent "+t.Parent)
	}
	b.WriteString(strings.Join(fields, " · ") + "\n\n")
	if ws := a.UnresolvedDeps(t); len(ws) > 0 {
		ids := make([]string, len(ws))
		for i, d := range ws {
			ids[i] = fmt.Sprintf("%s (%s)", d.ID, d.Status)
		}
		b.WriteString("Waits on: " + strings.Join(ids, ", ") + "\n\n")
	}
	if t.Description != "" {
		b.WriteString(quote(t.Description) + "\n")
	}
	if t.Acceptance != "" {
		b.WriteString("**Acceptance criteria**\n\n" + quote(t.Acceptance) + "\n")
	}
}
