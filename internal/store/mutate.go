package store

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Mutate runs fn under the store's writer lock and, in git mode, commits what fn changed.
func (s *Store) Mutate(msg string, fn func() error) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if s.Git {
		if err := s.recover(); err != nil {
			return err
		}
		defer s.busy()()
	}
	if err := s.writable(); err != nil {
		return err
	}
	if err := fn(); err != nil {
		return err
	}
	if !s.Git {
		return nil
	}
	if os.Getenv(DeferEnv) == "1" {
		return s.addPending(msg)
	}
	return s.commit(msg)
}

// DeferEnv set to 1 makes changes wait for the next sync (or commit) instead of committing
// each one: the monitor sets it for the commands it runs, so approving twenty tickets and
// pressing s makes one commit and one push. The files are written as usual, so every reader
// sees the change at once; only the commit waits.
const DeferEnv = "GTIX_DEFER_COMMIT"

// pendingFile lists, one per line, the changes written but not committed yet; the commit
// that takes them up uses them as its message. It lives in the worktree's git directory, so
// it is never committed itself.
const pendingFile = "gtix-pending"

func (s *Store) pendingPath() string { return filepath.Join(s.adminDir(), pendingFile) }

func (s *Store) addPending(msg string) error {
	f, err := os.OpenFile(s.pendingPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(strings.ReplaceAll(msg, "\n", " ") + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// Pending lists the changes waiting for a commit, oldest first.
func (s *Store) Pending() []string {
	if !s.Git {
		return nil
	}
	b, err := os.ReadFile(s.pendingPath())
	if err != nil {
		return nil
	}
	return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
}

// Commit commits the pending changes now, without contacting origin, and returns how many
// it committed: what s does in a monitor whose repository has no remote.
func (s *Store) Commit() (int, error) {
	if !s.Git {
		return 0, nil
	}
	unlock, err := s.lock()
	if err != nil {
		return 0, err
	}
	defer unlock()
	if err := s.recover(); err != nil {
		return 0, err
	}
	defer s.busy()()
	n := len(s.Pending())
	return n, s.commit("gtix: pending changes")
}

var (
	notifyMu sync.Mutex
	notifyTo = func(msg string) { fmt.Fprintln(os.Stderr, "gtix: "+msg) }
)

// Notify reports what the store repaired on its own; by default on stderr.
func Notify(msg string) {
	notifyMu.Lock()
	f := notifyTo
	notifyMu.Unlock()
	f(msg)
}

// SetNotify sends reports to f (the monitor shows them in its footer) and returns the
// previous receiver. Safe while a sync runs in another goroutine.
func SetNotify(f func(string)) func(string) {
	notifyMu.Lock()
	defer notifyMu.Unlock()
	prev := notifyTo
	notifyTo = f
	return prev
}

// busyFile marks that gtix is changing the store's git state; it outlives a crash.
const busyFile = "gtix-busy"

// busy writes the marker for the duration of a change; the returned func removes it.
func (s *Store) busy() func() {
	if s.Repo == "" {
		return func() {}
	}
	p := filepath.Join(s.adminDir(), busyFile)
	if _, err := os.Stat(p); err == nil {
		return func() {} // an earlier crash is not cleaned up yet: keep its marker
	}
	_ = os.WriteFile(p, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644)
	return func() {
		// A git child that died leaves its lock, a failed abort its rebase: keep the marker,
		// so the next change cleans them up.
		if !s.rebasing() && !slices.ContainsFunc(s.gitLocks(), exists) {
			_ = os.Remove(p)
		}
	}
}

// gitLocks are the lock files git takes while committing in the store worktree.
func (s *Store) gitLocks() []string {
	admin := s.adminDir()
	return []string{
		filepath.Join(admin, "index.lock"), filepath.Join(admin, "HEAD.lock"),
		filepath.Join(s.refsDir(), "refs", "heads", s.branch()+".lock"),
	}
}

// recover clears what a crashed gtix left in the hidden store worktree, before the next
// change. It runs under the store lock, and acts only when the busy marker shows that an
// earlier gtix died while changing git state: then a git lock older than a minute belongs to
// a git process that died with it, and a rebase in progress is its interrupted sync. Without
// the marker a rebase in progress is somebody's own git work: gtix refuses to change
// anything until it is finished. Stores in GTIX_DIR belong to their owners and are left as
// they are.
func (s *Store) recover() error {
	if s.Repo == "" { // GTIX_DIR: the owner's repository, only never change it mid-rebase
		if s.rebasing() {
			return fmt.Errorf("a rebase is in progress in %s: finish it first", s.Root)
		}
		return nil
	}
	admin := s.adminDir()
	marker := filepath.Join(admin, busyFile)
	if _, err := os.Stat(marker); err == nil {
		clean := true
		for _, lock := range s.gitLocks() {
			info, err := os.Stat(lock)
			switch {
			case err != nil:
			case time.Since(info.ModTime()) > time.Minute && os.Remove(lock) == nil:
				Notify("removed a stale git lock left by a crashed gtix: " + lock)
			default:
				clean = false // too fresh to tell: look again next time
			}
		}
		if s.rebasing() {
			if _, err := git(s.Root, "rebase", "--abort"); err != nil || s.rebasing() {
				return fmt.Errorf("an interrupted sync left a rebase in %s that could not be aborted yet (retry in a minute): %v", s.Root, err)
			}
			Notify("aborted a sync that was interrupted while rebasing; run `gtix sync` again")
		}
		if data, err := os.ReadFile(s.foldPath()); err == nil { // died folding commits: back to before
			f := strings.Fields(string(data))
			head, now := "", revParse(s.Root, "rev-parse", "HEAD")
			if len(f) == 2 && (now == f[0] || now == f[1]) { // not committed yet
				head = f[0]
			}
			if _, err := git(s.Root, "cat-file", "-e", head+"^{commit}"); head != "" && err == nil {
				if err := s.putBack(head); err != nil {
					return fmt.Errorf("an interrupted sync or id shortening left %s half done, and putting it back failed: %v", s.Root, err)
				}
				_ = os.Remove(s.pendingPath())
				Notify("put the store back as it was before a sync or id shortening that was interrupted; run it again")
			}
			_ = os.Remove(s.foldPath())
		}
		if clean {
			_ = os.Remove(marker)
		}
	}
	if s.rebasing() {
		return fmt.Errorf("a rebase is in progress in %s: finish it or run `git -C %s rebase --abort`", s.Root, s.Root)
	}
	return nil
}

func (s *Store) lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(s.Root, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
}
