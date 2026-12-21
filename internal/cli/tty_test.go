//go:build linux

package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/charmbracelet/x/ansi"
)

// These tests run the real program on a pseudo-terminal, as a person does, with a signer
// and an ssh that ask for a passphrase on /dev/tty the way ssh-keygen and ssh do. They
// catch what the model tests cannot: a git started by the monitor that takes its keyboard.

// askOnTTY is a stand-in for ssh-keygen and ssh with a locked key: it asks on the terminal
// when it has one, and fails without one, as they do.
const askOnTTY = `#!/bin/sh
if (: </dev/tty) 2>/dev/null; then
	printf 'Enter passphrase for the test key: ' >/dev/tty
	read -r answer </dev/tty
fi
echo "fake: no passphrase given for the test key" >&2
exit 1
`

// lockedKeyRepo is a repository whose commits must be signed with a key that asks for its
// passphrase, and whose origin is reached through an ssh that asks too. It has two tickets
// in review, by another person than the one who will approve them.
func lockedKeyRepo(t *testing.T) (dir string, ids []string) {
	dir = repoWithStore(t)
	t.Setenv("GTIX_ACTOR", "alice")
	for _, title := range []string{"Approve me", "Approve me too"} {
		out, _ := gtix(t, dir, "create", title, "-p", "P0")
		id := strings.TrimSpace(out[strings.LastIndex(strings.TrimSpace(out), "\n")+1:])
		gtix(t, dir, "start", id)
		gtix(t, dir, "review", id)
		ids = append(ids, id)
	}
	fake := filepath.Join(t.TempDir(), "ask-on-tty")
	if err := os.WriteFile(fake, []byte(askOnTTY), 0o755); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(t.TempDir(), "key")
	os.WriteFile(key+".pub", []byte("ssh-ed25519 AAAA test\n"), 0o644)
	for _, kv := range [][2]string{{"commit.gpgsign", "true"}, {"gpg.format", "ssh"}, {"gpg.ssh.program", fake},
		{"user.signingkey", key + ".pub"}, {"core.sshCommand", fake}} {
		sh(t, dir, "git", "config", kv[0], kv[1])
	}
	sh(t, dir, "git", "remote", "add", "origin", "ssh://gtix-test.invalid/repo.git")
	return dir, ids
}

// ptyRun is a program running on a pseudo-terminal, and everything it wrote to it.
type ptyRun struct {
	t      *testing.T
	pty    *os.File
	cmd    *exec.Cmd
	mu     sync.Mutex
	out    bytes.Buffer
	done   chan struct{}
	mayAsk bool // a passphrase prompt on the terminal is expected (the command line)
}

func ioctl(fd uintptr, req uint, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(req), uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

// runOnTTY starts this program with args in dir, on a terminal of its own of 140x40.
func runOnTTY(t *testing.T, dir string, args ...string) *ptyRun {
	t.Helper()
	ptm, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminals here: %v", err)
	}
	var unlock int32
	var n uint32
	if err := ioctl(ptm.Fd(), syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil {
		t.Fatal(err)
	}
	if err := ioctl(ptm.Fd(), syscall.TIOCGPTN, unsafe.Pointer(&n)); err != nil {
		t.Fatal(err)
	}
	pts, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	ws := [4]uint16{40, 140, 0, 0}
	if err := ioctl(pts.Fd(), syscall.TIOCSWINSZ, unsafe.Pointer(&ws)); err != nil {
		t.Fatal(err)
	}
	self, _ := os.Executable()
	cmd := exec.Command(self, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GTIX_TEST_MAIN=1", "TERM=xterm-256color", "GTIX_ACTOR=bob")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pts, pts, pts
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0} // the pty is its terminal
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pts.Close()
	tm := &ptyRun{t: t, pty: ptm, cmd: cmd, done: make(chan struct{})}
	go func() {
		buf := make([]byte, 64<<10)
		answered := map[string]bool{}
		for {
			k, err := ptm.Read(buf)
			tm.mu.Lock()
			tm.out.Write(buf[:k])
			all := tm.out.String()
			tm.mu.Unlock()
			// answer what the terminal is asked (background colour, cursor position), as a
			// terminal does, so the program does not wait for the answers
			for q, a := range map[string]string{"\x1b]11;?": "\x1b]11;rgb:0000/0000/0000\x1b\\", "\x1b[6n": "\x1b[1;1R"} {
				if !answered[q] && strings.Contains(all, q) {
					answered[q] = true
					ptm.Write([]byte(a))
				}
			}
			if err != nil {
				close(tm.done)
				return
			}
		}
	}()
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
		ptm.Close()
	})
	return tm
}

// screen is everything shown so far, without escape sequences.
func (tm *ptyRun) screen() string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return ansi.Strip(tm.out.String())
}

// since is what was shown after mark (a length of screen()).
func (tm *ptyRun) since(mark int) string { return tm.screen()[mark:] }

func (tm *ptyRun) send(keys string) { tm.pty.Write([]byte(keys)) }

// wait waits until what was shown after mark contains want, and fails the test with the
// screen if it does not in time; a passphrase prompt on the screen fails it at once.
func (tm *ptyRun) wait(mark int, want string, d time.Duration) {
	tm.t.Helper()
	for end := time.Now().Add(d); ; time.Sleep(50 * time.Millisecond) {
		s := tm.since(mark)
		if strings.Contains(s, want) {
			return
		}
		if strings.Contains(s, "Enter passphrase") && !tm.mayAsk {
			tm.t.Fatalf("a passphrase prompt took the terminal while waiting for %q:\n%s", want, tail(s))
		}
		if time.Now().After(end) {
			tm.t.Fatalf("no %q within %v; the screen ends with:\n%s", want, d, tail(s))
		}
	}
}

func tail(s string) string {
	if len(s) > 3000 {
		return s[len(s)-3000:]
	}
	return s
}

// The monitor approves at once and commits nothing until s, which commits every change in
// one commit and pushes. When git needs a passphrase, for the signature or for ssh to
// origin, it never asks on the monitor's terminal: a popup says what happened, the keys
// keep working, and nothing is lost.
func TestMonitorNeverPromptsOnItsTerminal(t *testing.T) {
	dir, ids := lockedKeyRepo(t)
	store := filepath.Join(dir, ".git", "gtix")
	commitsBefore := commits(t, dir)
	tm := runOnTTY(t, dir, "mon")
	tm.wait(0, "In review", 15*time.Second)

	mark := len(tm.screen())
	tm.send("3") // the In review panel, its first row is a ticket to approve
	time.Sleep(300 * time.Millisecond)
	tm.send("a")
	tm.wait(mark, "approved ", 10*time.Second)
	tm.wait(mark, "✎ 1 to commit", 5*time.Second)
	mark = len(tm.screen())
	tm.send("a") // the other one, now first in the panel
	tm.wait(mark, "✎ 2 to commit", 10*time.Second)
	if n := commits(t, dir); n != commitsBefore {
		t.Fatalf("the approvals made %d commit(s) before s", n-commitsBefore)
	}

	mark = len(tm.screen())
	tm.send("s") // the signature needs a passphrase
	tm.wait(mark, "sync failed", 15*time.Second)
	tm.wait(mark, "ssh-add", time.Second) // the key's path follows, wrapped in the popup

	mark = len(tm.screen())
	tm.send("j") // closes the popup
	time.Sleep(300 * time.Millisecond)
	tm.send("?")
	tm.wait(mark, "Selected ticket", 5*time.Second)
	tm.send("j") // closes the help

	sh(t, dir, "git", "config", "commit.gpgsign", "false") // now only ssh to origin needs a passphrase
	mark = len(tm.screen())
	time.Sleep(300 * time.Millisecond)
	tm.send("s")
	tm.wait(mark, "sync failed", 15*time.Second)
	tm.wait(mark, "Could not read from remote repository", time.Second) // after the fake ssh's own message
	tm.wait(mark, "fake: no", time.Second)

	tm.send("j")
	time.Sleep(300 * time.Millisecond)
	tm.send("q") // q q quits
	time.Sleep(300 * time.Millisecond)
	tm.send("q")
	select {
	case <-tm.done:
	case <-time.After(5 * time.Second):
		t.Fatalf("the monitor did not quit on q:\n%s", tail(tm.screen()))
	}
	if strings.Contains(tm.screen(), "Enter passphrase") {
		t.Fatalf("a passphrase prompt reached the monitor's terminal:\n%s", tail(tm.screen()))
	}

	// both approvals are in, in one commit made by s before it failed to reach origin
	for _, id := range ids {
		if out, _ := gtix(t, dir, "show", id, "--json"); !strings.Contains(out, `"status": "closed"`) {
			t.Fatalf("the approval of %s was lost:\n%s", id, out)
		}
	}
	if st, err := exec.Command("git", "-C", store, "status", "--porcelain").Output(); err != nil || len(st) > 0 {
		t.Fatalf("the approvals are still uncommitted: %q %v", st, err)
	}
	if n := commits(t, dir); n != commitsBefore+1 {
		t.Fatalf("s made %d commits, want 1", n-commitsBefore)
	}
	msg, _ := exec.Command("git", "-C", store, "log", "-1", "--format=%B").Output()
	if !strings.HasPrefix(string(msg), "gtix: 2 changes") || !strings.Contains(string(msg), "approve "+ids[0]) ||
		!strings.Contains(string(msg), "approve "+ids[1]) {
		t.Fatalf("the commit does not name both approvals:\n%s", msg)
	}
}

// On the command line git keeps the terminal: the signer asks there, as with git itself, and
// when that fails the command says the change is saved but not committed, and how to unlock.
func TestCommandLinePromptsOnItsTerminal(t *testing.T) {
	dir, ids := lockedKeyRepo(t)
	tm := runOnTTY(t, dir, "approve", ids[0])
	tm.mayAsk = true
	tm.wait(0, "Enter passphrase for the test key", 10*time.Second)
	tm.send("wrong\r")
	tm.wait(0, "saved, not committed yet", 10*time.Second)
	tm.wait(0, "ssh-add", time.Second)
	select {
	case <-tm.done:
	case <-time.After(5 * time.Second):
		t.Fatal("approve did not exit")
	}
}
