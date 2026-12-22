package cli

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/monitor"
)

// gtix mon takes its settings from git config gtix.monitor.* (the repository's first), a
// flag before them; the Settings screen saves to the global git config and says when the
// repository's own config would win.
func TestMonitorSettingsFromGitConfig(t *testing.T) {
	dir := repoWithStore(t)
	t.Chdir(dir)
	sh(t, dir, "git", "config", "--global", "gtix.monitor.stale", "7d")
	sh(t, dir, "git", "config", "--global", "gtix.monitor.layout", "tabs")
	sh(t, dir, "git", "config", "--local", "gtix.monitor.layout", "dashboard")
	c := monCmd()
	var o monitor.Options
	monitorSettings(c, &o)
	if o.Stale != 7*24*time.Hour || o.Layout != "dashboard" || o.HideFinishedScopes != monitor.DefaultHideFinishedScopes {
		t.Fatalf("%+v", o)
	}
	c = monCmd()
	if err := c.Flags().Set("stale", "48h"); err != nil {
		t.Fatal(err)
	}
	o = monitor.Options{Stale: 48 * time.Hour} // as the flag set it
	monitorSettings(c, &o)
	if o.Stale != 48*time.Hour {
		t.Fatalf("the flag lost: %v", o.Stale)
	}
	if err := o.Save("sync", "5m"); err != nil {
		t.Fatal(err)
	}
	global, _ := os.ReadFile(os.Getenv("GIT_CONFIG_GLOBAL"))
	if !strings.Contains(string(global), "sync = 5m") {
		t.Fatalf("not in the global config:\n%s", global)
	}
	if err := o.Save("layout", "tabs"); err == nil || !strings.Contains(err.Error(), "gtix.monitor.layout = dashboard") {
		t.Fatalf("a local value that wins: %v", err)
	}
	t.Setenv("PATH", t.TempDir()) // no git: the reason is given
	if err := o.Save("sync", "1m"); err == nil || !strings.Contains(err.Error(), "not saved: ") || strings.HasSuffix(err.Error(), ": ") {
		t.Fatalf("without git: %v", err)
	}
}

// A git config that cannot be read is named, not taken for settings not set.
func TestMonitorSettingsFromABrokenConfig(t *testing.T) {
	dir := repoWithStore(t)
	t.Chdir(dir)
	if err := os.WriteFile(os.Getenv("GIT_CONFIG_GLOBAL"), []byte("[broken\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = w
	var o monitor.Options
	monitorSettings(monCmd(), &o)
	os.Stderr = stderr
	w.Close()
	out, _ := io.ReadAll(r)
	if !strings.Contains(string(out), "settings not read") {
		t.Fatalf("stderr: %q", out)
	}
}
