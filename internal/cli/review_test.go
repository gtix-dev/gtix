package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
