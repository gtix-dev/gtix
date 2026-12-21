package coderepo

import (
	"os"
	"path/filepath"
	"testing"
)

// Actor is $GTIX_ACTOR, else git's user.name, else $USER, else "unknown".
func TestActor(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(cfg, []byte("[user]\n\tname = tester\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Chdir(t.TempDir())
	t.Setenv("USER", "login")
	t.Setenv("GTIX_ACTOR", "agent-7")
	if got := Actor(); got != "agent-7" {
		t.Fatalf("GTIX_ACTOR: %q", got)
	}
	t.Setenv("GTIX_ACTOR", "")
	if got := Actor(); got != "tester" {
		t.Fatalf("git user.name: %q", got)
	}
	empty := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(empty, nil, 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	if got := Actor(); got != "login" {
		t.Fatalf("USER: %q", got)
	}
	t.Setenv("USER", "")
	if got := Actor(); got != "unknown" {
		t.Fatalf("fallback: %q", got)
	}
}
