package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// exportPlan fills a store with an epic and a scoped child, a dependency, labels, a handoff,
// a log note and a closed ticket, and returns their ids.
func exportPlan(t *testing.T, dir string) (epic, child, dep, done string) {
	t.Helper()
	id := func(o, _ string) string { return strings.TrimSpace(o) }
	epic = id(gtix(t, dir, "create", "Parser", "-t", "epic", "-p", "P1"))
	dep = id(gtix(t, dir, "create", "Lexer", "-l", "parser,m1", "--scope", "feat", "--acceptance", "- tokens, all of them"))
	child = id(gtix(t, dir, "create", "Grammar", "--parent", epic, "--dep", dep, "--scope", "feat",
		"-d", "line one\nline two, \"quoted\""))
	done = id(gtix(t, dir, "create", "Old idea"))
	gtix(t, dir, "start", dep)
	gtix(t, dir, "log", dep, "half of it", "-k", "progress")
	gtix(t, dir, "handoff", dep, "--done", "idents", "--remaining", "numbers")
	gtix(t, dir, "close", done, "-r", "not needed")
	return
}

// export → import into an empty store → export gives the same JSON: every field and every
// log entry (handoffs included) survives the round trip.
func TestExportJSONRoundTripsThroughImport(t *testing.T) {
	src := repoWithStore(t)
	_, _, dep, _ := exportPlan(t, src)
	file := filepath.Join(t.TempDir(), "all.json")
	gtix(t, src, "export", "-A", "-c", "-o", file)
	first, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var recs []struct {
		ID  string            `json:"id"`
		Log []json.RawMessage `json:"log"`
	}
	if err := json.Unmarshal(first, &recs); err != nil || len(recs) != 4 {
		t.Fatalf("want 4 tickets: %v\n%s", err, first)
	}
	for _, r := range recs {
		if r.ID == dep && (len(r.Log) < 4 || !strings.Contains(string(first), `"remaining": [`)) {
			t.Fatalf("the log of %s is not whole: %d entries", dep, len(r.Log))
		}
	}

	dst := repoWithStore(t)
	gtix(t, dst, "import", file)
	again, _ := gtix(t, dst, "export", "-A", "-c")
	if again != string(first) {
		t.Fatalf("the round trip changed the export:\n--- before\n%s\n--- after\n%s", first, again)
	}
}

// export takes the tickets of the scope like list (closed ones only with -c, every scope
// with -A), writes -o files instead of stdout, and names the HTML page after the repository.
func TestExportScopeClosedAndOutput(t *testing.T) {
	dir := repoWithStore(t)
	epic, child, dep, done := exportPlan(t, dir)
	ids := func(out string) map[string]bool {
		var recs []struct{ ID string }
		if err := json.Unmarshal([]byte(out), &recs); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		m := map[string]bool{}
		for _, r := range recs {
			m[r.ID] = true
		}
		return m
	}
	if got := ids(first(gtix(t, dir, "export", "--scope", "feat"))); len(got) != 2 || !got[child] || !got[dep] {
		t.Fatalf("--scope feat exported %v", got)
	}
	if got := ids(first(gtix(t, dir, "export", "-A"))); len(got) != 3 || got[done] || !got[epic] {
		t.Fatalf("-A without -c exported %v", got)
	}
	if got := ids(first(gtix(t, dir, "export", "-A", "-c"))); !got[done] {
		t.Fatalf("-c left out the closed ticket: %v", got)
	}

	page := filepath.Join(t.TempDir(), "board.html")
	out, errOut := gtix(t, dir, "export", "-A", "-f", "html", "-o", page, "--scope", "feat")
	if out != "" || !strings.Contains(errOut, "exported 3 ticket(s)") {
		t.Fatalf("-o wrote to stdout %q, said %q", out, errOut)
	}
	html, _ := os.ReadFile(page)
	if !strings.Contains(string(html), "<title>"+filepath.Base(dir)+" tickets</title>") || !strings.Contains(string(html), `id="t-`+child+`"`) {
		t.Fatalf("page:\n%s", html)
	}

	// in the scope the parent epic is not on the page: it is named, not linked
	scoped, _ := gtix(t, dir, "export", "-f", "html", "--scope", "feat")
	if strings.Contains(scoped, `href="#t-`+epic+`"`) || !strings.Contains(scoped, `<span class="id">`+epic+`</span> Parser <span class="muted">◇unscoped</span>`) {
		t.Fatalf("the epic outside the scope:\n%s", scoped)
	}
	if _, _, err := gtixErr(t, dir, "export", "--format", "csv"); err == nil {
		t.Fatal("csv is no export format any more")
	}
	md, _ := gtix(t, dir, "export", "--scope", "feat", "--format", "md")
	if !strings.Contains(md, "scope feat, 2 ticket(s)") || !strings.Contains(md, "## Blocked (1)") {
		t.Fatalf("md:\n%s", md)
	}
	if _, _, err := gtixErr(t, dir, "export", "-f", "yaml"); err == nil {
		t.Fatal("an unknown format was accepted")
	}
}
