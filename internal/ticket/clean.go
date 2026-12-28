package ticket

import "strings"

// Clean removes control characters (C0, DEL, C1), so text from ticket files, logs and imports
// cannot drive the terminal: escape sequences could recolor, rewrite or clear the screen, set
// the window title or write the clipboard. Multiline text keeps its newlines and tabs.
func Clean(s string, multiline bool) string {
	if strings.IndexFunc(s, func(r rune) bool { return isControl(r, multiline) }) < 0 {
		return s
	}
	return strings.Map(func(r rune) rune {
		switch {
		case !isControl(r, multiline):
			return r
		case r == '\t' || r == '\n' || r == '\r':
			return ' '
		}
		return -1
	}, s)
}

func isControl(r rune, multiline bool) bool {
	if multiline && (r == '\n' || r == '\t') {
		return false
	}
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0)
}

func cleanAll(xs []string) {
	for i := range xs {
		xs[i] = Clean(xs[i], false)
	}
}

// Clean applies Clean to every text field of a ticket.
func (t *Ticket) Clean() {
	for _, f := range []*string{&t.ID, &t.Title, &t.Scope, &t.Parent, &t.Assignee, &t.Reviewer, &t.Branch, &t.Claim, &t.Origin} {
		*f = Clean(*f, false)
	}
	t.Type = Type(Clean(string(t.Type), false))
	t.Status = Status(Clean(string(t.Status), false))
	cleanAll(t.Labels)
	cleanAll(t.Deps)
	t.Acceptance = Clean(t.Acceptance, true)
	t.Description = Clean(t.Description, true)
}

// Clean applies Clean to every text field of a parsed log entry.
func (e *Entry) Clean() {
	for _, f := range []*string{&e.Ticket, &e.Actor, &e.Branch, &e.Commit} {
		*f = Clean(*f, false)
	}
	e.Kind = Kind(Clean(string(e.Kind), false))
	e.Msg = Clean(e.Msg, true)
	e.From, e.To = Status(Clean(string(e.From), false)), Status(Clean(string(e.To), false))
	if h := e.Handoff; h != nil {
		for _, sec := range h.Sections() {
			for i := range sec.Items {
				sec.Items[i] = Clean(sec.Items[i], true)
			}
		}
	}
}

// Shorten cuts s to at most n characters (runes), the last of them "…" when it cut.
func Shorten(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
