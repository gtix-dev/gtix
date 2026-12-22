// Package digest says what a sync brought in from the remote, so that people on other
// computers get a pull signal from git alone: no daemon, no service. The store compares the
// tickets where the local branch and the remote diverged with the fetched remote state, so
// local commits never show up as news; this package turns each difference into changes and
// prints them.
package digest

import (
	"fmt"
	"slices"
	"strings"

	"gtix.dev/internal/ticket"
)

// Kinds of Change.
const (
	ChangeNew        = "new"          // a ticket was created
	ChangeRemoved    = "removed"      // a ticket file went away (renamed to a new id)
	ChangeStatus     = "status"       // the status moved, Text says from where to where
	ChangeClosed     = "closed"       // closed without a review
	ChangeApproved   = "approved"     // a review approved it (and closed it)
	ChangeRejected   = "rejected"     // a review sent it back to its implementer
	ChangeAssignee   = "assignee"     // the assignee changed without a status change
	ChangeReviewer   = "reviewer"     // the reviewer was set or changed without a verdict
	ChangeHandoff    = "handoff"      // somebody recorded where they left the work
	ChangeBlocker    = "blocker"      // a log entry of kind blocker
	ChangeDecision   = "decision"     // a log entry of kind decision
	ChangeUnblocked  = "unblocked"    // every dependency of the ticket is closed now
	ChangeNeedReview = "needs_review" // someone else's work went to review: it needs a reviewer
)

// Change is one thing the remote side did to a ticket.
type Change struct {
	Ticket string `json:"ticket"`
	Title  string `json:"title"`
	Scope  string `json:"scope,omitempty"`
	Actor  string `json:"actor,omitempty"` // who did it, "" when nobody can tell
	Kind   string `json:"kind"`            // one of the Change* constants
	Text   string `json:"text"`            // a short sentence, without the id and title
	ForMe  bool   `json:"for_me"`          // it asks something of the user, see Ticket
}

// Line renders a change for a terminal: id, what happened, title.
func (c Change) Line() string {
	return c.Ticket + "  " + c.Text + "  · " + ticket.Shorten(c.Title, 48)
}

// InViewFirst puts the changes of tickets in the view before the others, keeping the order
// otherwise. Changes out of the view are kept: a scope narrows attention, not the news.
func InViewFirst(cs []Change, v ticket.View) []Change {
	out := slices.Clone(cs)
	if !v.Active() {
		return out
	}
	in := func(c Change) int {
		if v.Shows(&ticket.Ticket{Scope: c.Scope}) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(out, func(a, b Change) int { return in(a) - in(b) })
	return out
}

// Lines renders the digest under the summary line, at most max lines per group: what
// is for the user first, then the rest.
func Lines(forMe, others []Change, max int) []string {
	var out []string
	list := func(cs []Change) {
		for i, c := range cs {
			if i == max {
				out = append(out, fmt.Sprintf("  … %d more", len(cs)-max))
				break
			}
			out = append(out, "  "+c.Line())
		}
	}
	if len(forMe) > 0 {
		out = append(out, "for you:")
		list(forMe)
	}
	if len(others) > 0 {
		head := "also:"
		if len(forMe) == 0 {
			head = "changes:"
		}
		ids := map[string]bool{}
		for _, c := range others {
			ids[c.Ticket] = true
		}
		out = append(out, fmt.Sprintf("%s %d change(s) on %d ticket(s)", head, len(others), len(ids)))
		list(others)
	}
	return out
}

// ParseDiff reads a -U0 diff of tickets/: the ids of the tickets whose files changed,
// in order, and the log lines added to each. Logs are union-merged and kept sorted, so a
// line can move: a line both removed and added is not new.
func ParseDiff(out string) ([]string, map[string][]string) {
	var ids []string
	seen := map[string]bool{}
	plus, minus := map[string][]string{}, map[string]map[string]bool{}
	file := ""
	for l := range strings.SplitSeq(out, "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			f := strings.Fields(l)
			file = ""
			if len(f) == 4 {
				file = strings.TrimPrefix(f[3], "b/tickets/")
			}
			id := strings.TrimSuffix(strings.TrimSuffix(file, ".md"), ".jsonl")
			if id == file || ticket.ValidateID(id) != nil || strings.Contains(id, "/") {
				file = ""
				continue
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		case file == "" || !strings.HasSuffix(file, ".jsonl"):
		case strings.HasPrefix(l, "+++ "), strings.HasPrefix(l, "--- "):
		case strings.HasPrefix(l, "+"):
			plus[file] = append(plus[file], l[1:])
		case strings.HasPrefix(l, "-"):
			if minus[file] == nil {
				minus[file] = map[string]bool{}
			}
			minus[file][l[1:]] = true
		}
	}
	added := map[string][]string{}
	for file, lines := range plus {
		id := strings.TrimSuffix(file, ".jsonl")
		for _, l := range lines {
			if !minus[file][l] {
				added[id] = append(added[id], l)
			}
		}
	}
	return ids, added
}

// notable are the free-form log kinds worth a line in the digest.
var notable = map[ticket.Kind]string{ticket.KindBlocker: ChangeBlocker, ticket.KindDecision: ChangeDecision}

// Ticket turns what the remote did to one ticket into changes: old is the ticket where
// the branches diverged (nil if it is new), cur the fetched one (nil if it went away), added
// the log entries that came in. Log entries say what happened and who did it; the
// frontmatter diff only fills in what no entry explains (an edit of the assignee), so an
// approval is one change, not a review, a status, a reviewer and a closed_at.
//
// A change is for me when someone else made it on a ticket assigned to me (before or after),
// when a ticket I did not implement went to review without a reviewer other than me, or
// when I was made its reviewer.
func Ticket(old, cur *ticket.Ticket, added []ticket.Entry, me string) []Change {
	t := cur
	if t == nil {
		t = old
	}
	var out []Change
	mine := t.Assignee == me || (old != nil && old.Assignee == me)
	add := func(kind, actor, text string) *Change {
		out = append(out, Change{Ticket: t.ID, Title: t.Title, Scope: t.Scope, Actor: actor, Kind: kind, Text: text,
			ForMe: mine && actor != me})
		return &out[len(out)-1]
	}
	by := func(actor string) string {
		if actor == "" {
			return ""
		}
		return " by " + actor
	}
	if cur == nil {
		add(ChangeRemoved, "", "removed")
		return out
	}
	// the newest entry of a kind explains the frontmatter
	var statusEntry, verdict *ticket.Entry
	statusAt, verdictAt := -1, -1
	for i := range added {
		switch added[i].Kind {
		case ticket.KindReview:
			verdict, verdictAt = &added[i], i
		case ticket.KindStatus:
			statusEntry, statusAt = &added[i], i
		}
	}
	lastActor := ""
	if len(added) > 0 {
		lastActor = added[len(added)-1].Actor
	}
	if old == nil {
		actor := lastActor
		for _, e := range added {
			if e.Kind == ticket.KindCreate {
				actor = e.Actor
			}
		}
		text := "new " + string(cur.Type) + " " + cur.PriorityLabel() + by(actor)
		if cur.Assignee != "" && cur.Assignee != actor {
			text += ", for " + cur.Assignee
		}
		c := add(ChangeNew, actor, text)
		if cur.Status != ticket.Open {
			c.Text += ", " + cur.Status.Label()
		}
		if waitsForReviewer(cur, actor, me) {
			c.Kind, c.ForMe = ChangeNeedReview, true
			c.Text += ": needs a reviewer"
		}
	}
	// moved reports a status change from from to the current status
	moved := func(from ticket.Status) {
		actor, msg := lastActor, ""
		if statusEntry != nil {
			actor, msg = statusEntry.Actor, statusEntry.Msg
		}
		if cur.Status == ticket.Closed {
			add(ChangeClosed, actor, "closed"+by(actor)+withMsg(msg))
			return
		}
		text := string(from) + " → " + string(cur.Status) + by(actor)
		if old != nil && cur.Assignee != old.Assignee && cur.Assignee != "" && cur.Assignee != actor {
			text += ", for " + cur.Assignee
		}
		c := add(ChangeStatus, actor, text)
		if waitsForReviewer(cur, actor, me) {
			c.Kind, c.ForMe = ChangeNeedReview, true
			c.Text += ", needs a reviewer"
		}
	}
	statusMoved := old != nil && old.Status != cur.Status
	switch {
	case verdict != nil:
		if verdict.To == ticket.Closed {
			add(ChangeApproved, verdict.Actor, "approved"+by(verdict.Actor)+withMsg(verdict.Msg))
		} else {
			add(ChangeRejected, verdict.Actor, "rejected"+by(verdict.Actor)+withMsg(verdict.Msg))
		}
		// work went on after the verdict: back to review, reopened
		if statusAt > verdictAt && cur.Status != verdict.To {
			moved(verdict.To)
		}
	case statusMoved:
		moved(old.Status)
	}
	if old != nil && old.Assignee != cur.Assignee && !statusMoved && verdict == nil {
		text := "assigned to " + cur.Assignee
		if cur.Assignee == "" {
			text = "unassigned from " + old.Assignee
		}
		add(ChangeAssignee, lastActor, text+by(lastActor))
	}
	if old != nil && old.Reviewer != cur.Reviewer && cur.Reviewer != "" && verdict == nil {
		c := add(ChangeReviewer, lastActor, "reviewer "+cur.Reviewer+by(lastActor))
		c.ForMe = c.ForMe || (cur.Reviewer == me && lastActor != me && cur.Status != ticket.Closed)
	}
	for _, e := range added {
		switch {
		case e.Kind == ticket.KindHandoff:
			text := "handoff" + by(e.Actor)
			if h := e.Handoff; h != nil && len(h.Remaining) > 0 {
				text += ", next: " + h.Remaining[0]
			} else if e.Msg != "" {
				text += ": " + e.Msg
			}
			add(ChangeHandoff, e.Actor, short(text))
		case notable[e.Kind] != "":
			add(notable[e.Kind], e.Actor, short(string(e.Kind)+by(e.Actor)+": "+e.Msg))
		}
	}
	return out
}

// waitsForReviewer tells work that went to review and that I may review: I did not
// implement it, did not send it, and nobody else is its reviewer yet.
func waitsForReviewer(cur *ticket.Ticket, actor, me string) bool {
	return cur.Status == ticket.InReview && cur.Assignee != me && actor != me && (cur.Reviewer == "" || cur.Reviewer == me)
}

func withMsg(msg string) string {
	if msg = strings.TrimSpace(msg); msg == "" {
		return ""
	}
	return short(": " + msg)
}

// short keeps a digest line on one line and within reason.
func short(s string) string {
	return ticket.Shorten(strings.Join(strings.Fields(s), " "), 100)
}
