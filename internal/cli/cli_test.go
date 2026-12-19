package cli

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// rrplan runs the CLI in dir and returns stdout and stderr; it fails the test on an error.
func rrplan(t *testing.T, dir string, args ...string) (string, string) {
	t.Helper()
	o, e, err := rrplanErr(t, dir, args...)
	if err != nil {
		t.Fatalf("rrplan %v: %v\n%s", args, err, e)
	}
	return o, e
}

func rrplanErr(t *testing.T, dir string, args ...string) (string, string, error) {
	t.Helper()
	t.Chdir(dir)
	outR, outW, _ := os.Pipe()
	errR, errW, _ := os.Pipe()
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outW, errW
	root := Root()
	root.SetArgs(args)
	err := root.Execute()
	os.Stdout, os.Stderr = stdout, stderr
	outW.Close()
	errW.Close()
	o, _ := io.ReadAll(outR)
	e, _ := io.ReadAll(errR)
	return string(o), string(e), err
}

func sh(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
}

func TestScopesFilterCreateAndInherit(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(cfg, []byte("[user]\n\tname = tester\n\temail = t@example.invalid\n[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("RRPLAN_DIR", "")
	t.Setenv("RRPLAN_SCOPE", "")
	dir := t.TempDir()
	sh(t, dir, "git", "init", "-q")
	sh(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "code")
	rrplan(t, dir, "init")
	id := func(out string) string {
		t.Helper()
		if strings.TrimSpace(out) != strings.Fields(out)[0] {
			t.Fatalf("create must print the bare id: %q", out)
		}
		return strings.TrimSpace(out)
	}

	chore := id(first(rrplan(t, dir, "create", "Unscoped chore")))
	sh(t, dir, "git", "switch", "-q", "-c", "feature1-base")
	if out, _ := rrplan(t, dir, "scope", "feature1"); !strings.Contains(out, "new scope: no tickets use it yet") {
		t.Errorf("binding a new name must say so: %q", out)
	}
	epic := id(first(rrplan(t, dir, "create", "Epic", "-t", "epic")))
	other := id(first(rrplan(t, dir, "--scope", "feature2", "create", "Other team's API")))
	t.Setenv("RRPLAN_SCOPE", "feature2") // working in feature2, but a child joins its parent's scope
	child := id(first(rrplan(t, dir, "create", "Child", "--parent", epic, "--dep", other)))
	t.Setenv("RRPLAN_SCOPE", "")
	explicit := id(first(rrplan(t, dir, "--scope", "feature2", "create", "Explicit", "--parent", epic)))

	list, _ := rrplan(t, dir, "list")
	if !strings.Contains(list, epic) || !strings.Contains(list, child) || strings.Contains(list, chore) || strings.Contains(list, other) || strings.Contains(list, explicit) {
		t.Errorf("list in feature1 (the child joins its parent's scope):\n%s", list)
	}
	all, _ := rrplan(t, dir, "list", "-A")
	if !strings.Contains(all, chore) || !strings.Contains(all, other+" [open] Other team's API  ◇feature2") {
		t.Errorf("list -A:\n%s", all)
	}
	if blocked, _ := rrplan(t, dir, "blocked"); !strings.Contains(blocked, "waits on "+other) || !strings.Contains(blocked, "◇feature2") {
		t.Errorf("blocked must show the other scope's dependency:\n%s", blocked)
	}

	sh(t, dir, "git", "switch", "-q", "-c", "feature1-topic")
	next, note := rrplan(t, dir, "ready")
	if !strings.Contains(note, "joins scope feature1 (inherited from feature1-base)") || strings.Contains(next, chore) {
		t.Errorf("topic branch: %q\n%s", note, next)
	}
	if _, note := rrplan(t, dir, "ready"); note != "" {
		t.Errorf("inheritance must be reported once: %q", note)
	}
	if out, _ := rrplan(t, dir, "scope", "featur1"); !strings.Contains(out, "in use: feature1, feature2") {
		t.Errorf("a typo must show the names in use: %q", out)
	}
	rrplan(t, dir, "scope", "feature1")
	scopes, _ := rrplan(t, dir, "scope")
	if !strings.Contains(scopes, "scope feature1 (branch feature1-topic)") || !strings.Contains(scopes, "(unscoped)") {
		t.Errorf("scope:\n%s", scopes)
	}
	rrplan(t, dir, "update", child, "--set-scope", "feature2")
	if list, _ := rrplan(t, dir, "list"); strings.Contains(list, child) {
		t.Errorf("moved ticket still listed:\n%s", list)
	}
	rrplan(t, dir, "scope", "--clear")
	if list, _ := rrplan(t, dir, "list"); !strings.Contains(list, chore) {
		t.Errorf("cleared scope must show everything:\n%s", list)
	}
	var b bytes.Buffer
	cmd := exec.Command("git", "status", "--porcelain")
	cmd.Dir, cmd.Stdout = dir, &b
	if cmd.Run(); b.Len() != 0 {
		t.Errorf("scopes touched the work tree: %s", b.String())
	}
}

func first(out, _ string) string { return out }

func TestEditRefusesToOverwriteAConcurrentChange(t *testing.T) {
	t.Setenv("RRPLAN_SCOPE", "")
	store := t.TempDir()
	t.Setenv("RRPLAN_DIR", store)
	dir := t.TempDir()
	rrplan(t, dir, "init", "--dir", store)
	id := strings.TrimSpace(first(rrplan(t, dir, "create", "Original")))
	// the "editor" changes the title, while somebody else updates the ticket meanwhile
	editor := filepath.Join(t.TempDir(), "editor.sh")
	script := "#!/bin/sh\nsed -i 's/^title: .*/title: Mine/' \"$1\"\n" +
		"sed -i 's/^updated: .*/updated: 2031-01-01T00:00:00Z/' '" + filepath.Join(store, "tickets", id+".md") + "'\n"
	os.WriteFile(editor, []byte(script), 0o755)
	t.Setenv("EDITOR", editor)
	_, _, err := rrplanErr(t, dir, "edit", id)
	if err == nil || !strings.Contains(err.Error(), "changed while you were editing; nothing saved, your edit is in") {
		t.Fatalf("edit must refuse: %v", err)
	}
	keep := strings.TrimSpace(err.Error()[strings.LastIndex(err.Error(), " ")+1:])
	if data, err := os.ReadFile(keep); err != nil || !strings.Contains(string(data), "title: Mine") {
		t.Errorf("the edit must be kept in %s: %v", keep, err)
	}
	if show, _ := rrplan(t, dir, "show", id); !strings.Contains(show, "Original") {
		t.Errorf("the concurrent version must stay:\n%s", show)
	}
	// without a concurrent change the edit is saved
	editor2 := filepath.Join(t.TempDir(), "editor2.sh")
	os.WriteFile(editor2, []byte("#!/bin/sh\nsed -i 's/^title: .*/title: Saved/' \"$1\"\n"), 0o755)
	t.Setenv("EDITOR", editor2)
	rrplan(t, dir, "edit", id)
	if show, _ := rrplan(t, dir, "show", id); !strings.Contains(show, "Saved") {
		t.Errorf("edit not saved:\n%s", show)
	}
}
