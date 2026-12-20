package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

// fake is a runner that records the command lines and answers with out.
type fake struct {
	calls [][]string
	out   Output
	err   error
	wait  bool // block until ctx ends, as a hung git would
}

func (f *fake) run(ctx context.Context, args []string) (Output, error) {
	f.calls = append(f.calls, args)
	if f.wait {
		<-ctx.Done()
		return Output{}, ctx.Err()
	}
	return f.out, f.err
}

// session sends the lines to a server and returns its answers, one decoded object each.
func session(t *testing.T, f *fake, lines ...string) []map[string]any {
	t.Helper()
	s := &Server{Name: "gtix", Version: "test", Run: f.run, Timeout: time.Second}
	var out strings.Builder
	if err := s.Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")), &out); err != nil {
		t.Fatal(err)
	}
	var answers []map[string]any
	for l := range strings.SplitSeq(strings.TrimSpace(out.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("an answer is not one JSON object per line: %q", l)
		}
		answers = append(answers, m)
	}
	return answers
}

func call(id int, name string, arguments any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": arguments}})
	return string(b)
}

// toolResult is the text and isError of a tools/call answer.
func toolResult(t *testing.T, m map[string]any) (string, bool) {
	t.Helper()
	r, ok := m["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", m)
	}
	content := r["content"].([]any)
	return content[0].(map[string]any)["text"].(string), r["isError"].(bool)
}

func errCode(m map[string]any) float64 {
	e, _ := m["error"].(map[string]any)
	c, _ := e["code"].(float64)
	return c
}

// The handshake names the server and its version, offers tools, and agrees on the
// client's protocol version when the server knows it, else proposes its own; the
// initialized notification gets no answer, and ping an empty result.
func TestInitializeHandshake(t *testing.T) {
	got := session(t, &fake{},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":"two","method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	if len(got) != 3 {
		t.Fatalf("want 3 answers (none for the notification), got %v", got)
	}
	r := got[0]["result"].(map[string]any)
	if r["protocolVersion"] != "2025-03-26" {
		t.Errorf("protocol: %v", r["protocolVersion"])
	}
	if info := r["serverInfo"].(map[string]any); info["name"] != "gtix" || info["version"] != "test" {
		t.Errorf("serverInfo: %v", info)
	}
	if _, ok := r["capabilities"].(map[string]any)["tools"]; !ok {
		t.Error("no tools capability")
	}
	if got[1]["id"] != "two" || got[1]["result"] == nil {
		t.Errorf("ping: the id is echoed as sent, with an empty result: %v", got[1])
	}
	if v := got[2]["result"].(map[string]any)["protocolVersion"]; v != DefaultProtocol {
		t.Errorf("an unknown version is answered with %v", v)
	}
}

// Every tool has a description and an object schema whose required names are properties,
// and that refuses other names, so an agent can build calls from the list alone.
func TestToolsListSchemas(t *testing.T) {
	got := session(t, &fake{}, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	list := got[0]["result"].(map[string]any)["tools"].([]any)
	var names []string
	for _, x := range list {
		tl := x.(map[string]any)
		name := tl["name"].(string)
		names = append(names, name)
		if d, _ := tl["description"].(string); len(d) < 20 {
			t.Errorf("%s: description %q", name, d)
		}
		s := tl["inputSchema"].(map[string]any)
		if s["type"] != "object" || s["additionalProperties"] != false {
			t.Errorf("%s: schema %v", name, s)
		}
		props := s["properties"].(map[string]any)
		for _, r := range s["required"].([]any) {
			if _, ok := props[r.(string)]; !ok {
				t.Errorf("%s: required %v is not a property", name, r)
			}
		}
		for p, v := range props {
			ps := v.(map[string]any)
			if ps["description"] == "" || ps["type"] == nil {
				t.Errorf("%s.%s: %v", name, p, ps)
			}
		}
	}
	want := []string{"context", "next", "ready", "show", "search", "list", "create", "claim", "log",
		"handoff", "review", "approve", "reject", "link", "sync", "check"}
	if !slices.Equal(names, want) {
		t.Errorf("tools %v, want %v", names, want)
	}
}

// Each tool builds the gtix command line from its arguments: --json where the command
// prints it, flag values joined to their flag, and free text after "--", so that a title
// or message starting with a dash cannot become a flag.
func TestToolCallsBuildCommandLines(t *testing.T) {
	cases := []struct {
		tool string
		args any
		want []string
	}{
		{"context", nil, []string{"context", "--json"}},
		{"next", map[string]any{}, []string{"next", "--json"}},
		{"ready", nil, []string{"ready", "--json"}},
		{"show", map[string]any{"id": "gt-1a2b"}, []string{"show", "--json", "--", "gt-1a2b"}},
		{"search", map[string]any{"words": "merge lock", "open": true}, []string{"search", "--json", "--open", "--", "merge lock"}},
		{"list", map[string]any{"all": true, "closed": true}, []string{"list", "--json", "--all", "--closed"}},
		{"list", map[string]any{"all": false}, []string{"list", "--json"}},
		{"create", map[string]any{"title": "--dir=/etc", "priority": "P1", "type": "bug", "parent": "gt-epic",
			"labels": []string{"a", "b"}, "description": "- one\n- two"},
			[]string{"create", "--json", "--priority=P1", "--type=bug", "--parent=gt-epic", "--description=- one\n- two", "--label=a", "--label=b", "--", "--dir=/etc"}},
		{"create", map[string]any{"title": "plain"}, []string{"create", "--json", "--", "plain"}},
		{"claim", map[string]any{"id": "gt-1"}, []string{"claim", "--", "gt-1"}},
		{"log", map[string]any{"id": "gt-1", "message": "-k decision", "kind": "decision"}, []string{"log", "--kind=decision", "--", "gt-1", "-k decision"}},
		{"log", map[string]any{"id": "gt-1", "message": "went on"}, []string{"log", "--", "gt-1", "went on"}},
		{"handoff", map[string]any{"id": "gt-1", "done": []string{"x", "y"}, "remaining": "z", "decision": []string{"d"}, "uncertain": []string{"u"}},
			[]string{"handoff", "--done=x", "--done=y", "--remaining=z", "--decision=d", "--uncertain=u", "--", "gt-1"}},
		{"review", map[string]any{"id": "gt-1"}, []string{"review", "--", "gt-1"}},
		{"approve", map[string]any{"id": "gt-1"}, []string{"approve", "--", "gt-1"}},
		{"approve", map[string]any{"id": "gt-1", "reason": "user allowed it", "self_review": true}, []string{"approve", "--reason=user allowed it", "--self-review", "--", "gt-1"}},
		{"reject", map[string]any{"id": "gt-1", "reason": "tests fail"}, []string{"reject", "--reason=tests fail", "--", "gt-1"}},
		{"link", map[string]any{"id": "gt-1", "ref": "#42"}, []string{"link", "--", "gt-1", "#42"}},
		{"sync", nil, []string{"sync"}},
		{"check", nil, []string{"check", "--json"}},
	}
	for _, c := range cases {
		f := &fake{out: Output{Stdout: "ok\n"}}
		got := session(t, f, call(1, c.tool, c.args))
		if text, isErr := toolResult(t, got[0]); isErr {
			t.Errorf("%s %v: failed: %s", c.tool, c.args, text)
			continue
		}
		if len(f.calls) != 1 || !slices.Equal(f.calls[0], c.want) {
			t.Errorf("%s %v:\n got %q\nwant %q", c.tool, c.args, f.calls, c.want)
		}
	}
}

// Bad input never reaches gtix: it fails the call with a message the model can act on,
// rather than a protocol error it would not see.
func TestToolCallsRefuseBadInput(t *testing.T) {
	cases := []struct {
		tool string
		args any
		want string
	}{
		{"show", map[string]any{}, "id is required"},
		{"show", map[string]any{"id": "-rf"}, "not a ticket id"},
		{"show", map[string]any{"id": "../../etc"}, "not a ticket id"},
		{"show", map[string]any{"id": 7}, "must be a string"},
		{"show", map[string]any{"id": "gt-1", "full": true}, "unknown argument full"},
		{"show", "gt-1", "JSON object"},
		{"context", map[string]any{"x": 1}, "takes: none"},
		{"create", map[string]any{"title": "two\nlines"}, "one line"},
		{"create", map[string]any{"title": "   "}, "title is required"},
		{"create", map[string]any{"title": "t", "priority": "urgent"}, "one of P0"},
		{"create", map[string]any{"title": "t", "type": "story"}, "one of task"},
		{"create", map[string]any{"title": "t", "labels": []string{"a,b"}}, "not a label"},
		{"create", map[string]any{"title": "t", "labels": []any{1}}, "list of strings"},
		{"create", map[string]any{"title": "t", "description": "-"}, `"-" is not a text`},
		{"create", map[string]any{"title": "t", "parent": "-"}, "not a ticket id"},
		{"create", map[string]any{"title": "t", "description": "bell\a"}, "control characters"},
		{"log", map[string]any{"id": "gt-1", "message": "m", "kind": "Big Kind"}, "not an entry kind"},
		{"handoff", map[string]any{"id": "gt-1"}, "at least one"},
		{"handoff", map[string]any{"id": "gt-1", "done": []string{" "}}, "an entry is empty"},
		{"reject", map[string]any{"id": "gt-1"}, "reason is required"},
		{"approve", map[string]any{"id": "gt-1", "self_review": true}, "needs a reason"},
		{"approve", map[string]any{"id": "gt-1", "self_review": "yes"}, "true or false"},
		{"link", map[string]any{"id": "gt-1"}, "ref is required"},
	}
	for _, c := range cases {
		f := &fake{}
		got := session(t, f, call(1, c.tool, c.args))
		text, isErr := toolResult(t, got[0])
		if !isErr || !strings.Contains(text, c.want) {
			t.Errorf("%s %v: want an error with %q, got %v %q", c.tool, c.args, c.want, isErr, text)
		}
		if len(f.calls) > 0 {
			t.Errorf("%s %v: ran %q", c.tool, c.args, f.calls)
		}
	}
}

// A command that fails answers its stderr as a failed call; check's exit 1 with output is
// its answer (issues found); a command that prints nothing gets a confirmation; a runner
// that cannot start, or a call that hangs past the timeout, fails the call with why.
func TestToolResults(t *testing.T) {
	cases := []struct {
		name, tool string
		args       any
		f          fake
		text       string
		isErr      bool
	}{
		{"failure", "show", map[string]any{"id": "gt-9"}, fake{out: Output{Stderr: "gtix: no ticket gt-9\n", Code: 1}}, "gtix: no ticket gt-9", true},
		{"failure without stderr", "sync", nil, fake{out: Output{Code: 2}}, "gtix sync failed (exit 2)", true},
		{"check found issues", "check", nil, fake{out: Output{Stdout: `[{"kind":"stale"}]`, Code: 1}}, `[{"kind":"stale"}]`, false},
		{"check failed", "check", nil, fake{out: Output{Stderr: "gtix: no gtix store here", Code: 1}}, "no gtix store here", true},
		{"warning on success", "approve", map[string]any{"id": "gt-1"}, fake{out: Output{Stdout: "gt-1 closed\n", Stderr: "gtix: note: linked commit not on main\n"}}, "gt-1 closed", false},
		{"silent success", "log", map[string]any{"id": "gt-1", "message": "m"}, fake{}, "logged", false},
		{"cannot run", "next", nil, fake{err: errors.New("exec: not found")}, "could not run gtix next: exec: not found", true},
		{"timeout", "sync", nil, fake{wait: true}, "did not finish within", true},
	}
	for _, c := range cases {
		got := session(t, &c.f, call(1, c.tool, c.args))
		text, isErr := toolResult(t, got[0])
		if isErr != c.isErr || !strings.Contains(text, c.text) {
			t.Errorf("%s: got %v %q, want %v %q", c.name, isErr, text, c.isErr, c.text)
		}
	}
}

// Protocol errors: an unknown method is -32601 (also a notification's method sent with
// an id), an unknown tool -32602, a line that is
// not JSON -32700 with a null id, and the session goes on after each of them.
func TestProtocolErrors(t *testing.T) {
	got := session(t, &fake{out: Output{Stdout: "[]"}},
		`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"rm","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":`,
		`[{"jsonrpc":"2.0","id":4,"method":"ping"}]`,
		`{"jsonrpc":"1.0","id":5,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"ready"}}`,
		`{"jsonrpc":"2.0","id":7,"method":"notifications/initialized"}`)
	want := []struct {
		id   any
		code float64
	}{{1.0, -32601}, {2.0, -32602}, {nil, -32700}, {nil, -32600}, {5.0, -32600}, {6.0, 0}, {7.0, -32601}}
	if len(got) != len(want) {
		t.Fatalf("want %d answers, got %v", len(want), got)
	}
	for i, w := range want {
		if got[i]["id"] != w.id || errCode(got[i]) != w.code {
			t.Errorf("answer %d: %v, want id %v code %v", i, got[i], w.id, w.code)
		}
	}
}

// Notifications are never answered, not even an unknown one or a tool call, and a tool
// call sent as a notification does not run: nobody would see what it did. A response
// from the client is ignored too.
func TestNotificationsAreNotAnswered(t *testing.T) {
	f := &fake{}
	got := session(t, f,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`,
		`{"jsonrpc":"2.0","method":"no/such"}`,
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"sync"}}`,
		`{"jsonrpc":"2.0","id":9,"result":{}}`,
		``,
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if len(got) != 1 || got[0]["id"] != 1.0 {
		t.Fatalf("want only the ping answered, got %v", got)
	}
	if len(f.calls) != 0 {
		t.Fatalf("a notification ran %q", f.calls)
	}
}

// A message longer than a bufio.Scanner's default limit is read whole.
func TestLongMessage(t *testing.T) {
	f := &fake{out: Output{Stdout: "{}"}}
	desc := strings.Repeat("word ", 12000) // 60 KB
	got := session(t, f, call(1, "create", map[string]any{"title": "long", "description": desc}))
	if _, isErr := toolResult(t, got[0]); isErr || len(f.calls) != 1 || !slices.Contains(f.calls[0], "--description="+desc) {
		t.Fatalf("the long description did not reach gtix: %v", got)
	}
}

// What a command writes to stderr when it succeeds (a warning, a note) reaches the model
// as a second text item after the output.
func TestWarningsOnSuccessAreKept(t *testing.T) {
	f := &fake{out: Output{Stdout: "gt-1 closed\n", Stderr: "gtix: note: linked commit not on main\n"}}
	got := session(t, f, call(1, "approve", map[string]any{"id": "gt-1"}))
	content := got[0]["result"].(map[string]any)["content"].([]any)
	if len(content) != 2 || content[1].(map[string]any)["text"] != "gtix: note: linked commit not on main" {
		t.Fatalf("the warning is lost: %v", content)
	}
}

// A signal (the context ending) stops a server that waits for its next message, instead
// of leaving it until the client closes its input.
func TestServeEndsWithContext(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- (&Server{Run: (&fake{}).run}).Serve(ctx, r, io.Discard) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Serve returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve still waits for input after its context ended")
	}
}
