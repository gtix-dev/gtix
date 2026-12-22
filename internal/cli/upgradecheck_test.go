package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"gtix.dev/internal/selfupdate"
)

// The update check runs only for a person at a terminal, with a release build, at most once
// a day and in the background; git config or the environment switch it off; the background
// command caches the proxy's answer.
func TestUpdateCheck(t *testing.T) {
	proxyAsked := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyAsked++
		_, _ = w.Write([]byte(`{"Version":"v0.3.0"}`))
	}))
	defer proxy.Close()
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	cache := filepath.Join(t.TempDir(), "update.json")
	checker := func() *selfupdate.Checker {
		return &selfupdate.Checker{Proxy: proxy.URL, Module: "gtix.dev", CacheFile: cache, Client: proxy.Client(), Now: func() time.Time { return now }}
	}
	started, terminal := 0, true
	defer func(c func() *selfupdate.Checker, s func() error, term func() bool, v string, j bool) {
		newChecker, startCheck, stderrTerminal, Version, jsonOut = c, s, term, v, j
	}(newChecker, startCheck, stderrTerminal, Version, jsonOut)
	newChecker, startCheck, stderrTerminal = checker, func() error { started++; return nil }, func() bool { return terminal }
	Version, jsonOut = "v0.2.0", false
	t.Chdir(t.TempDir())                                                   // no repository's git config
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig")) // nor the user's
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("CI", "")
	t.Setenv("GTIX_NO_UPDATE_CHECK", "")
	list := &cobra.Command{Use: "list", Run: func(*cobra.Command, []string) {}}

	// off: none of these checks, reads git config or starts anything
	for name, off := range map[string]func() func(){
		"--json":              func() func() { jsonOut = true; return func() { jsonOut = false } },
		"a development build": func() func() { Version = "v0.2.1-0.2026-9b63029"; return func() { Version = "v0.2.0" } },
		"no terminal":         func() func() { terminal = false; return func() { terminal = true } },
		"CI":                  func() func() { t.Setenv("CI", "true"); return func() { t.Setenv("CI", "") } },
		"GTIX_NO_UPDATE_CHECK=1": func() func() {
			t.Setenv("GTIX_NO_UPDATE_CHECK", "1")
			return func() { t.Setenv("GTIX_NO_UPDATE_CHECK", "") }
		},
	} {
		undo := off()
		if afterCommand(list) != "" || started != 0 {
			t.Fatalf("%s: checked (%d)", name, started)
		}
		undo()
	}
	root := Root()
	root.InitDefaultCompletionCmd() // as Execute adds it
	for _, args := range [][]string{{"mcp", "--help"}, {"completion", "bash"}, {"list", "--help"}, {}} {
		cmd, _, err := root.Find(args)
		if err != nil {
			t.Fatal(err)
		}
		if len(args) > 0 && args[len(args)-1] == "--help" {
			cmd.InitDefaultHelpFlag() // as Execute adds it
			if err := cmd.ParseFlags([]string{"--help"}); err != nil {
				t.Fatal(err)
			}
		}
		if afterCommand(cmd) != "" || started != 0 {
			t.Fatalf("gtix %v checked", args)
		}
	}
	if afterCommand(&cobra.Command{Use: "mcp", Run: func(*cobra.Command, []string) {}}) != "" || started != 0 {
		t.Fatal("gtix mcp checked")
	}
	if _, err := os.Stat(cache); err == nil {
		t.Fatal("a check that was off wrote the cache")
	}

	// git config gtix.updateCheck false: off too, read once and kept for the day
	if err := os.WriteFile(os.Getenv("GIT_CONFIG_GLOBAL"), []byte("[gtix]\n\tupdateCheck = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if afterCommand(list) != "" || started != 0 || !checker().Load().Off {
		t.Fatal("gtix.updateCheck false: checked, or not kept")
	}
	if err := os.WriteFile(os.Getenv("GIT_CONFIG_GLOBAL"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	now = now.Add(selfupdate.Interval) // switched on again: the next day's claim reads it

	// on: the first command starts the check, the cache is stamped; the next ones that day do not
	if afterCommand(list) != "" || started != 1 {
		t.Fatalf("first command: started %d", started)
	}
	if afterCommand(list) != "" || started != 1 {
		t.Fatalf("second command the same day: started %d", started)
	}
	// the background command asks the proxy; from then on the commands know v0.3.0
	bg := upgradeCheckCmd()
	bg.SetArgs([]string{})
	if err := bg.Execute(); err != nil {
		t.Fatal(err)
	}
	if got := afterCommand(list); got != "v0.3.0" || started != 1 {
		t.Fatalf("after the check: newer %q, started %d", got, started)
	}
	if got := newerRelease(); got != "v0.3.0" || notice(got) != "gtix v0.3.0 is available (this is v0.2.0): gtix upgrade" {
		t.Fatalf("the monitor's newer release %q, notice %q", got, notice(got))
	}
	t.Setenv("GTIX_NO_UPDATE_CHECK", "1")
	if newerRelease() != "" {
		t.Fatal("switched off, the monitor still offers the newer release")
	}
	t.Setenv("GTIX_NO_UPDATE_CHECK", "")
	// run again (by hand, from a script): it does not ask the proxy again that day
	asked := proxyAsked
	bg = upgradeCheckCmd()
	bg.SetArgs([]string{})
	if err := bg.Execute(); err != nil || proxyAsked != asked {
		t.Fatalf("the background check asked again: %d", proxyAsked-asked)
	}
	now = now.Add(selfupdate.Interval)
	if got := afterCommand(list); got != "v0.3.0" || started != 2 {
		t.Fatalf("a day later: newer %q, started %d", got, started)
	}
	t.Setenv("GTIX_NO_UPDATE_CHECK", "1") // switched off meanwhile: the background check asks nothing
	bg = upgradeCheckCmd()
	bg.SetArgs([]string{})
	if err := bg.Execute(); err != nil || proxyAsked != asked {
		t.Fatalf("switched off, the background check asked: %d", proxyAsked-asked)
	}
	t.Setenv("GTIX_NO_UPDATE_CHECK", "")
	Version = "v0.3.0" // updated meanwhile: the same cache names nothing newer
	if got := afterCommand(list); got != "" {
		t.Fatalf("on v0.3.0 the cache still offers %q", got)
	}
}
