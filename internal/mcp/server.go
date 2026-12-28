// Package mcp serves gtix to agents over the Model Context Protocol: JSON-RPC 2.0 messages,
// one per line, on stdin and stdout. Every tool runs a gtix command and answers with what
// it printed, so the server holds no ticket logic of its own.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// Output is what a gtix command printed, and how it exited.
type Output struct {
	Stdout, Stderr string
	Code           int // exit code; 0 is success
}

// Runner runs gtix with args, in the server's directory, and returns what it printed. An
// error means it could not run or did not finish (ctx ended), not that it exited non-zero.
type Runner func(ctx context.Context, args []string) (Output, error)

// Server answers MCP requests by running gtix commands.
type Server struct {
	Name, Version string
	Run           Runner
	Timeout       time.Duration // for one tool call; 0 means none
	Log           io.Writer     // protocol problems are reported here; nil discards them
}

// DefaultProtocol is answered to a client that asks for a version this server does not know.
const DefaultProtocol = "2025-06-18"

// protocols are the versions the server speaks: it uses no feature that differs between them.
var protocols = []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25"}

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeNoMethod       = -32601
	codeInvalidParams  = -32602
)

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"` // absent: a notification, never answered
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"` // a client's response to a request
	Error   json.RawMessage `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve reads requests from r and writes the answers to w, one at a time, until r ends
// (nil) or ctx is done. Requests are handled in order: two tool calls that change tickets
// must not race for the same store.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	type read struct {
		line []byte
		err  error
	}
	// Lines are read apart, so that a signal (ctx) ends a server waiting for input.
	lines := make(chan read)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		in := bufio.NewReader(r) // not a Scanner: a long description must not end the session
		for {
			line, err := in.ReadBytes('\n')
			select {
			case lines <- read{line, err}:
			case <-stop:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		var next read
		select {
		case <-ctx.Done():
			return ctx.Err()
		case next = <-lines:
		}
		if len(bytes.TrimSpace(next.line)) > 0 {
			if resp := s.handle(ctx, next.line); resp != nil {
				if err := enc.Encode(resp); err != nil {
					return err
				}
			}
		}
		if errors.Is(next.err, io.EOF) {
			return nil
		}
		if next.err != nil {
			return next.err
		}
	}
}

func (s *Server) logf(format string, args ...any) {
	if s.Log != nil {
		fmt.Fprintf(s.Log, "gtix mcp: "+format+"\n", args...)
	}
}

// handle answers one message; nil means no answer (a notification, or a client's response).
func (s *Server) handle(ctx context.Context, line []byte) *response {
	line = bytes.TrimSpace(line)
	null := json.RawMessage("null")
	if !json.Valid(line) {
		s.logf("not JSON: %.200s", line)
		return &response{JSONRPC: "2.0", ID: null, Error: &rpcError{codeParse, "parse error: not valid JSON"}}
	}
	if line[0] != '{' { // a batch (dropped in 2025-06-18) or a bare value
		return &response{JSONRPC: "2.0", ID: null, Error: &rpcError{codeInvalidRequest, "invalid request: want one JSON-RPC object per line"}}
	}
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		return &response{JSONRPC: "2.0", ID: null, Error: &rpcError{codeInvalidRequest, "invalid request: " + err.Error()}}
	}
	notification := len(req.ID) == 0
	if req.Method == "" {
		if notification || req.Result != nil || req.Error != nil {
			return nil // a response, to a request the server never sends
		}
		return &response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{codeInvalidRequest, "invalid request: no method"}}
	}
	if req.JSONRPC != "2.0" {
		if notification {
			return nil
		}
		return &response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{codeInvalidRequest, `invalid request: jsonrpc must be "2.0"`}}
	}
	result, rerr := s.call(ctx, req, notification)
	if notification {
		return nil
	}
	if rerr != nil {
		return &response{JSONRPC: "2.0", ID: req.ID, Error: rerr}
	}
	return &response{JSONRPC: "2.0", ID: req.ID, Result: result}
}

func (s *Server) call(ctx context.Context, req request, notification bool) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(req.Params, &p)
		version := DefaultProtocol
		if slices.Contains(protocols, p.ProtocolVersion) {
			version = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
			"instructions":    Instructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		list := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			list = append(list, map[string]any{"name": t.name, "description": t.desc, "inputSchema": t.schema()})
		}
		return map[string]any{"tools": list}, nil
	case "tools/call":
		if notification {
			return nil, nil // nobody would see the answer: running it would change tickets unseen
		}
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{codeInvalidParams, "invalid params: " + err.Error()}
		}
		t := find(p.Name)
		if t == nil {
			return nil, &rpcError{codeInvalidParams, fmt.Sprintf("unknown tool %q", p.Name)}
		}
		return s.runTool(ctx, t, p.Arguments), nil
	}
	return nil, &rpcError{codeNoMethod, fmt.Sprintf("method not found: %s", req.Method)}
}

// Instructions tell the client what the server is for; clients may show them to the model.
const Instructions = `gtix is the ticket tracker of this repository: tickets with their history live in git.
Start with the context tool (your work in progress, its last handoff, what awaits your review,
what is next), and call it again after a context summary. Claim the ticket before your first
change for it, also when the user names the work without its id (find it with search); if no
ticket fits substantive work, create one first. Log each decision, result and blocker when it
happens, not at the end. Write a handoff before you stop with work unfinished, and submit
finished work with review; someone else approves it. Only questions and trivial edits need no
ticket. Sync after changes so other clones see them. In a repository without a remote, claim and
sync fail: run ` + "`gtix start <id>`" + ` in a shell to take a ticket.`

// result is a tools/call answer: text for the model, and whether it reports a failure.
func result(text string, isError bool, more ...string) map[string]any {
	content := []map[string]any{{"type": "text", "text": text}}
	for _, m := range more {
		content = append(content, map[string]any{"type": "text", "text": m})
	}
	return map[string]any{"content": content, "isError": isError}
}

// runTool checks the arguments and runs the command. Bad arguments are a failed call, not
// a protocol error, so that the model reads what was wrong and can call again.
func (s *Server) runTool(ctx context.Context, t *tool, raw json.RawMessage) map[string]any {
	a, err := parseArgs(t, raw)
	if err != nil {
		return result(t.name+": "+err.Error(), true)
	}
	args, err := t.build(a)
	if err != nil {
		return result(t.name+": "+err.Error(), true)
	}
	if s.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.Timeout)
		defer cancel()
	}
	out, err := s.Run(ctx, args)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return result(fmt.Sprintf("gtix %s did not finish within %v and was stopped", args[0], s.Timeout), true)
	}
	if err != nil {
		s.logf("%s: %v", t.name, err)
		return result(fmt.Sprintf("could not run gtix %s: %v", args[0], err), true)
	}
	if out.Code == 0 || (t.found && out.Code == 1 && out.Stdout != "") {
		text := out.Stdout
		if strings.TrimSpace(text) == "" {
			text = t.done // log and handoff print nothing when they succeed
		}
		if note := strings.TrimSpace(out.Stderr); note != "" {
			// notes and warnings (approve: a linked commit not merged yet) are part of the answer
			return result(text, false, note)
		}
		return result(text, false)
	}
	msg := strings.TrimSpace(out.Stderr)
	if msg == "" {
		msg = strings.TrimSpace(out.Stdout)
	}
	if msg == "" {
		msg = fmt.Sprintf("gtix %s failed (exit %d)", args[0], out.Code)
	}
	return result(msg, true)
}
