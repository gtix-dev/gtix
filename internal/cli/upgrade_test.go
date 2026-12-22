package cli

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/selfupdate"
)

// gtix upgrade, by the way this gtix was installed, against a fake proxy; the release download
// and its checks are tested in selfupdate.
func TestUpgrade(t *testing.T) {
	latest := "v0.3.0"
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"Version":"` + latest + `"}`))
	}))
	defer proxy.Close()
	dir := t.TempDir()
	exe := filepath.Join(dir, "gtix")
	if err := os.WriteFile(exe, []byte("old gtix"), 0o755); err != nil {
		t.Fatal(err)
	}
	var info *debug.BuildInfo
	fetched, installed := 0, 0
	var fetchErr error
	saved := []any{newChecker, upgradeExe, buildInfo, fetchRelease, goInstallCmd, Version}
	t.Cleanup(func() {
		newChecker = saved[0].(func() *selfupdate.Checker)
		upgradeExe = saved[1].(func() (string, error))
		buildInfo = saved[2].(func() (*debug.BuildInfo, bool))
		fetchRelease = saved[3].(func(context.Context, string) ([]byte, error))
		goInstallCmd = saved[4].(func(context.Context, string, string) *exec.Cmd)
		Version = saved[5].(string)
	})
	newChecker = func() *selfupdate.Checker {
		return &selfupdate.Checker{Proxy: proxy.URL, Module: "gtix.dev", Client: proxy.Client()}
	}
	upgradeExe = func() (string, error) { return exe, nil }
	buildInfo = func() (*debug.BuildInfo, bool) { return info, info != nil }
	fetchRelease = func(_ context.Context, v string) ([]byte, error) {
		fetched++
		if fetchErr != nil {
			return nil, fetchErr
		}
		return []byte("gtix " + v), nil
	}
	goInstallCmd = func(_ context.Context, d, v string) *exec.Cmd {
		installed++
		return exec.Command("sh", "-c", `printf "gtix $1" > "$2/gtix"`, "sh", v, d)
	}
	t.Setenv("PATH", filepath.Dir(must(exec.LookPath("sh")))+string(os.PathListSeparator)+fakeGo(t))
	build := func(version, sum string, settings ...string) *debug.BuildInfo {
		bi := &debug.BuildInfo{Main: debug.Module{Path: "gtix.dev", Version: version, Sum: sum}}
		for i := 0; i < len(settings); i += 2 {
			bi.Settings = append(bi.Settings, debug.BuildSetting{Key: settings[i], Value: settings[i+1]})
		}
		return bi
	}
	release := build("v0.2.0", "", "-trimpath", "true", "vcs", "git", "vcs.modified", "false")
	read := func() string { b, _ := os.ReadFile(exe); return string(b) }
	ctx := context.Background()

	// a release: replaced by the verified download
	info, Version = release, "v0.2.0"
	msg, err := upgrade(ctx)
	if err != nil || read() != "gtix v0.3.0" || !strings.Contains(msg, "upgraded from v0.2.0 to v0.3.0") {
		t.Fatalf("a release: %q, %v, binary %q", msg, err, read())
	}
	// up to date: nothing fetched
	Version, fetched = "v0.3.0", 0
	if msg, err := upgrade(ctx); err != nil || fetched != 0 || !strings.Contains(msg, "is the latest release") {
		t.Fatalf("up to date: %q, %v, fetched %d", msg, err, fetched)
	}
	// newer than the proxy's latest: never a downgrade
	Version = "v0.4.0"
	if msg, err := upgrade(ctx); err != nil || fetched != 0 || !strings.Contains(msg, "is the latest release") {
		t.Fatalf("newer than latest: %q, %v, fetched %d", msg, err, fetched)
	}
	// a download that does not verify: the binary is kept
	Version = "v0.2.0"
	if err := os.WriteFile(exe, []byte("old gtix"), 0o755); err != nil {
		t.Fatal(err)
	}
	fetchErr = errors.New("signature: does not verify")
	if _, err := upgrade(ctx); err == nil || read() != "old gtix" {
		t.Fatalf("a refused download: %v, binary %q", err, read())
	}
	fetchErr = nil
	// unsigned yet: the command says to try later
	fetchErr = selfupdate.ErrUnsigned
	cmd := upgradeCmd()
	cmd.SetArgs([]string{})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "try again later") {
		t.Fatalf("unsigned: %v", err)
	}
	fetchErr = nil

	// go install: built again into this gtix's folder
	info, fetched = build("v0.2.0", "h1:abc="), 0
	if msg, err := upgrade(ctx); err != nil || installed != 1 || fetched != 0 || read() != "gtix v0.3.0" || !strings.Contains(msg, "go install") {
		t.Fatalf("go install: %q, %v, installed %d, binary %q", msg, err, installed, read())
	}
	// homebrew, a development build, no build information: advice, nothing changed
	if err := os.WriteFile(exe, []byte("old gtix"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		info    *debug.BuildInfo
		version string
		want    string
	}{
		"development":                  {build("v0.2.1-0.2026-37ae48a+dirty", "", "vcs.modified", "true"), "v0.2.0-8-g37ae48a", "go install gtix.dev/gtix@v0.3.0"},
		"no info":                      {nil, "v0.2.0", "not a release build"},
		"a release labelled otherwise": {release, "dev", "not a release build"},
	} {
		info, Version = c.info, c.version
		if msg, err := upgrade(ctx); err != nil || !strings.Contains(msg, c.want) || read() != "old gtix" || fetched != 0 {
			t.Errorf("%s: %q, %v, binary %q", name, msg, err, read())
		}
	}
	brew := filepath.Join(dir, "Cellar", "gtix")
	if err := os.MkdirAll(brew, 0o755); err != nil {
		t.Fatal(err)
	}
	exe = filepath.Join(brew, "gtix")
	if err := os.WriteFile(exe, []byte("old gtix"), 0o755); err != nil {
		t.Fatal(err)
	}
	info, Version = release, "v0.2.0"
	if msg, err := upgrade(ctx); err != nil || !strings.Contains(msg, "brew upgrade gtix") || read() != "old gtix" || fetched != 0 {
		t.Fatalf("homebrew: %q, %v", msg, err)
	}
	// the update check never runs after an upgrade (its notice would name the old version)
	savedTerm := stderrTerminal
	defer func() { stderrTerminal = savedTerm }()
	stderrTerminal = func() bool { return true }
	t.Setenv("CI", "")
	t.Setenv("GTIX_NO_UPDATE_CHECK", "")
	if !updateCheckWanted(listCmd()) {
		t.Fatal("the update check does not run after gtix list here: the test proves nothing")
	}
	if updateCheckWanted(upgradeCmd()) {
		t.Fatal("the update check runs after gtix upgrade")
	}

	// the monitor's U U: only for a gtix that upgrade replaces; afterwards no notice of the
	// release it installed
	if selfUpgradable() { // Homebrew
		t.Fatal("a Homebrew gtix is self-upgradable")
	}
	exe = filepath.Join(dir, "gtix")
	if !selfUpgradable() {
		t.Fatal("a release gtix is not self-upgradable")
	}
	info = build("v0.2.1-0.2026-37ae48a+dirty", "", "vcs.modified", "true")
	if selfUpgradable() {
		t.Fatal("a development build is self-upgradable")
	}
	info = release
	cache := filepath.Join(t.TempDir(), "update.json")
	stamp := time.Now().UTC().Format(time.RFC3339)
	if err := os.WriteFile(cache, []byte(`{"checked":"`+stamp+`","latest":"v0.3.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	newChecker = func() *selfupdate.Checker {
		return &selfupdate.Checker{Proxy: proxy.URL, Module: "gtix.dev", Client: proxy.Client(), CacheFile: cache, Now: time.Now}
	}
	defer upgradedHere.Store(false)
	if got := afterCommand(listCmd()); got != "v0.3.0" {
		t.Fatalf("before the upgrade, the notice names %q", got)
	}
	// the monitor's check now: the proxy's answer, cached for the notice
	latest = "v0.3.1"
	if got, err := checkNow(ctx); err != nil || got != "v0.3.1" || !strings.Contains(must(string(must2(os.ReadFile(cache))), nil), `"latest":"v0.3.1"`) {
		t.Fatalf("check now: %q, %v", got, err)
	}
	// on an empty cache it records only the release: the daily check still runs (and reads
	// gtix.updateCheck) at the next command
	empty := filepath.Join(t.TempDir(), "update.json")
	c := &selfupdate.Checker{CacheFile: empty, Now: time.Now}
	c.Remember("v0.3.1")
	if s := c.Load(); s.Latest != "v0.3.1" || !s.Checked.IsZero() || !c.Due(s) {
		t.Fatalf("remembered on an empty cache: %+v", s)
	}
	latest = "v0.2.0"
	if got, err := checkNow(ctx); err != nil || got != "" {
		t.Fatalf("check now, an older latest: %q, %v", got, err)
	}
	latest = "v0.3.0"
	if _, err := checkNow(ctx); err != nil {
		t.Fatal(err)
	}
	if msg, err := monitorUpgrade(ctx); err != nil || !upgradedHere.Load() {
		t.Fatalf("the monitor's upgrade: %q, %v", msg, err)
	}
	if got := afterCommand(listCmd()); got != "" {
		t.Fatalf("after the monitor upgraded gtix, the notice names %q", got)
	}
}

// fakeGo is a folder with a go command, for exec.LookPath.
func fakeGo(t *testing.T) string {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "go"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

func must(s string, err error) string {
	if err != nil {
		panic(err)
	}
	return s
}

func must2(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}
