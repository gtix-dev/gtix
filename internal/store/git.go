package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"

	"gtix.dev/internal/coderepo"
)

// gitCmd is git with args inside the store repository dir, set up as every store command
// is. Repository hooks are disabled: they guard the code, and the tickets branch must not
// run a code repository's lint or build hooks on every change.
func gitCmd(dir string, args ...string) *exec.Cmd {
	// core.symlinks=false: a link committed to the ticket branch is checked out as a plain
	// file, so nothing in the store can point outside it
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.symlinks=false"}, args...)...)
	// LC_ALL=C: gtix reads git's messages (a push rejected because another clone pushed
	// first), which a translated git would word differently.
	cmd.Env = append(coderepo.Env(), "GIT_EDITOR=true", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	if detached.Load() {
		Detach(cmd)
	}
	return cmd
}

// git runs git inside the store repository dir and returns its output.
func git(dir string, args ...string) (string, error) {
	cmd := gitCmd(dir, args...)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
}

var detached atomic.Bool

// Detached makes every git the store runs from now on start without the terminal (see
// Detach). The monitor sets it: a passphrase prompt of ssh-keygen, ssh or a pinentry would
// otherwise take the keyboard from the dashboard and leave it waiting for an answer that
// cannot be typed. Such a git fails at once instead, and its error says what it needed.
// The command line keeps the terminal, so a prompt there works as in git itself.
func Detached() { detached.Store(true) }

// Detach makes cmd start in a session of its own, without a controlling terminal, and
// without GPG_TTY: nothing it starts can open /dev/tty to ask a question. Programs that ask
// in a window of their own (SSH_ASKPASS with a display, a graphical pinentry) still can.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = slices.DeleteFunc(cmd.Env, func(kv string) bool { return strings.HasPrefix(kv, "GPG_TTY=") })
}

// writeNew replaces path with data, never through a symbolic link at path.
func writeNew(path string, data []byte) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func refExists(dir, ref string) bool {
	_, err := git(dir, "show-ref", "--verify", "--quiet", ref)
	return err == nil
}

// exitCode is the exit status of the git command that failed with err; -1 when it did not
// run or did not exit.
func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func hasRemote(dir string) bool {
	out, err := git(dir, "remote")
	return err == nil && slices.Contains(strings.Fields(out), Remote)
}

func remoteBranchExists(dir, branch string) bool {
	_, err := git(dir, "ls-remote", "--exit-code", "--heads", Remote, "refs/heads/"+branch)
	return err == nil
}
