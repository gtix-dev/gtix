package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/monitor"
	"gtix.dev/internal/selfupdate"
	"gtix.dev/internal/store"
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

// The update check's setting is gtix.updateCheck, read as git's boolean (as every command
// reads it): an invalid value leaves it on; saving the value the repository already has is no
// conflict; a save also tells the cache at once.
func TestMonitorUpdateCheckSetting(t *testing.T) {
	dir := repoWithStore(t)
	t.Chdir(dir)
	t.Setenv("GTIX_NO_UPDATE_CHECK", "")
	t.Setenv("CI", "")
	cache := filepath.Join(t.TempDir(), "update.json")
	saved := newChecker
	t.Cleanup(func() { newChecker = saved })
	newChecker = func() *selfupdate.Checker { return &selfupdate.Checker{CacheFile: cache, Now: time.Now} }
	read := func() monitor.Options {
		var o monitor.Options
		monitorSettings(monCmd(), &o)
		return o
	}
	for value, off := range map[string]bool{"no": true, "0": true, "false": true, "maybe": false, "2": false, "yes": false} {
		sh(t, dir, "git", "config", "--global", "gtix.updateCheck", value)
		if o := read(); o.NoUpdateCheck != off {
			t.Errorf("gtix.updateCheck %q: off %v", value, o.NoUpdateCheck)
		}
	}
	sh(t, dir, "git", "config", "--local", "gtix.updateCheck", "false")
	o := read()
	if err := o.Save("updateCheck", "off"); err != nil {
		t.Fatalf("saving what the repository has: %v", err)
	}
	if !newChecker().Load().Off {
		t.Fatal("the cache was not told")
	}
	if err := o.Save("updateCheck", "on"); err == nil || !strings.Contains(err.Error(), "gtix.updateCheck = false") {
		t.Fatalf("a local value that wins: %v", err)
	}
	sh(t, dir, "git", "config", "--local", "gtix.updateCheck", "yes") // git's way of saying on
	if err := o.Save("updateCheck", "on"); err != nil || newChecker().Load().Off {
		t.Fatalf("saving on where the repository says yes: %v", err)
	}
}

// Squash on sync is gtix.squash, read as sync reads it (git's booleans; anything else leaves
// it on), saved for every repository, and what sync then does.
func TestMonitorSquashSetting(t *testing.T) {
	dir := repoWithStore(t)
	t.Chdir(dir)
	read := func() monitor.Options {
		var o monitor.Options
		monitorSettings(monCmd(), &o)
		return o
	}
	if o := read(); o.NoSquash || !store.SquashOn(dir) {
		t.Fatal("not on by default")
	}
	for value, off := range map[string]bool{"no": true, "off": true, "false": true, "maybe": false, "yes": false} {
		sh(t, dir, "git", "config", "--global", "gtix.squash", value)
		if o := read(); o.NoSquash != off || store.SquashOn(dir) == off {
			t.Errorf("gtix.squash %q: off %v, sync squashes %v", value, o.NoSquash, store.SquashOn(dir))
		}
	}
	o := read()
	if err := o.Save("squash", "off"); err != nil || store.SquashOn(dir) {
		t.Fatalf("saved off: %v, sync squashes %v", err, store.SquashOn(dir))
	}
	if err := o.Save("squash", "on"); err != nil || !store.SquashOn(dir) {
		t.Fatalf("saved on: %v", err)
	}
}
