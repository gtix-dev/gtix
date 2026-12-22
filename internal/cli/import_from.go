package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// importFormats are the formats `gtix import --from` reads. Each one only reads a file: the
// importers never fetch anything, so the network and its credentials stay with the tool that
// made the file (gh for GitHub).
var importFormats = []string{"gtix", "github"}

// decodeImport turns an import file of the given format into the tickets importCmd checks and
// writes. The store is only read, for the id prefix of GitHub issues.
func decodeImport(from string, data []byte, s *store.Store) ([]ImportTicket, error) {
	switch from {
	case "gtix", "":
		var in []ImportTicket
		if err := json.Unmarshal(data, &in); err != nil {
			return nil, err
		}
		// a ticket that leaves priority out gets the usual P2, not the zero value P0
		var raw []map[string]json.RawMessage
		if err := json.Unmarshal(data, &raw); err == nil && len(raw) == len(in) {
			for i, r := range raw {
				if _, ok := r["priority"]; !ok {
					in[i].Priority = 2
				}
			}
		}
		return in, nil
	case "github":
		prefix, err := idPrefix(s)
		if err != nil {
			return nil, err
		}
		known, err := importedIssues(s)
		if err != nil {
			return nil, err
		}
		return fromGitHub(data, prefix, known)
	}
	return nil, fmt.Errorf("unknown import format %q (want one of %s)", from, strings.Join(importFormats, ", "))
}

// idPrefix is the prefix new ids of the store get (GTIX_PREFIX, or what most tickets have).
// Imported GitHub ids do not change it: their last part is not hex, so the store does not
// count them as a format.
func idPrefix(s *store.Store) (string, error) {
	id, err := s.NewID()
	if err != nil {
		return "", err
	}
	return id[:strings.LastIndexByte(id, '-')], nil
}

// importedIssues maps the URL of each issue imported before to its ticket, from the link
// entry the import wrote, so a re-import finds an issue under the id it got then, also when
// the prefix has changed since or the ticket was renamed.
func importedIssues(s *store.Store) (map[string]string, error) {
	sn, err := (&store.Loader{S: s}).Load()
	if err != nil {
		return nil, err
	}
	known := map[string]string{}
	for id, log := range sn.Logs {
		for _, e := range log {
			if e.Kind == ticket.KindLink && ghIssueURL.MatchString(e.Msg) {
				known[e.Msg] = id
			}
		}
	}
	return known, nil
}

var ghIssueURL = regexp.MustCompile(`^https://[^/]+/[^/]+/[^/]+/issues/\d+$`)

// ghIssue is one issue as `gh issue list/view --json` prints it. Fields gh adds beyond these
// are ignored; the ones that may be null are pointers.
type ghIssue struct {
	Number    int        `json:"number"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	State     string     `json:"state"`
	URL       string     `json:"url"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
	ClosedAt  *time.Time `json:"closedAt"`
	Author    *ghUser    `json:"author"`
	Assignees []ghUser   `json:"assignees"`
	Labels    []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Milestone *struct {
		Title string `json:"title"`
	} `json:"milestone"`
	Comments []struct {
		Author    *ghUser   `json:"author"`
		Body      string    `json:"body"`
		CreatedAt time.Time `json:"createdAt"`
	} `json:"comments"`
}

type ghUser struct {
	Login string `json:"login"`
}

// login is the user's login; GitHub shows deleted accounts as ghost, and gh leaves them out.
func (u *ghUser) login() string {
	if u == nil || u.Login == "" {
		return "ghost"
	}
	return u.Login
}

// GitHubID is the id an issue gets when it is imported the first time. Its last part is not
// hex, so the store does not take it for the format of new ids.
func GitHubID(prefix string, number int) string {
	return fmt.Sprintf("%s-gh%d", prefix, number)
}

// fromGitHub converts the output of `gh issue list --json ...` (an array) or of
// `gh issue view --json ...` (one object). known maps the URLs of issues imported before to
// their tickets (importedIssues).
func fromGitHub(data []byte, prefix string, known map[string]string) ([]ImportTicket, error) {
	urlOf := map[string]string{}
	for url, id := range known {
		urlOf[id] = url
	}
	var issues []ghIssue
	trimmed := bytes.TrimSpace(data)
	if bytes.HasPrefix(trimmed, []byte("{")) {
		var one ghIssue
		if err := json.Unmarshal(trimmed, &one); err != nil {
			return nil, err
		}
		issues = []ghIssue{one}
	} else if err := json.Unmarshal(trimmed, &issues); err != nil {
		return nil, err
	}
	out := make([]ImportTicket, 0, len(issues))
	for i, is := range issues {
		if is.Number <= 0 {
			return nil, fmt.Errorf("issue %d has no number: is the file the output of gh issue list --json number,...?", i+1)
		}
		id := GitHubID(prefix, is.Number)
		if prev, ok := known[is.URL]; ok && is.URL != "" {
			id = prev
		} else if other, ok := urlOf[id]; ok && other != is.URL {
			// same number in another repository: --skip-existing must not take one for the other
			return nil, fmt.Errorf("issue #%d: %s is %s already: set GTIX_PREFIX to import the issues of another repository under other ids", is.Number, id, other)
		}
		it, err := ghTicket(is, id)
		if err != nil {
			return nil, fmt.Errorf("issue #%d: %w", is.Number, err)
		}
		out = append(out, it)
	}
	return out, nil
}

func ghTicket(is ghIssue, id string) (ImportTicket, error) {
	t := ticket.Ticket{
		ID:          id,
		Title:       strings.TrimSpace(is.Title),
		Type:        ticket.TypeTask,
		Priority:    2, // as create gives it; labels may change it below
		Created:     is.CreatedAt,
		Updated:     is.UpdatedAt,
		Description: lf(is.Body),
	}
	switch strings.ToUpper(is.State) {
	case "OPEN":
		t.Status = ticket.Open
	case "CLOSED":
		t.Status = ticket.Closed
		if is.ClosedAt != nil && !is.ClosedAt.IsZero() {
			t.ClosedAt = *is.ClosedAt
		} else {
			t.ClosedAt = is.UpdatedAt
		}
	default:
		return ImportTicket{}, fmt.Errorf("unknown state %q (want OPEN or CLOSED)", is.State)
	}
	typed, prioritized := false, false
	for _, l := range is.Labels {
		name := strings.TrimSpace(l.Name)
		if name == "" {
			continue
		}
		// the first label that names a type sets it, and the highest priority label wins;
		// labels used that way are not kept, the fields say it
		if typ, ok := labelType(name); ok && !typed {
			t.Type, typed = typ, true
			continue
		}
		if p, ok := labelPriority(name); ok {
			if !prioritized || p < t.Priority {
				t.Priority = p
			}
			prioritized = true
			continue
		}
		if name := labelName(name); name != "" && !slices.Contains(t.Labels, name) && keepLabel(is.Number, name) {
			t.Labels = append(t.Labels, name)
		}
	}
	// the milestone becomes a label; one named like m1 or v2-m3 ranks the work in ready and
	// next by its number
	if m := is.Milestone; m != nil {
		if name := labelName(m.Title); name != "" && !slices.Contains(t.Labels, name) && keepLabel(is.Number, name) {
			t.Labels = append(t.Labels, name)
		}
	}
	if len(is.Assignees) > 0 {
		t.Assignee = is.Assignees[0].login()
	}
	if t.Created.IsZero() {
		return ImportTicket{}, errors.New("no createdAt")
	}
	if t.Updated.IsZero() {
		t.Updated = t.Created
	}
	log := []ticket.Entry{{TS: t.Created, Actor: is.Author.login(), Kind: ticket.KindCreate, Msg: t.Title}}
	if is.URL != "" {
		log = append(log, ticket.Entry{TS: t.Created, Actor: is.Author.login(), Kind: ticket.KindLink, Msg: is.URL})
	}
	for _, c := range is.Comments {
		log = append(log, ticket.Entry{TS: c.CreatedAt, Actor: c.Author.login(), Kind: "comment", Msg: lf(c.Body)})
	}
	if t.Status == ticket.Closed {
		log = append(log, ticket.Entry{TS: t.ClosedAt, Actor: "github", Kind: ticket.KindStatus, From: ticket.Open, To: ticket.Closed})
	}
	slices.SortStableFunc(log, func(a, b ticket.Entry) int { return a.TS.Compare(b.TS) })
	return ImportTicket{Ticket: t, Log: log}, nil
}

// keepLabel says whether a GitHub label (as labelName made it) can be a gtix label; one that
// cannot (too long, control characters) is left out with a note, not the whole import.
func keepLabel(issue int, name string) bool {
	if err := ticket.ValidateLabel(name); err != nil {
		fmt.Fprintf(os.Stderr, "gtix: note: issue #%d: label left out: %v\n", issue, err)
		return false
	}
	return true
}

// labelName makes a GitHub label or milestone title one gtix label: spaces, commas and
// semicolons become dashes, since the commands take labels as comma separated words (good
// first issue becomes good-first-issue).
func labelName(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || unicode.IsSpace(r)
	}), "-")
}

// lf turns Windows line ends, which GitHub keeps in text typed in a browser, into newlines:
// cleaning would make each carriage return a space.
func lf(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

// labelType is the ticket type a label names: bug, type: feature, kind/chore, enhancement.
func labelType(name string) (ticket.Type, bool) {
	l := strings.ToLower(stripLabelKey(name, "type", "kind"))
	switch l {
	case "bug", "defect":
		return ticket.TypeBug, true
	case "feature", "enhancement", "feature request":
		return ticket.TypeFeature, true
	case "epic":
		return ticket.TypeEpic, true
	case "chore", "maintenance":
		return ticket.TypeChore, true
	case "task":
		return ticket.TypeTask, true
	}
	return "", false
}

var prioLevel = regexp.MustCompile(`^(?i)p([0-4])$`)

// labelPriority is the priority a label names: P1, priority: high, priority/critical.
func labelPriority(name string) (int, bool) {
	if m := prioLevel.FindStringSubmatch(strings.TrimSpace(name)); m != nil {
		return int(m[1][0] - '0'), true
	}
	l := stripLabelKey(name, "priority", "prio")
	if l == name { // words alone (high, low) say too little without the priority key
		return 0, false
	}
	if m := prioLevel.FindStringSubmatch(l); m != nil {
		return int(m[1][0] - '0'), true
	}
	switch strings.ToLower(l) {
	case "critical", "urgent", "highest", "blocker":
		return 0, true
	case "high":
		return 1, true
	case "medium", "normal":
		return 2, true
	case "low":
		return 3, true
	case "lowest", "trivial":
		return 4, true
	}
	return 0, false
}

// stripLabelKey removes a leading key from a scoped label ("type: bug", "kind/bug",
// "priority-high"); a label without one of the keys comes back as it was.
func stripLabelKey(name string, keys ...string) string {
	for _, k := range keys {
		if len(name) <= len(k) || !strings.EqualFold(name[:len(k)], k) || !strings.ContainsRune(":/-_ ", rune(name[len(k)])) {
			continue
		}
		return strings.TrimSpace(strings.TrimLeft(name[len(k):], ":/-_ "))
	}
	return name
}
