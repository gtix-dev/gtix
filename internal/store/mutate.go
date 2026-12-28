package store

import (
	"errors"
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
	return s.MutateAs(func() (string, error) { return msg, fn() })
}

// MutateAs is Mutate for a change whose commit message fn knows only once it has run (the id
// of a new ticket, free under the lock only).
func (s *Store) MutateAs(fn func() (string, error)) error {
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
	msg, err := fn()
	if err != nil {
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
		// A git child that died leaves its lock, a failed abort its rebase, a change that could
		// not be put back the fold marker: keep the marker,
		// so the next change cleans them up.
		if !s.rebasing() && !exists(s.foldPath()) && !slices.ContainsFunc(s.gitLocks(), exists) {
			_ = os.Remove(p)
		}
	}
}

// gitLocks are the lock files git takes while committing and syncing in the store worktree: any
// in its own git directory (index, HEAD, and one for each name a rebase writes), and those of
// the branch and of origin's.
func (s *Store) gitLocks() []string {
	own, _ := filepath.Glob(filepath.Join(globEscape(s.adminDir()), "*.lock"))
	return append(own,
		filepath.Join(s.refsDir(), "refs", "heads", s.branch()+".lock"),
		filepath.Join(s.refsDir(), "refs", "remotes", s.trackRef()+".lock"))
}

// globEscape is path as a pattern that matches only it.
func globEscape(path string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(path)
}

// recover clears what a crashed gtix left in the hidden store worktree, before the next
// change. It runs under the store lock, and acts only when the busy marker shows that an
// earlier gtix died while changing git state: then a git lock older than a minute belongs to
// a git process that died with it, and a rebase in progress is its interrupted sync. Without
// the marker a rebase in progress is somebody's own git work: gtix refuses to change
// anything until it is finished. Stores in GTIX_DIR belong to their owners and are left as
// they are.
func (s *Store) recover() error {
	if err := s.recoverAll(); err != nil {
		return err
	}
	// a sync cut short after it made one commit of the local ones: finish what it noted, before
	// another change (a restore) goes by the history
	if err := s.keepDeleted(); err != nil {
		return fmt.Errorf("nothing changed, as the last changes of deleted tickets, which an interrupted sync left, could not be put into the history: %w", err)
	}
	return nil
}

func (s *Store) recoverAll() error {
	if s.Repo == "" { // GTIX_DIR: the owner's repository, only never change it mid-rebase
		if s.rebasing() {
			return fmt.Errorf("a rebase is in progress in %s: finish it first", s.Root)
		}
		return s.recoverFold() // gtix's own marker, whoever owns the branch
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
			err := errors.New("a git lock is too fresh to tell whether git still runs; retry in a minute")
			if clean {
				err = s.dropRebase()
			}
			if err != nil || s.rebasing() {
				return fmt.Errorf("an interrupted sync left a rebase in %s that could not be aborted yet: %v", s.Root, err)
			}
			Notify("aborted a sync that was interrupted while rebasing; run `gtix sync` again")
		}
		if err := s.recoverFold(); err != nil {
			return err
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

// dropRebase undoes the rebase of a sync that died. `git rebase --abort` does not do: when git
// was killed too, it refuses (files written that are not in the index yet, a state directory
// half made or half removed) or leaves such files, which the next change would commit. The
// branch still is what it was before, or already what the rebase made of it: git moves it
// once, at the end; and sync commits everything before it rebases. The state goes last, so that
// dying here starts this over.
func (s *Store) dropRebase() error {
	name := headBranch(s.Root)
	if name == "" {
		name = s.rebasedBranch()
	}
	if name == "" {
		return fmt.Errorf("it does not say which branch it is of: run `git -C %s symbolic-ref HEAD refs/heads/<ticket branch>` and try again", s.Root)
	}
	s.Branch = name
	branch := "refs/heads/" + name
	if err := s.saveEdits(branch); err != nil {
		return err
	}
	if err := s.putBack(branch); err != nil {
		return err
	}
	if _, err := git(s.Root, "symbolic-ref", "HEAD", branch); err != nil {
		return err
	}
	for _, dir := range []string{"rebase-merge", "rebase-apply"} {
		if err := os.RemoveAll(filepath.Join(s.adminDir(), dir)); err != nil {
			return err
		}
	}
	return nil
}

// uncommitted is the files whose text is not HEAD's, by path, with their two letters of git
// status; without the half-written ones gtix makes beside a ticket (.tmp).
func (s *Store) uncommitted() (map[string]string, error) {
	out, err := git(s.Root, "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all")
	files := map[string]string{}
	for l := range strings.SplitSeq(out, "\x00") {
		if len(l) > 3 && !strings.HasSuffix(l, ".tmp") {
			files[l[3:]] = l[:2]
		}
	}
	return files, err
}

// ownersEdit is a file of a GTIX_DIR store, not a ticket's, that putting the store back to
// commit head would change and whose text head does not have: its owner changed it since gtix
// died there.
func (s *Store) ownersEdit(head string) (string, error) {
	files, err := s.uncommitted()
	if err != nil {
		return "", err
	}
	for _, p := range sortedKeys(files) {
		if _, ok := ticketPath(p); ok {
			continue
		}
		was := revParse(s.Root, "rev-parse", "--verify", "-q", head+":"+p)
		if _, err := os.Lstat(filepath.Join(s.Root, p)); was == "" && (err != nil || files[p] == "??") {
			continue // removed, as head has it; or left alone
		}
		now, err := git(s.Root, "hash-object", "--", p)
		if err != nil || strings.TrimSpace(now) != was {
			return p, nil
		}
	}
	return "", nil
}

// savedDir has, in the store's git directory, the files a recovery put aside.
const savedDir = "gtix-saved"

// saveEdits copies the files that putting the store back to commit head would lose, before it
// does: somebody may have edited them since gtix died. Only a file as a commit at hand has it
// is git's work for certain; what git or gtix had half written cannot be told from an edit, so
// it is among the copies.
func (s *Store) saveEdits(head string) error {
	files, err := s.uncommitted()
	if err != nil {
		return err
	}
	dir := filepath.Join(s.adminDir(), savedDir, time.Now().UTC().Format("20060102T150405.000"))
	var saved []string
	for _, p := range sortedKeys(files) {
		text, err := os.ReadFile(filepath.Join(s.Root, p))
		if err != nil { // deleted: nothing to copy
			continue
		}
		_, isTicket := ticketPath(p)
		if files[p] == "??" && !isTicket && p != IDsFile && revParse(s.Root, "rev-parse", "--verify", "-q", head+":"+p) == "" {
			continue // stays where it is
		}
		if oid := revParse(s.Root, "hash-object", "--", p); oid != "" && slices.ContainsFunc([]string{head, "HEAD", s.trackRef(), "REBASE_HEAD"}, func(rev string) bool {
			return revParse(s.Root, "rev-parse", "--verify", "-q", rev+":"+p) == oid
		}) {
			continue
		}
		to := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(to, text, 0o644); err != nil {
			return err
		}
		saved = append(saved, p)
	}
	if len(saved) > 0 {
		Notify(fmt.Sprintf("files not committed when a sync or id shortening was interrupted, or changed since, are saved in %s: %s", dir, strings.Join(saved, ", ")))
	}
	return nil
}

// recoverFold puts the store back as it was before a squash, a merge of renames or an id
// shortening that gtix died in, by the marker it left; one that was committed stays.
func (s *Store) recoverFold() error {
	data, err := os.ReadFile(s.foldPath())
	if err != nil {
		return nil
	}
	f := strings.Fields(string(data))
	head, now := "", revParse(s.Root, "rev-parse", "HEAD")
	if len(f) == 2 && (now == f[0] || now == f[1]) { // not committed yet
		head = f[0]
	}
	if _, err := git(s.Root, "cat-file", "-e", head+"^{commit}"); head != "" && err == nil {
		if s.Repo == "" {
			if p, err := s.ownersEdit(head); err != nil {
				return err
			} else if p != "" {
				return fmt.Errorf("a sync was interrupted in %s, and %s was changed since: save your changes, then run `git -C %s reset --hard %s` and sync again", s.Root, p, s.Root, head)
			}
		}
		if err := s.saveEdits(head); err != nil {
			return err
		}
		if err := s.putBack(head); err != nil {
			return fmt.Errorf("an interrupted sync or id shortening left %s half done, and putting it back failed: %v", s.Root, err)
		}
		_ = os.Remove(s.pendingPath())
		Notify("put the store back as it was before a sync or id shortening that was interrupted; run it again")
	}
	_ = os.Remove(s.foldPath())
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
