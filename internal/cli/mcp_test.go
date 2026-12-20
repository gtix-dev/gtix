package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The real server, started as gtix mcp in a repository, files a ticket through the create
// tool and answers it through show; the ticket is then in the store for the command line
// too, created by the GTIX_ACTOR the server was started with, and the server ends cleanly
// when its input does.
func TestMCPServerEndToEnd(t *testing.T) {
	dir := repoWithStore(t)
	self, _ := os.Executable()
	cmd := exec.Command(self, "mcp")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GTIX_TEST_MAIN=1", "GTIX_ACTOR=agent-7")
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })

	lines := make(chan string)
	go func() {
		r := bufio.NewReader(stdout)
		for {
			l, err := r.ReadString('\n')
			if l != "" {
				lines <- l
			}
			if err != nil {
				close(lines)
				return
			}
		}
	}()
	ask := func(msg string) map[string]any {
		t.Helper()
		io.WriteString(stdin, msg+"\n")
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("the server ended; stderr:\n%s", stderr.String())
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(l), &m); err != nil {
				t.Fatalf("not a JSON-RPC line: %q", l)
			}
			return m
		case <-time.After(30 * time.Second):
			t.Fatalf("no answer to %s; stderr:\n%s", msg, stderr.String())
		}
		return nil
	}
	text := func(m map[string]any) string {
		t.Helper()
		r, _ := m["result"].(map[string]any)
		if r == nil || r["isError"] != false {
			t.Fatalf("the call failed: %v", m)
		}
		return r["content"].([]any)[0].(map[string]any)["text"].(string)
	}

	init := ask(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`)
	if info := init["result"].(map[string]any)["serverInfo"].(map[string]any); info["name"] != "gtix" || info["version"] != Version {
		t.Fatalf("serverInfo: %v", info)
	}
	io.WriteString(stdin, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")

	var created struct{ ID, Title string }
	out := text(ask(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"create","arguments":{"title":"-A title from MCP","priority":"P1","labels":["mcp"]}}}`))
	if err := json.Unmarshal([]byte(out), &created); err != nil || created.ID == "" || created.Title != "-A title from MCP" {
		t.Fatalf("create answered %q (%v)", out, err)
	}

	var shown struct {
		ID, Title string
		Priority  int
		Log       []struct{ Actor, Kind string }
	}
	out = text(ask(fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"show","arguments":{"id":%q}}}`, created.ID)))
	if err := json.Unmarshal([]byte(out), &shown); err != nil || shown.ID != created.ID {
		t.Fatalf("show answered %q (%v)", out, err)
	}
	if shown.Priority != 1 {
		t.Fatalf("the priority did not reach gtix: %+v", shown)
	}
	if len(shown.Log) == 0 || shown.Log[0].Actor != "agent-7" {
		t.Fatalf("the ticket was not created by GTIX_ACTOR: %+v", shown.Log)
	}

	stdin.Close()
	done := make(chan error)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the server did not end cleanly: %v\n%s", err, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not end when its input did")
	}
	if got, _ := gtix(t, dir, "show", created.ID); !strings.Contains(got, "-A title from MCP") {
		t.Fatalf("the command line does not see the ticket:\n%s", got)
	}
}
