package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"gtix.dev/internal/selfupdate"
)

// What upgrade uses; tests replace them.
var (
	upgradeExe   = os.Executable
	buildInfo    = debug.ReadBuildInfo
	fetchRelease = func(ctx context.Context, version string) ([]byte, error) {
		return selfupdate.NewUpgrader().Fetch(ctx, version)
	}
	goInstallCmd = func(ctx context.Context, dir, version string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "go", "install", "gtix.dev/gtix@"+version)
		cmd.Env = append(os.Environ(), "GOBIN="+dir) // where this gtix is
		return cmd
	}
)

// upgrade brings this gtix to the latest release in the way it was installed, asking the
// proxy afresh (an explicit upgrade ignores the update check's switches), and says what it
// did; it never prompts, so the monitor can run it too.
func upgrade(ctx context.Context) (string, error) {
	exe, err := upgradeExe()
	if err != nil {
		return "", err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return "", err
	}
	info, _ := buildInfo()
	method := selfupdate.MethodOf(info, exe, Version)
	latest, err := newChecker().Latest(ctx)
	if err != nil {
		return "", fmt.Errorf("the latest release: %w", err)
	}
	if selfupdate.Valid(Version) && !selfupdate.Newer(latest, Version) {
		return fmt.Sprintf("gtix %s is the latest release", Version), nil
	}
	switch method {
	case selfupdate.Release:
		bin, err := fetchRelease(ctx, latest)
		if err != nil {
			return "", err
		}
		if err := selfupdate.Replace(exe, bin); err != nil {
			return "", err
		}
		return fmt.Sprintf("gtix upgraded from %s to %s (signature and checksum verified): %s", Version, latest, exe), nil
	case selfupdate.GoInstall:
		if _, err := exec.LookPath("go"); err != nil || filepath.Base(exe) != "gtix" {
			break // advice only
		}
		out, err := goInstallCmd(ctx, filepath.Dir(exe), latest).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("go install gtix.dev/gtix@%s: %w\n%s", latest, err, strings.TrimSpace(string(out)))
		}
		return fmt.Sprintf("gtix upgraded from %s to %s with go install: %s", Version, latest, exe), nil
	case selfupdate.Homebrew:
		return fmt.Sprintf("gtix %s is available; this gtix came with Homebrew: brew upgrade gtix", latest), nil
	}
	return fmt.Sprintf("gtix %s is available; this gtix (%s) is not a release build, so upgrade it the way it was built, "+
		"or install the release: go install gtix.dev/gtix@%s, or download it from "+
		"https://github.com/gtix-dev/gtix/releases/tag/%s", latest, Version, latest, latest), nil
}

func upgradeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "upgrade",
		Short: "Upgrade gtix to the latest release (a release download is verified before it replaces this one)",
		Long: `Upgrade gtix to the latest release, the way it was installed: a binary from a GitHub
release is replaced by the new release's, after its checksums' SSH signature (the release key
built into gtix) and the archive's checksum are verified; one built with go install is built
again with go install; Homebrew and other builds get the command to run.

Programs still running, such as gtix monitor, keep the version they started with.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Minute)
			defer cancel()
			msg, err := upgrade(ctx)
			if errors.Is(err, selfupdate.ErrUnsigned) || errors.Is(err, selfupdate.ErrNoRelease) {
				return fmt.Errorf("%w; try again later", err)
			}
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), msg)
			return nil
		},
	}
}
