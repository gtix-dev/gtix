package cli

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"gtix.dev/internal/selfupdate"
)

// The update check: after a command run by a person, gtix reads the cached latest release
// (selfupdate.Checker) and, at most once a day, starts itself as "gtix upgrade-check" in the
// background to ask the Go module proxy, so no command waits for the network. Off for
// --json, without a terminal, in CI, for development builds, for the commands agents and
// scripts run, and with GTIX_NO_UPDATE_CHECK=1 or git config gtix.updateCheck false.

// newChecker is the checker the CLI uses; tests point it elsewhere.
var newChecker = selfupdate.NewChecker

// startCheck starts "gtix upgrade-check" without waiting for it; tests replace it.
var startCheck = func() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "upgrade-check")            // a command in noCheckCommands: it starts no other
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // a closed terminal does not stop it
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// stderrTerminal says a person sees stderr; tests replace it.
var stderrTerminal = func() bool { return isatty.IsTerminal(os.Stderr.Fd()) }

// noCheckCommands never check, nor do their subcommands: they serve agents, scripts and shell
// startup files, or are the check itself.
var noCheckCommands = []string{"mcp", "upgrade", "upgrade-check", "__complete", "__completeNoDesc", "completion", "help"}

// updateCheckWanted says the update check may run after cmd: the cheap conditions only.
func updateCheckWanted(cmd *cobra.Command) bool {
	switch {
	case cmd == nil, jsonOut, !selfupdate.Valid(Version), checkSwitchedOff():
		return false
	case !cmd.Runnable(): // bare gtix, a group: help was shown
		return false
	case cmd.Flags().Lookup("help") != nil && cmd.Flags().Lookup("help").Changed:
		return false
	}
	for c := cmd; c != nil; c = c.Parent() {
		if slices.Contains(noCheckCommands, c.Name()) {
			return false
		}
	}
	return stderrTerminal()
}

// checkSwitchedOff says the environment switches the check off.
func checkSwitchedOff() bool { return os.Getenv("GTIX_NO_UPDATE_CHECK") != "" || os.Getenv("CI") != "" }

// updateCheckOff says git config switches the check off (gtix.updateCheck false); read once
// a day, when the check is claimed, and kept in the cache.
func updateCheckOff() bool {
	out, err := exec.Command("git", "config", "--type=bool", "--get", "gtix.updateCheck").Output()
	return err == nil && strings.TrimSpace(string(out)) == "false"
}

// afterCommand runs the update check after cmd: it starts the background check when one is
// due, and returns the latest release when it is newer than this one ("" for none).
func afterCommand(cmd *cobra.Command) string {
	if !updateCheckWanted(cmd) || upgradedHere.Load() {
		return ""
	}
	c := newChecker()
	s := c.Load()
	if c.Due(s) {
		var claimed bool
		if s, claimed = c.Claim(updateCheckOff); claimed && !s.Off { // stamped first: one a day
			_ = startCheck()
		}
	}
	if !s.Off && selfupdate.Newer(s.Latest, Version) {
		return s.Latest
	}
	return ""
}

// newerRelease is the newer release the cache knows of, for the monitor: "" when the check is
// off or this is not a release build.
func newerRelease() string {
	if checkSwitchedOff() || !selfupdate.Valid(Version) {
		return ""
	}
	return newChecker().Available(Version)
}

// notice is the line that tells a person of a newer release.
func notice(newer string) string {
	return "gtix " + newer + " is available (this is " + Version + "): gtix upgrade"
}

// upgradeCheckCmd is the background check: it asks the proxy and caches the answer, quietly.
func upgradeCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "upgrade-check",
		Short:  "Ask the Go module proxy for the latest gtix release (run in the background)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if checkSwitchedOff() || updateCheckOff() {
				return nil
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
			defer cancel()
			if c := newChecker(); c.Take(ctx) { // only right after a command claimed today's check
				_ = c.Refresh(ctx)
			}
			return nil
		},
	}
}
