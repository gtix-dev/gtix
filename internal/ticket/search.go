package ticket

import (
	"cmp"
	"slices"
	"strings"
)

// Match reports whether a ticket matches every word of a filter: @person (assignee),
// #label, type:x, p0..p4, or text in its id, title, labels, assignee, branch or type.
func Match(t *Ticket, filter string) bool {
	hay := strings.ToLower(t.ID + " " + t.Title + " " + strings.Join(t.Labels, " ") + " " + t.Assignee + " " + t.Branch + " " + t.Type)
	for w := range strings.FieldsSeq(strings.ToLower(filter)) {
		if ok, special := matchSpecial(t, w); special {
			if !ok {
				return false
			}
		} else if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

// matchSpecial handles the words that select a field; special is false for plain text.
func matchSpecial(t *Ticket, w string) (ok, special bool) {
	switch {
	case strings.HasPrefix(w, "@") && len(w) > 1:
		return strings.ToLower(t.Assignee) == w[1:], true
	case strings.HasPrefix(w, "#") && len(w) > 1:
		return slices.ContainsFunc(t.Labels, func(l string) bool { return strings.ToLower(l) == w[1:] }), true
	case strings.HasPrefix(w, "type:"):
		return strings.ToLower(t.Type) == w[5:], true
	case len(w) == 2 && w[0] == 'p' && w[1] >= '0' && w[1] <= '4':
		return t.Priority == int(w[1]-'0'), true
	}
	return false, false
}

// A Hit is a ticket found by Search, with where its text matched.
type Hit struct {
	T     *Ticket  `json:"-"`
	Score int      `json:"score"`
	Where []string `json:"where"` // id, title, label, description, acceptance, log
}

// Search finds the tickets of any status that match every word of q, like Match, but also
// in their description, acceptance criteria and log; the best first: matches in the id and
// title before those in the text, then work in progress, review, open, closed.
func Search(ts []*Ticket, logs map[string][]Entry, q string) []Hit {
	words := strings.Fields(strings.ToLower(q))
	var hits []Hit
	for _, t := range ts {
		var logText strings.Builder
		for _, e := range logs[t.ID] {
			if e.Kind == KindCreate { // repeats the title
				continue
			}
			logText.WriteString(strings.ToLower(e.Msg) + "\n")
			if h := e.Handoff; h != nil {
				for _, l := range [][]string{h.Done, h.Remaining, h.Decisions, h.Uncertain} {
					logText.WriteString(strings.ToLower(strings.Join(l, "\n")) + "\n")
				}
			}
		}
		fields := []struct {
			name, text string
			weight     int
		}{
			{"id", strings.ToLower(t.ID), 100},
			{"title", strings.ToLower(t.Title), 10},
			{"label", strings.ToLower(strings.Join(t.Labels, " ")), 8},
			{"assignee", strings.ToLower(t.Assignee + " " + t.Branch + " " + t.Type), 4},
			{"description", strings.ToLower(t.Description), 3},
			{"acceptance", strings.ToLower(t.Acceptance), 2},
			{"log", logText.String(), 1},
		}
		h, ok := Hit{T: t}, len(words) > 0
		for _, w := range words {
			if m, special := matchSpecial(t, w); special {
				ok = ok && m
				continue
			}
			found := false
			for _, f := range fields {
				if strings.Contains(f.text, w) {
					found = true
					h.Score += f.weight
					if !slices.Contains(h.Where, f.name) {
						h.Where = append(h.Where, f.name)
					}
				}
			}
			ok = ok && found
		}
		if ok {
			hits = append(hits, h)
		}
	}
	rank := map[Status]int{InProgress: 0, InReview: 1, Open: 2, Closed: 3}
	slices.SortFunc(hits, func(x, y Hit) int {
		return cmp.Or(cmp.Compare(y.Score, x.Score), cmp.Compare(rank[x.T.Status], rank[y.T.Status]),
			cmp.Compare(x.T.Priority, y.T.Priority), cmp.Compare(x.T.ID, y.T.ID))
	})
	return hits
}
