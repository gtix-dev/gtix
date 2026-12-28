// Package ticket defines the gtix ticket model, its on-disk format and its log entries.
//
// A ticket is a markdown file: YAML frontmatter holds every structured field, the body is
// the free-form description and is stored verbatim. Each ticket has a sibling JSONL log that
// is append-only, so concurrent appends from different clones merge with git's union driver.
package ticket

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Status is the lifecycle state of a ticket.
type Status string

const (
	Open       Status = "open"
	InProgress Status = "in_progress"
	InReview   Status = "in_review"
	Closed     Status = "closed"
)

// Label is the status as people read it: "in review" for in_review.
func (s Status) Label() string { return strings.ReplaceAll(string(s), "_", " ") }

// Statuses lists every status in lifecycle order.
var Statuses = []Status{Open, InProgress, InReview, Closed}

// WorkRank orders statuses by how much they want attention: in progress, in review, open,
// closed (an unknown status ranks with in progress).
func (s Status) WorkRank() int {
	switch s {
	case InReview:
		return 1
	case Open:
		return 2
	case Closed:
		return 3
	}
	return 0
}

// ByNewestClosed orders tickets by when they were closed, the newest first, then by id.
func ByNewestClosed(x, y *Ticket) int {
	return cmp.Or(y.ClosedAt.Compare(x.ClosedAt), cmp.Compare(x.ID, y.ID))
}

// ParseStatus validates a status name.
func ParseStatus(s string) (Status, error) {
	st := Status(s)
	if slices.Contains(Statuses, st) {
		return st, nil
	}
	return "", fmt.Errorf("invalid status %q (want one of open, in_progress, in_review, closed)", s)
}

// TimeLayout is how gtix prints a moment for people: date and minute.
const TimeLayout = "2006-01-02 15:04"

// Type is what kind of work a ticket is: task, bug, feature, epic or chore.
type Type string

// Ticket types.
const (
	TypeTask    Type = "task"
	TypeBug     Type = "bug"
	TypeFeature Type = "feature"
	TypeEpic    Type = "epic"
	TypeChore   Type = "chore"
)

var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidateID rejects ids that are not safe as file names: letters, digits, dot, dash and
// underscore, not starting with a dot, dash or underscore.
func ValidateID(id string) error {
	if !validID.MatchString(id) {
		return fmt.Errorf("invalid ticket id %q", id)
	}
	return nil
}

// Types lists the accepted ticket types.
var Types = []Type{TypeTask, TypeBug, TypeFeature, TypeEpic, TypeChore}

// ValidateType checks a ticket type.
func ValidateType(t Type) error {
	if slices.Contains(Types, t) {
		return nil
	}
	return fmt.Errorf("invalid type %q (want one of %s)", t, strings.Join(TypeNames(), ", "))
}

// TypeNames are the names of Types, in their order.
func TypeNames() []string {
	names := make([]string, len(Types))
	for i, x := range Types {
		names[i] = string(x)
	}
	return names
}

var validKind = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// ValidateLabel checks a label: one word of at most 100 bytes, without spaces of any kind
// or commas (lists of labels are written with them) and without control characters.
func ValidateLabel(l string) error {
	bad := func(r rune) bool { return r == ',' || unicode.IsSpace(r) || unicode.IsControl(r) }
	if l == "" || len(l) > 100 || strings.IndexFunc(l, bad) >= 0 {
		return fmt.Errorf("%q is not a label (no spaces or commas)", l)
	}
	return nil
}

// ValidateKind checks the kind of a log entry: a lowercase word of at most 32 bytes.
func ValidateKind(k Kind) error {
	if len(k) > 32 || !validKind.MatchString(string(k)) {
		return fmt.Errorf("%q is not an entry kind (a lowercase word: progress, decision, blocker, result)", k)
	}
	return nil
}

// PriorityNames are the priorities as written, P0 (the highest) to P4.
func PriorityNames() []string {
	var names []string
	for p := 0; p <= 4; p++ {
		names = append(names, fmt.Sprintf("P%d", p))
	}
	return names
}

// ParsePriority accepts "0".."4" or "P0".."P4".
func ParsePriority(s string) (int, error) {
	s = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "P")
	if len(s) == 1 && s[0] >= '0' && s[0] <= '4' {
		return int(s[0] - '0'), nil
	}
	return 0, fmt.Errorf("invalid priority %q (want P0..P4, P0 is highest)", s)
}

// Ticket is one unit of work.
type Ticket struct {
	ID         string    `yaml:"id" json:"id"`
	Title      string    `yaml:"title" json:"title"`
	Status     Status    `yaml:"status" json:"status"`
	Type       Type      `yaml:"type" json:"type"`
	Priority   int       `yaml:"priority" json:"priority"`
	Labels     []string  `yaml:"labels,omitempty" json:"labels,omitempty"`
	Scope      string    `yaml:"scope,omitempty" json:"scope,omitempty"` // the feature it belongs to
	Parent     string    `yaml:"parent,omitempty" json:"parent,omitempty"`
	Deps       []string  `yaml:"deps,omitempty" json:"deps,omitempty"`
	Assignee   string    `yaml:"assignee,omitempty" json:"assignee,omitempty"`
	Reviewer   string    `yaml:"reviewer,omitempty" json:"reviewer,omitempty"`
	Branch     string    `yaml:"branch,omitempty" json:"branch,omitempty"`
	Claim      string    `yaml:"claim,omitempty" json:"claim,omitempty"`   // random token of the start that holds it
	Origin     string    `yaml:"origin,omitempty" json:"origin,omitempty"` // the first id it had, once it has had another
	Created    time.Time `yaml:"created" json:"created"`
	Updated    time.Time `yaml:"updated" json:"updated"`
	ClosedAt   time.Time `yaml:"closed_at,omitempty" json:"closed_at,omitzero"`
	Acceptance string    `yaml:"acceptance,omitempty" json:"acceptance,omitempty"`

	Description string `yaml:"-" json:"description,omitempty"`

	// extra holds frontmatter keys this version does not know, as key and value nodes, so
	// that a ticket a newer gtix wrote keeps its new fields when this one rewrites it.
	extra []*yaml.Node
}

// known are the frontmatter keys of Ticket.
var known = func() map[string]bool {
	m := map[string]bool{}
	rt := reflect.TypeFor[Ticket]()
	for i := range rt.NumField() {
		if name, _, _ := strings.Cut(rt.Field(i).Tag.Get("yaml"), ","); name != "" && name != "-" {
			m[name] = true
		}
	}
	return m
}()

// hasKey reports whether the mapping m has the key (keys are its even nodes; the odd ones
// are values, which may well say the same word).
func hasKey(m *yaml.Node, key string) bool {
	for i := 0; i < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return true
		}
	}
	return false
}

func hasAlias(n *yaml.Node) bool {
	if n.Kind == yaml.AliasNode {
		return true
	}
	return slices.ContainsFunc(n.Content, hasAlias)
}

// unknownKeys returns the key and value nodes of the mapping fm that Ticket has no field for.
func unknownKeys(fm []byte) []*yaml.Node {
	var doc yaml.Node
	if yaml.Unmarshal(fm, &doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	var out []*yaml.Node
	c := doc.Content[0].Content
	for i := 0; i+1 < len(c); i += 2 {
		if known[c[i].Value] || c[i].Kind != yaml.ScalarNode {
			continue
		}
		v := c[i+1]
		if hasAlias(v) { // its anchor may be on a known key, which Render writes anew: keep the value itself
			var plain any
			if v.Decode(&plain) != nil {
				continue
			}
			v = &yaml.Node{}
			if v.Encode(plain) != nil {
				continue
			}
		}
		v.Anchor = "" // a known key's alias to it would be dropped with the anchor's owner otherwise
		out = append(out, c[i], v)
	}
	return out
}

// PriorityLabel renders the priority as P0..P4.
func (t *Ticket) PriorityLabel() string { return fmt.Sprintf("P%d", t.Priority) }

// HasLabel reports whether the ticket carries a label.
func (t *Ticket) HasLabel(l string) bool { return slices.Contains(t.Labels, l) }

var fence = []byte("---\n")

// Render serializes a ticket to its markdown form.
func (t *Ticket) Render() ([]byte, error) {
	fm, err := yaml.Marshal(t)
	if err != nil {
		return nil, err
	}
	if len(t.extra) > 0 {
		var doc yaml.Node
		if err := yaml.Unmarshal(fm, &doc); err != nil {
			return nil, err
		}
		m := doc.Content[0]
		for i := 0; i+1 < len(t.extra); i += 2 {
			if !hasKey(m, t.extra[i].Value) {
				m.Content = append(m.Content, t.extra[i], t.extra[i+1])
			}
		}
		if fm, err = yaml.Marshal(&doc); err != nil {
			return nil, err
		}
	}
	var b bytes.Buffer
	b.Write(fence)
	b.Write(fm)
	b.Write(fence)
	if t.Description != "" {
		b.WriteString("\n")
		b.WriteString(strings.TrimRight(t.Description, "\n"))
		b.WriteString("\n")
	}
	return b.Bytes(), nil
}

// Parse reads a ticket from its markdown form.
func Parse(data []byte) (*Ticket, error) {
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(data, fence) {
		return nil, errors.New("missing frontmatter")
	}
	rest := data[len(fence):]
	end := bytes.Index(rest, []byte("\n---\n"))
	var fm, body []byte
	switch {
	case bytes.HasPrefix(rest, fence): // empty frontmatter
		fm, body = nil, rest[len(fence):]
	case end >= 0:
		fm, body = rest[:end+1], rest[end+len("\n---\n"):]
	case bytes.HasSuffix(rest, []byte("\n---")):
		fm = rest[:len(rest)-len("---")]
	default:
		return nil, errors.New("unterminated frontmatter")
	}
	var t Ticket
	if err := yaml.Unmarshal(fm, &t); err != nil {
		return nil, fmt.Errorf("frontmatter: %s", Clean(err.Error(), false))
	}
	if t.ID == "" {
		return nil, errors.New("frontmatter has no id")
	}
	t.Description = strings.TrimSpace(string(body))
	t.extra = unknownKeys(fm)
	t.Clean()
	return &t, nil
}

// Handoff captures the working state of an unfinished ticket for the next session.
type Handoff struct {
	Done      []string `json:"done,omitempty"`
	Remaining []string `json:"remaining,omitempty"`
	Decisions []string `json:"decisions,omitempty"`
	Uncertain []string `json:"uncertain,omitempty"`
}

// HandoffSection is one list of a handoff, under the name gtix prints for it.
type HandoffSection struct {
	Name  string
	Items []string
}

// Sections are the lists of the handoff in their order: done, remaining, decisions,
// uncertain. The items are the handoff's own: changing one changes the handoff.
func (h *Handoff) Sections() []HandoffSection {
	return []HandoffSection{{"done", h.Done}, {"remaining", h.Remaining}, {"decisions", h.Decisions}, {"uncertain", h.Uncertain}}
}

// Empty reports whether the handoff lists nothing.
func (h *Handoff) Empty() bool {
	return len(h.Done)+len(h.Remaining)+len(h.Decisions)+len(h.Uncertain) == 0
}

// Kind is what a log entry records. The set is open: free-form kinds (progress, result,
// ...) are accepted from `gtix log --kind` and kept as they are.
type Kind string

// Entry kinds written by gtix itself.
const (
	KindCreate  Kind = "create"
	KindStatus  Kind = "status"
	KindHandoff Kind = "handoff"
	KindReview  Kind = "review"
	KindUpdate  Kind = "update"
	KindLink    Kind = "link" // Msg: a commit, PR or URL the work is in
	// Free-form kinds that gtix writes too, and shows apart from the others.
	KindDecision Kind = "decision"
	KindBlocker  Kind = "blocker"
)

// Started is the entry of log that last moved the ticket from open into progress, or nil.
func Started(log []Entry) *Entry {
	for i := len(log) - 1; i >= 0; i-- {
		if e := log[i]; e.Kind == KindStatus && e.To == InProgress && e.From == Open {
			return &log[i]
		}
	}
	return nil
}

// Entry is one line of a ticket's append-only log.
type Entry struct {
	TS      time.Time `json:"ts"`
	Ticket  string    `json:"ticket"`
	Actor   string    `json:"actor"`
	Branch  string    `json:"branch,omitempty"`
	Kind    Kind      `json:"kind"`
	Msg     string    `json:"msg,omitempty"`
	From    Status    `json:"from,omitempty"`
	To      Status    `json:"to,omitempty"`
	Handoff *Handoff  `json:"handoff,omitempty"`
	// Commit is the code commit checked out when work started or was handed off, and Dirty
	// how many files had uncommitted changes then.
	Commit string `json:"commit,omitempty"`
	Dirty  int    `json:"dirty,omitempty"`
}

// JSON is a ticket as the --json output gives it: every field, always (lists empty rather
// than missing, closed_at null while open), so scripts can rely on the keys.
type JSON struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Status      Status     `json:"status"`
	Type        Type       `json:"type"`
	Priority    int        `json:"priority"`
	Labels      []string   `json:"labels"`
	Scope       string     `json:"scope"`
	Parent      string     `json:"parent"`
	Deps        []string   `json:"deps"`
	Assignee    string     `json:"assignee"`
	Reviewer    string     `json:"reviewer"`
	Branch      string     `json:"branch"`
	Claim       string     `json:"claim"`
	Origin      string     `json:"origin"`
	Created     time.Time  `json:"created"`
	Updated     time.Time  `json:"updated"`
	ClosedAt    *time.Time `json:"closed_at"`
	Acceptance  string     `json:"acceptance"`
	Description string     `json:"description"`
}

// JSON returns the ticket for JSON output.
func (t *Ticket) JSON() JSON {
	j := JSON{ID: t.ID, Title: t.Title, Status: t.Status, Type: t.Type, Priority: t.Priority,
		Labels: t.Labels, Scope: t.Scope, Parent: t.Parent, Deps: t.Deps, Assignee: t.Assignee,
		Reviewer: t.Reviewer, Branch: t.Branch, Claim: t.Claim, Origin: t.Origin, Created: t.Created, Updated: t.Updated,
		Acceptance: t.Acceptance, Description: t.Description}
	if j.Labels == nil {
		j.Labels = []string{}
	}
	if j.Deps == nil {
		j.Deps = []string{}
	}
	if !t.ClosedAt.IsZero() {
		c := t.ClosedAt
		j.ClosedAt = &c
	}
	return j
}

// MarshalJSON writes every field (see JSON). Embed JSON, not Ticket, to add fields.
func (t *Ticket) MarshalJSON() ([]byte, error) { return json.Marshal(t.JSON()) }

// Links are the commits, PRs and URLs linked to a ticket (gtix link), oldest first.
func Links(log []Entry) []string {
	var out []string
	for _, e := range log {
		if e.Kind == KindLink && e.Msg != "" && !slices.Contains(out, e.Msg) {
			out = append(out, e.Msg)
		}
	}
	return out
}

// LastHandoff returns the newest handoff entry of a log, or nil.
func LastHandoff(log []Entry) *Entry {
	for i := len(log) - 1; i >= 0; i-- {
		if log[i].Kind == KindHandoff && log[i].Handoff != nil {
			return &log[i]
		}
	}
	return nil
}
