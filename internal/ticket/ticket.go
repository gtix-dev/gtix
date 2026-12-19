// Package ticket defines the gtix ticket model, its on-disk format and its log entries.
//
// A ticket is a markdown file: YAML frontmatter holds every structured field, the body is
// the free-form description and is stored verbatim. Each ticket has a sibling JSONL log that
// is append-only, so concurrent appends from different clones merge with git's union driver.
package ticket

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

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

// Statuses lists every status in lifecycle order.
var Statuses = []Status{Open, InProgress, InReview, Closed}

// ParseStatus validates a status name.
func ParseStatus(s string) (Status, error) {
	st := Status(s)
	if slices.Contains(Statuses, st) {
		return st, nil
	}
	return "", fmt.Errorf("invalid status %q (want one of open, in_progress, in_review, closed)", s)
}

// Types lists the accepted ticket types.
var Types = []string{"task", "bug", "feature", "epic", "chore"}

// ValidateType checks a ticket type.
func ValidateType(t string) error {
	if slices.Contains(Types, t) {
		return nil
	}
	return fmt.Errorf("invalid type %q (want one of %s)", t, strings.Join(Types, ", "))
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
	Type       string    `yaml:"type" json:"type"`
	Priority   int       `yaml:"priority" json:"priority"`
	Labels     []string  `yaml:"labels,omitempty" json:"labels,omitempty"`
	Scope      string    `yaml:"scope,omitempty" json:"scope,omitempty"` // the feature it belongs to
	Parent     string    `yaml:"parent,omitempty" json:"parent,omitempty"`
	Deps       []string  `yaml:"deps,omitempty" json:"deps,omitempty"`
	Assignee   string    `yaml:"assignee,omitempty" json:"assignee,omitempty"`
	Reviewer   string    `yaml:"reviewer,omitempty" json:"reviewer,omitempty"`
	Branch     string    `yaml:"branch,omitempty" json:"branch,omitempty"`
	Claim      string    `yaml:"claim,omitempty" json:"claim,omitempty"` // random token of the start that holds it
	Created    time.Time `yaml:"created" json:"created"`
	Updated    time.Time `yaml:"updated" json:"updated"`
	ClosedAt   time.Time `yaml:"closed_at,omitempty" json:"closed_at,omitzero"`
	Acceptance string    `yaml:"acceptance,omitempty" json:"acceptance,omitempty"`

	Description string `yaml:"-" json:"description,omitempty"`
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

// Entry kinds written by gtix itself. Free-form kinds (progress, decision, blocker,
// result, ...) are accepted from `gtix.dev log --kind`.
const (
	KindCreate  = "create"
	KindStatus  = "status"
	KindHandoff = "handoff"
	KindReview  = "review"
	KindUpdate  = "update"
	KindLink    = "link" // Msg: a commit, PR or URL the work is in
)

// Entry is one line of a ticket's append-only log.
type Entry struct {
	TS      time.Time `json:"ts"`
	Ticket  string    `json:"ticket"`
	Actor   string    `json:"actor"`
	Branch  string    `json:"branch,omitempty"`
	Kind    string    `json:"kind"`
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
	Type        string     `json:"type"`
	Priority    int        `json:"priority"`
	Labels      []string   `json:"labels"`
	Scope       string     `json:"scope"`
	Parent      string     `json:"parent"`
	Deps        []string   `json:"deps"`
	Assignee    string     `json:"assignee"`
	Reviewer    string     `json:"reviewer"`
	Branch      string     `json:"branch"`
	Claim       string     `json:"claim"`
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
		Reviewer: t.Reviewer, Branch: t.Branch, Claim: t.Claim, Created: t.Created, Updated: t.Updated,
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
