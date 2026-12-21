package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gtix.dev/internal/ticket"
)

func idOf(out, _ string) string { return strings.TrimSpace(out) }

// critical-path lists the longest chain of unresolved dependencies, the first step first,
// numbered, with the most unblocking tickets; --json gives the same chain in that order.
func TestCriticalPathTextAndJSON(t *testing.T) {
	dir := repoWithStore(t)
	if out, _ := gtix(t, dir, "critical-path"); strings.TrimSpace(out) != "no dependency chains among unresolved tickets" {
		t.Errorf("empty: %q", out)
	}
	if out, _ := gtix(t, dir, "critical-path", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("empty json must be an array: %q", out)
	}
	base := idOf(gtix(t, dir, "create", "base"))
	mid := idOf(gtix(t, dir, "create", "mid"))
	top := idOf(gtix(t, dir, "create", "top"))
	gtix(t, dir, "create", "loose")
	gtix(t, dir, "dep", "add", mid, base)
	gtix(t, dir, "dep", "add", top, mid)

	out, _ := gtix(t, dir, "critical-path")
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], " 1. P2 "+base) || !strings.HasPrefix(lines[1], " 2. P2 "+mid) ||
		!strings.HasPrefix(lines[2], " 3. P2 "+top) || !strings.HasPrefix(lines[3], "most unblocking: "+base+" (2)") {
		t.Errorf("critical-path:\n%s", out)
	}
	js, _ := gtix(t, dir, "critical-path", "--json")
	var chain []ticket.Ticket
	if err := json.Unmarshal([]byte(js), &chain); err != nil || len(chain) != 3 ||
		chain[0].ID != base || chain[1].ID != mid || chain[2].ID != top {
		t.Errorf("json: %v\n%s", err, js)
	}
}

// A ticket put off (labelled for later) that wanted work waits on is still on the path,
// with a note saying so.
func TestCriticalPathNotesPutOffSteps(t *testing.T) {
	dir := repoWithStore(t)
	later := idOf(gtix(t, dir, "create", "someday", "-l", "optional"))
	wanted := idOf(gtix(t, dir, "create", "wanted"))
	gtix(t, dir, "dep", "add", wanted, later)
	if out, _ := gtix(t, dir, "critical-path"); !strings.Contains(out, later) || !strings.Contains(out, "(put off, but wanted work waits on it)") {
		t.Errorf("critical-path:\n%s", out)
	}
}

// next with nothing ready says so, and --json prints null.
func TestNextWhenNothingIsReady(t *testing.T) {
	dir := repoWithStore(t)
	if out, _ := gtix(t, dir, "next"); strings.TrimSpace(out) != "nothing ready" {
		t.Errorf("text: %q", out)
	}
	if out, _ := gtix(t, dir, "next", "--json"); strings.TrimSpace(out) != "null" {
		t.Errorf("json: %q", out)
	}
	// a started ticket is not ready either
	id := idOf(gtix(t, dir, "create", "busy"))
	gtix(t, dir, "start", id)
	if out, _ := gtix(t, dir, "next"); strings.TrimSpace(out) != "nothing ready" {
		t.Errorf("after start: %q", out)
	}
}

// next picks the highest priority, says how many tickets finishing it unblocks, and when
// it ranks a low-priority ticket high because urgent work waits on it, says why.
func TestNextExplainsItsChoice(t *testing.T) {
	dir := repoWithStore(t)
	low := idOf(gtix(t, dir, "create", "groundwork", "-p", "P4"))
	urgent := idOf(gtix(t, dir, "create", "urgent", "-p", "P0"))
	gtix(t, dir, "create", "ordinary", "-p", "P2")
	gtix(t, dir, "dep", "add", urgent, low)
	out, _ := gtix(t, dir, "next")
	if !strings.HasPrefix(out, "P4 "+low) || !strings.Contains(out, "ranked as P0: "+urgent+" waits on it") ||
		!strings.Contains(out, "finishing it unblocks 1 ticket(s)") {
		t.Errorf("next:\n%s", out)
	}
	js, _ := gtix(t, dir, "next", "--json")
	var n ticket.Ticket
	if err := json.Unmarshal([]byte(js), &n); err != nil || n.ID != low {
		t.Errorf("json: %v\n%s", err, js)
	}
}

// When only put-off work or work under a closed epic is ready, next still offers it, with
// a warning.
func TestNextWarnsAboutLeftoverWork(t *testing.T) {
	dir := repoWithStore(t)
	later := idOf(gtix(t, dir, "create", "someday", "-l", "optional"))
	if out, _ := gtix(t, dir, "next"); !strings.HasPrefix(out, "P2 "+later) || !strings.Contains(out, "it is labelled for later") {
		t.Errorf("later:\n%s", out)
	}
	gtix(t, dir, "close", later, "-r", "done")
	epic := idOf(gtix(t, dir, "create", "epic", "-t", "epic"))
	stray := idOf(gtix(t, dir, "create", "leftover", "--parent", epic))
	gtix(t, dir, "close", epic, "-r", "done")
	if out, _ := gtix(t, dir, "next"); !strings.HasPrefix(out, "P2 "+stray) || !strings.Contains(out, "a ticket above it (epic or parent) is closed") {
		t.Errorf("stray:\n%s", out)
	}
}

// next in a scope offers the scope's ticket, not a more urgent one of another scope.
func TestNextStaysInTheScope(t *testing.T) {
	dir := repoWithStore(t)
	gtix(t, dir, "create", "elsewhere", "-p", "P0")
	mine := idOf(gtix(t, dir, "--scope", "feat", "create", "mine", "-p", "P3"))
	if out, _ := gtix(t, dir, "--scope", "feat", "next"); !strings.HasPrefix(out, "P3 "+mine) {
		t.Errorf("next in scope feat:\n%s", out)
	}
	if out, _ := gtix(t, dir, "--scope", "feat", "ready", "--json"); !strings.Contains(out, mine) || strings.Contains(out, "elsewhere") {
		t.Errorf("ready --json in scope feat:\n%s", out)
	}
	if out, _ := gtix(t, dir, "--scope", "nobody", "ready", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("an empty list in json must be an array: %q", out)
	}
}

// importN imports n open tickets, scope sc on each (none if ""), with ids prefix-1..n.
func importN(t *testing.T, dir, prefix, sc string, n int) {
	t.Helper()
	var rows []string
	for i := 1; i <= n; i++ {
		rows = append(rows, fmt.Sprintf(`{"id":"%s-%d","title":"t%d","status":"open","type":"task","priority":2,"scope":%q}`, prefix, i, i, sc))
	}
	file := filepath.Join(t.TempDir(), "in.json")
	os.WriteFile(file, []byte("["+strings.Join(rows, ",")+"]"), 0o644)
	gtix(t, dir, "import", file)
}

// A long list on a branch bound to no scope ends with a hint on stderr: how to start a
// scope while there is none, and the scopes in use once there are some. A short list, a
// list in a scope, -A and --json get no hint.
func TestListSuggestsAScope(t *testing.T) {
	dir := repoWithStore(t)
	importN(t, dir, "aa", "", scopeHintAt)
	if _, hint := gtix(t, dir, "list"); hint != "" {
		t.Errorf("a short list got a hint: %q", hint)
	}
	importN(t, dir, "bb", "", 1)
	_, hint := gtix(t, dir, "list")
	if !strings.Contains(hint, fmt.Sprintf("gtix: %d tickets shown: no scope is bound to this branch.", scopeHintAt+1)) ||
		!strings.Contains(hint, "give its tickets a scope") {
		t.Errorf("hint without scopes: %q", hint)
	}
	importN(t, dir, "cc", "feat", 2)
	if _, hint := gtix(t, dir, "list"); !strings.Contains(hint, "Bind one with `gtix scope <name>`; there are feat (2 open)") {
		t.Errorf("hint with scopes: %q", hint)
	}
	for _, args := range [][]string{{"list", "-A"}, {"list", "--json"}, {"--scope", "feat", "list"}} {
		if _, hint := gtix(t, dir, args...); hint != "" {
			t.Errorf("%v got a hint: %q", args, hint)
		}
	}
}

// scope describes how the scope in effect came about: an unbound branch, one bound to a
// scope or to none, one that inherited its binding, a detached HEAD, GTIX_SCOPE.
func TestScopeDescribesTheBinding(t *testing.T) {
	dir := repoWithStore(t)
	want := func(want string, args ...string) {
		t.Helper()
		if out, _ := gtix(t, dir, append([]string{"scope"}, args...)...); !strings.Contains(out, want) {
			t.Errorf("scope %v: want %q in\n%s", args, want, out)
		}
	}
	want("no scope (branch main is not bound: gtix scope <name>): every ticket is shown")
	gtix(t, dir, "create", "Unscoped work") // made on an unbound branch: no scope
	want("main: scope (unscoped) · 1 open of 1 tickets", "-")
	want("scope (unscoped) (branch main)")
	want("▶ (unscoped)")
	want("main: no scope, every ticket is shown", "--clear")
	want("no scope (branch main is bound to no scope)")
	want("main: scope feat · new scope: no tickets use it yet", "feat")
	want("scope feat (branch main)")
	sh(t, dir, "git", "switch", "-q", "-c", "topic")
	want("scope feat (branch topic, inherited from main)")
	sh(t, dir, "git", "switch", "-q", "--detach")
	want("no scope (detached HEAD)")
	t.Setenv("GTIX_SCOPE", "other")
	want("scope other (GTIX_SCOPE)")
}

// Binding while GTIX_SCOPE is set binds the checked-out branch; on a detached HEAD there
// is no branch to bind, and scope says so.
func TestScopeBindsTheCheckedOutBranch(t *testing.T) {
	dir := repoWithStore(t)
	t.Setenv("GTIX_SCOPE", "other")
	if out, _ := gtix(t, dir, "scope", "feat"); !strings.HasPrefix(out, "main: scope feat") {
		t.Errorf("bind under GTIX_SCOPE: %q", out)
	}
	t.Setenv("GTIX_SCOPE", "")
	if out, _ := gtix(t, dir, "scope"); !strings.Contains(out, "scope feat (branch main)") {
		t.Errorf("the binding must be on main:\n%s", out)
	}
	sh(t, dir, "git", "switch", "-q", "--detach")
	t.Setenv("GTIX_SCOPE", "other")
	if _, _, err := gtixErr(t, dir, "scope", "feat"); err == nil || !strings.Contains(err.Error(), "not on a branch") {
		t.Errorf("bind on a detached HEAD: %v", err)
	}
}
