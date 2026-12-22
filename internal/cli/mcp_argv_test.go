package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/mcp"
)

// Every MCP tool, called with every argument it offers, builds a command line the CLI
// accepts: the command exists, its flags parse, and it takes that many arguments. None of
// them deletes tickets.
func TestMCPToolsMakeValidCommandLines(t *testing.T) {
	var argvs [][]string
	s := &mcp.Server{Name: "gtix", Version: "test", Timeout: time.Second,
		Run: func(_ context.Context, args []string) (mcp.Output, error) {
			argvs = append(argvs, args)
			return mcp.Output{Stdout: "{}\n"}, nil
		}}
	serve := func(lines ...string) []map[string]any {
		var out strings.Builder
		if err := s.Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")), &out); err != nil {
			t.Fatal(err)
		}
		var answers []map[string]any
		for l := range strings.SplitSeq(strings.TrimSpace(out.String()), "\n") {
			var m map[string]any
			if err := json.Unmarshal([]byte(l), &m); err != nil {
				t.Fatalf("%v: %s", err, l)
			}
			answers = append(answers, m)
		}
		return answers
	}
	list := serve(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	tools := list[0]["result"].(map[string]any)["tools"].([]any)
	if len(tools) == 0 {
		t.Fatal("no tools")
	}
	sample := map[string]any{"id": "gt-1", "parent": "gt-2", "kind": "decision", "ref": "#42"}
	for _, x := range tools {
		tool := x.(map[string]any)
		name := tool["name"].(string)
		args := map[string]any{}
		props, _ := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)
		for p, v := range props {
			spec := v.(map[string]any)
			switch {
			case sample[p] != nil:
				args[p] = sample[p]
			case spec["enum"] != nil:
				args[p] = spec["enum"].([]any)[0]
			case spec["type"] == "boolean":
				args[p] = true
			case spec["type"] == "array":
				args[p] = []string{"a"}
			default:
				args[p] = "some text"
			}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args}})
		argvs = nil
		res := serve(string(b))[0]["result"].(map[string]any)
		if res["isError"] == true || len(argvs) != 1 {
			t.Errorf("%s %v: %v (ran %q)", name, args, res, argvs)
			continue
		}
		argv := argvs[0]
		if argv[0] == "delete" { // agents cannot delete tickets
			t.Errorf("%s runs delete: %q", name, argv)
		}
		cmd, rest, err := Root().Find(argv)
		if err != nil || cmd.Name() != argv[0] {
			t.Errorf("%s: %q is no gtix command: %v", name, argv, err)
			continue
		}
		if err := cmd.ParseFlags(rest); err != nil {
			t.Errorf("%s: %q: %v", name, argv, err)
			continue
		}
		if err := cmd.ValidateArgs(cmd.Flags().Args()); err != nil {
			t.Errorf("%s: %q: %v", name, argv, err)
		}
	}
}
