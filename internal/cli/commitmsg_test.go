package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Each change commits to the ticket branch with a message that says what and by whom.
func TestCommitMessages(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(cfg, []byte("[user]\n\tname = tester\n\temail = t@example.invalid\n[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GTIX_DIR", "")
	t.Setenv("GTIX_SCOPE", "")
	t.Setenv("GTIX_ACTOR", "ann")
	dir := t.TempDir()
	sh(t, dir, "git", "init", "-q")
	sh(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "code")
	gtix(t, dir, "init")
	out, _ := gtix(t, dir, "create", "first")
	id := strings.TrimSpace(out)
	gtix(t, dir, "log", id, "progress")
	gtix(t, dir, "handoff", id, "--done", "a")
	gtix(t, dir, "close", id, "--reason", "done")
	gtix(t, dir, "rename", id, "gt-moved")
	cmd := exec.Command("git", "-C", filepath.Join(dir, ".git", "gtix"), "log", "--format=%s")
	got, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"gtix: rename " + id + " to gt-moved by ann", "gtix: close " + id + " by ann",
		"gtix: handoff " + id + " by ann", "gtix: log " + id + " by ann", "gtix: create " + id + " by ann"}
	if lines := strings.Split(strings.TrimSpace(string(got)), "\n"); len(lines) < len(want) || strings.Join(lines[:len(want)], "\n") != strings.Join(want, "\n") {
		t.Fatalf("commits:\n%s\nwant first:\n%s", got, strings.Join(want, "\n"))
	}
}
