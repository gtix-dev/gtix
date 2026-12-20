package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"gtix.dev/internal/ticket"
)

// param is one argument of a tool.
type param struct {
	name, typ, desc string // typ: string, boolean, or array (of strings)
	required        bool
	enum            []string
	check           func(string) error // for a string, and each string of an array
}

// tool is a gtix command offered to agents.
type tool struct {
	name, desc string
	params     []param
	build      func(a args) ([]string, error) // the gtix arguments, from checked input
	found      bool                           // exit 1 with output is an answer (check: issues found)
	done       string                         // the answer when the command prints nothing
}

// args are a call's checked arguments, by name.
type args struct {
	str  map[string]string
	flag map[string]bool
	list map[string][]string
}

func (t *tool) schema() map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, p := range t.params {
		s := map[string]any{"type": p.typ, "description": p.desc}
		if p.typ == "array" {
			s["items"] = map[string]any{"type": "string"}
		}
		if p.enum != nil {
			s["enum"] = p.enum
		}
		props[p.name] = s
		if p.required {
			required = append(required, p.name)
		}
	}
	return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
}

func find(name string) *tool {
	for i := range tools {
		if tools[i].name == name {
			return &tools[i]
		}
	}
	return nil
}

// parseArgs checks raw against the tool's parameters: no unknown names, the right types,
// the required ones given, and every string acceptable to its check.
func parseArgs(t *tool, raw json.RawMessage) (args, error) {
	a := args{str: map[string]string{}, flag: map[string]bool{}, list: map[string][]string{}}
	in := map[string]json.RawMessage{}
	if s := strings.TrimSpace(string(raw)); s != "" && s != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return a, errors.New("arguments must be a JSON object")
		}
	}
	var names []string
	for _, p := range t.params {
		names = append(names, p.name)
	}
	var unknown []string
	for k := range in {
		if !slices.Contains(names, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		want := "none"
		if len(names) > 0 {
			want = strings.Join(names, ", ")
		}
		return a, fmt.Errorf("unknown argument %s (it takes: %s)", strings.Join(unknown, ", "), want)
	}
	for _, p := range t.params {
		v, ok := in[p.name]
		if !ok || string(v) == "null" {
			if p.required {
				return a, fmt.Errorf("%s is required", p.name)
			}
			continue
		}
		switch p.typ {
		case "boolean":
			var b bool
			if err := json.Unmarshal(v, &b); err != nil {
				return a, fmt.Errorf("%s must be true or false", p.name)
			}
			a.flag[p.name] = b
		case "array":
			var l []string
			if err := json.Unmarshal(v, &l); err != nil {
				var one string // one string is taken as a list of one
				if json.Unmarshal(v, &one) != nil {
					return a, fmt.Errorf("%s must be a list of strings", p.name)
				}
				l = []string{one}
			}
			for _, s := range l {
				if strings.TrimSpace(s) == "" {
					return a, fmt.Errorf("%s: an entry is empty", p.name)
				}
				if err := checkString(p, s); err != nil {
					return a, err
				}
			}
			if p.required && len(l) == 0 {
				return a, fmt.Errorf("%s is required", p.name)
			}
			a.list[p.name] = l
		default:
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return a, fmt.Errorf("%s must be a string", p.name)
			}
			if err := checkString(p, s); err != nil {
				return a, err
			}
			if p.required && strings.TrimSpace(s) == "" {
				return a, fmt.Errorf("%s is required", p.name)
			}
			a.str[p.name] = s
		}
	}
	return a, nil
}

func checkString(p param, s string) error {
	if p.enum != nil && !slices.Contains(p.enum, s) {
		return fmt.Errorf("%s must be one of %s, not %q", p.name, strings.Join(p.enum, ", "), s)
	}
	if p.check != nil {
		if err := p.check(s); err != nil {
			return fmt.Errorf("%s: %w", p.name, err)
		}
	}
	return nil
}

var (
	validID   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`) // as the store's ids
	validWord = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
)

func isID(s string) error {
	if len(s) > 100 || !validID.MatchString(s) {
		return fmt.Errorf("%q is not a ticket id (letters, digits, . _ -; a unique prefix will do)", s)
	}
	return nil
}

// line is one line of text: a title, a reason, a reference.
func line(max int) func(string) error {
	return func(s string) error {
		if len(s) > max {
			return fmt.Errorf("longer than %d bytes", max)
		}
		if strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return errors.New("must be one line without control characters")
		}
		return nil
	}
}

// text is markdown: lines, but no other control characters. A lone "-" would make gtix
// read its stdin, which is empty here, so it is refused rather than silently dropped.
func text(max int) func(string) error {
	return func(s string) error {
		if len(s) > max {
			return fmt.Errorf("longer than %d bytes", max)
		}
		if strings.TrimSpace(s) == "-" {
			return errors.New(`"-" is not a text`)
		}
		if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' }) >= 0 {
			return errors.New("contains control characters")
		}
		return nil
	}
}

func isLabel(s string) error {
	if s == "" || len(s) > 100 || strings.ContainsAny(s, ", ") || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return fmt.Errorf("%q is not a label (no spaces or commas)", s)
	}
	return nil
}

func isKind(s string) error {
	if len(s) > 32 || !validWord.MatchString(s) {
		return fmt.Errorf("%q is not an entry kind (a lowercase word: progress, decision, blocker, result)", s)
	}
	return nil
}

const textMax = 64 << 10

var (
	idParam     = param{name: "id", typ: "string", desc: "ticket id (a unique prefix will do)", required: true, check: isID}
	reasonParam = param{name: "reason", typ: "string", desc: "why, recorded in the log", check: line(4096)}
)

// cmd is the gtix command line: name, then --json if the command prints JSON, then flags,
// and the positional arguments after "--", so that a title or message that starts with a
// dash is never read as a flag. Flag values are given as --flag=value for the same reason.
func cmd(name string, json bool, flags []string, positional ...string) []string {
	out := []string{name}
	if json {
		out = append(out, "--json")
	}
	out = append(out, flags...)
	if len(positional) > 0 {
		out = append(append(out, "--"), positional...)
	}
	return out
}

func noArgs(name string, json bool) func(args) ([]string, error) {
	return func(args) ([]string, error) { return cmd(name, json, nil), nil }
}

func idOnly(name string, json bool) func(args) ([]string, error) {
	return func(a args) ([]string, error) { return cmd(name, json, nil, a.str["id"]), nil }
}

var priorities = []string{"P0", "P1", "P2", "P3", "P4"}

// tools are what the server offers, in the order of a session.
var tools = []tool{
	{name: "context", desc: "Start here: who you act as, your work in progress with its last handoff, tickets awaiting your review, the next ready tickets, and how many issues check reports (JSON).",
		build: noArgs("context", true)},
	{name: "next", desc: "The single best ticket to start now: highest priority, then most unblocking (JSON; null when nothing is ready).",
		build: noArgs("next", true)},
	{name: "ready", desc: "Open tickets whose dependencies are all closed, best first (JSON).",
		build: noArgs("ready", true)},
	{name: "show", desc: "A ticket with its description, dependencies, children and log, including handoffs (JSON).",
		params: []param{idParam}, build: idOnly("show", true)},
	{name: "search", desc: "Find tickets of any status by text in id, title, labels, description and log; also @person, #label, type:bug, p1 (JSON, best first).",
		params: []param{
			{name: "words", typ: "string", desc: "what to look for; every word must match", required: true, check: line(1000)},
			{name: "open", typ: "boolean", desc: "only tickets that are not closed"},
		},
		build: func(a args) ([]string, error) {
			var fl []string
			if a.flag["open"] {
				fl = append(fl, "--open")
			}
			return cmd("search", true, fl, a.str["words"]), nil
		}},
	{name: "list", desc: "The tickets of the current scope that are not closed, by priority (JSON).",
		params: []param{
			{name: "all", typ: "boolean", desc: "every scope and unscoped tickets, not only the branch's scope"},
			{name: "closed", typ: "boolean", desc: "include closed tickets"},
		},
		build: func(a args) ([]string, error) {
			var fl []string
			if a.flag["all"] {
				fl = append(fl, "--all")
			}
			if a.flag["closed"] {
				fl = append(fl, "--closed")
			}
			return cmd("list", true, fl), nil
		}},
	{name: "create", desc: "File a new ticket; answers the created ticket (JSON) with its id.",
		params: []param{
			{name: "title", typ: "string", desc: "one-line title", required: true, check: line(300)},
			{name: "priority", typ: "string", desc: "P0 (highest) .. P4; default P2", enum: priorities},
			{name: "type", typ: "string", desc: "default task", enum: ticket.Types},
			{name: "parent", typ: "string", desc: "parent ticket (an epic) the new one belongs to", check: isID},
			{name: "labels", typ: "array", desc: "labels, without spaces or commas", check: isLabel},
			{name: "description", typ: "string", desc: "description (markdown)", check: text(textMax)},
		},
		build: func(a args) ([]string, error) {
			var fl []string
			for _, f := range []string{"priority", "type", "parent", "description"} {
				if v, ok := a.str[f]; ok && v != "" {
					fl = append(fl, "--"+f+"="+v)
				}
			}
			for _, l := range a.list["labels"] {
				fl = append(fl, "--label="+l)
			}
			return cmd("create", true, fl, a.str["title"]), nil
		}},
	{name: "claim", desc: "Take a ticket before working on it: syncs, starts it unless someone else took it meanwhile, and syncs again.",
		params: []param{idParam}, build: idOnly("claim", false)},
	{name: "log", desc: "Append to a ticket's log: progress by default, or a decision, blocker or result.",
		params: []param{idParam,
			{name: "message", typ: "string", desc: "what to record (markdown)", required: true, check: text(textMax)},
			{name: "kind", typ: "string", desc: "progress (default), decision, blocker, result, …", check: isKind},
		},
		done: "logged",
		build: func(a args) ([]string, error) {
			var fl []string
			if k := a.str["kind"]; k != "" {
				fl = append(fl, "--kind="+k)
			}
			return cmd("log", false, fl, a.str["id"], a.str["message"]), nil
		}},
	{name: "handoff", desc: "Record the working state of an unfinished ticket for the next session; give at least one list.",
		params: []param{idParam,
			{name: "done", typ: "array", desc: "what is done", check: text(textMax)},
			{name: "remaining", typ: "array", desc: "what remains", check: text(textMax)},
			{name: "decision", typ: "array", desc: "decisions taken", check: text(textMax)},
			{name: "uncertain", typ: "array", desc: "open questions", check: text(textMax)},
		},
		done: "handoff recorded",
		build: func(a args) ([]string, error) {
			var fl []string
			for _, f := range []string{"done", "remaining", "decision", "uncertain"} {
				for _, v := range a.list[f] {
					fl = append(fl, "--"+f+"="+v)
				}
			}
			if len(fl) == 0 {
				return nil, errors.New("give at least one of done, remaining, decision, uncertain")
			}
			return cmd("handoff", false, fl, a.str["id"]), nil
		}},
	{name: "review", desc: "Submit finished work for review (in_progress -> in_review); someone else approves it.",
		params: []param{idParam}, build: idOnly("review", false)},
	{name: "approve", desc: "Approve a ticket in review (-> closed). Not your own work, unless the user explicitly allows self_review.",
		params: []param{idParam, reasonParam,
			{name: "self_review", typ: "boolean", desc: "approve your own work; only when the user allowed it, and give a reason"},
		},
		build: func(a args) ([]string, error) {
			var fl []string
			if r := a.str["reason"]; r != "" {
				fl = append(fl, "--reason="+r)
			}
			if a.flag["self_review"] {
				if strings.TrimSpace(a.str["reason"]) == "" {
					return nil, errors.New("self_review needs a reason")
				}
				fl = append(fl, "--self-review")
			}
			return cmd("approve", false, fl, a.str["id"]), nil
		}},
	{name: "reject", desc: "Reject a ticket in review: back to in_progress for its implementer, with the reason.",
		params: []param{idParam, {name: "reason", typ: "string", desc: "what must change, recorded in the log", required: true, check: line(4096)}},
		build: func(a args) ([]string, error) {
			return cmd("reject", false, []string{"--reason=" + a.str["reason"]}, a.str["id"]), nil
		}},
	{name: "link", desc: "Record where a ticket's work is: a commit (hash, branch, HEAD), a pull request (#123, owner/repo#123) or a URL.",
		params: []param{idParam, {name: "ref", typ: "string", desc: "commit, pull request or URL", required: true, check: line(2048)}},
		build: func(a args) ([]string, error) {
			return cmd("link", false, nil, a.str["id"], a.str["ref"]), nil
		}},
	{name: "sync", desc: "Pull and push the tickets through origin, so other clones and agents see the changes.",
		build: noArgs("sync", false)},
	{name: "check", desc: "Issues to fix, each with the commands that would fix it (JSON; [] when there are none). Fix those marked safe; propose the others to the user.",
		build: noArgs("check", true), found: true},
}
