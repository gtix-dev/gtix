package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gtix.dev/internal/ticket"
)

func repoWithStore(t *testing.T) string {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(cfg, []byte("[user]\n\tname = tester\n\temail = t@example.invalid\n[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GTIX_DIR", "")
	t.Setenv("GTIX_SCOPE", "")
	dir := t.TempDir()
	sh(t, dir, "git", "init", "-q")
	sh(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "code")
	gtix(t, dir, "init")
	return dir
}

// A bad ticket in an import file writes nothing at all.
func TestImportChecksTheWholeFileFirst(t *testing.T) {
	dir := repoWithStore(t)
	file := filepath.Join(t.TempDir(), "in.json")
	os.WriteFile(file, []byte(`[
	 {"id":"imp-1","title":"one","status":"open","type":"task","priority":2,"log":[]},
	 {"id":"imp-2","title":"two","status":"open","type":"task","priority":2},
	 {"id":"imp-3","title":"three","status":"open","type":"nonsense","priority":2}]`), 0o644)
	if _, _, err := gtixErr(t, dir, "import", file); err == nil || !strings.Contains(err.Error(), "nonsense") {
		t.Fatalf("want a refusal of the bad type, got %v", err)
	}
	out, _ := gtix(t, dir, "list", "-A")
	if strings.Contains(out, "imp-") {
		t.Fatalf("a refused import wrote tickets:\n%s", out)
	}
	for _, bad := range []string{`"priority":99`, `"scope":"has space"`, `"created":"9999-01-01T00:00:00Z"`, `"parent":"imp-9"`} {
		os.WriteFile(file, []byte(`[{"id":"imp-9","title":"x","status":"open","type":"task",`+bad+`}]`), 0o644)
		if _, _, err := gtixErr(t, dir, "import", file); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	os.WriteFile(file, []byte(`[{"id":"imp-1","title":"one \u001b[31mred","status":"open","type":"task","priority":2}]`), 0o644)
	gtix(t, dir, "import", file)
	if out, _ := gtix(t, dir, "show", "imp-1"); strings.Contains(out, "\x1b[31m") {
		t.Fatal("an imported escape sequence reaches the terminal")
	}
}

func TestRenameMovesTheTicketAndItsReferences(t *testing.T) {
	dir := repoWithStore(t)
	epic, _ := gtix(t, dir, "create", "epic", "-t", "epic")
	epic = strings.TrimSpace(epic)
	child, _ := gtix(t, dir, "create", "child", "--parent", epic)
	child = strings.TrimSpace(child)
	gtix(t, dir, "rename", epic, "gt-epic")
	if out, _ := gtix(t, dir, "show", child); !strings.Contains(out, "gt-epic") {
		t.Fatalf("the child does not point at the new id:\n%s", out)
	}
	if out, _ := gtix(t, dir, "show", "gt-epic"); !strings.Contains(out, "renamed from "+epic) {
		t.Fatalf("the log does not say it was renamed:\n%s", out)
	}
	if _, _, err := gtixErr(t, dir, "update", "gt-epic", "--parent", child); err == nil {
		t.Fatal("a parent cycle was accepted")
	}
	if _, _, err := gtixErr(t, dir, "update", child, "--parent", child); err == nil {
		t.Fatal("a ticket became its own parent")
	}
}

// EDITOR may carry arguments, as for git ("code -w").
func TestEditorWithArguments(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	dir := repoWithStore(t)
	id, _ := gtix(t, dir, "create", "old title")
	id = strings.TrimSpace(id)
	script := filepath.Join(t.TempDir(), "ed")
	os.WriteFile(script, []byte("#!/bin/sh\n[ \"$1\" = --wait ] || exit 3\nsed -i.bak 's/old title/new title/' \"$2\" && rm -f \"$2.bak\"\n"), 0o755)
	t.Setenv("EDITOR", script+" --wait")
	gtix(t, dir, "edit", id)
	if out, _ := gtix(t, dir, "show", id); !strings.Contains(out, "new title") {
		t.Fatalf("edit not saved:\n%s", out)
	}
}

// check lists the warnings with the commands that fix them, as text and JSON, and exits
// with 1 only when it found something.
func TestCheckListsIssuesWithFixes(t *testing.T) {
	dir := repoWithStore(t)
	if out, _, err := gtixErr(t, dir, "check"); err != nil || !strings.Contains(out, "no issues") {
		t.Fatalf("empty store: %v %q", err, out)
	}
	id := func(out string) string { return strings.TrimSpace(out) }
	epic := id(first(gtix(t, dir, "create", "epic", "-t", "epic")))
	child := id(first(gtix(t, dir, "create", "child", "--parent", epic)))
	p1 := id(first(gtix(t, dir, "create", "urgent", "-p", "P1")))
	p4 := id(first(gtix(t, dir, "create", "someday", "-p", "P4")))
	gtix(t, dir, "dep", "add", p1, p4)
	gtix(t, dir, "close", epic, "-r", "done")

	out, _, err := gtixErr(t, dir, "check")
	if !errors.Is(err, errFound) {
		t.Fatalf("check found something: exit 1 (%v)", err)
	}
	for _, want := range []string{"[closed-parent] " + epic + " (epic)", "directly under it: " + child, "gtix.dev reopen " + epic,
		"[priority-inversion] " + p1, "gtix.dev update " + p4 + " -p P1", "gtix.dev dep rm " + p1 + " " + p4} {
		if !strings.Contains(out, want) {
			t.Errorf("check output lacks %q:\n%s", want, out)
		}
	}
	js, _, _ := gtixErr(t, dir, "check", "--json")
	var issues []ticket.Issue
	if err := json.Unmarshal([]byte(js), &issues); err != nil || len(issues) != 2 {
		t.Fatalf("json: %v %d\n%s", err, len(issues), js)
	}

	// an applied fix clears it; a label puts work off, and the fix takes it up again
	gtix(t, dir, "update", p4, "-l", "x,optional")
	js, _, _ = gtixErr(t, dir, "check", "--json")
	json.Unmarshal([]byte(js), &issues)
	var fix string
	for _, is := range issues {
		if is.Kind == ticket.IssueWaitsOnLater {
			fix = is.Fixes[0]
		}
	}
	if fix != "gtix.dev undefer "+p4+` -r "<why it is wanted now>"` {
		t.Fatalf("take-up fix = %q", fix)
	}
	gtix(t, dir, "reopen", epic)
	gtix(t, dir, "undefer", p4, "-r", "wanted now")
	gtix(t, dir, "dep", "rm", p1, p4)
	if out, _, err := gtixErr(t, dir, "check"); err != nil || !strings.Contains(out, "no issues") {
		t.Fatalf("after the fixes: %v\n%s", err, out)
	}
}
