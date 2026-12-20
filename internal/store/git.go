package store

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"

	"gtix.dev/internal/ticket"
)

// Remote is the remote that sync uses.
const Remote = "origin"

// trackSpec fetches the tickets branch into its remote-tracking ref explicitly, so sync also
// works in shallow and single-branch clones whose configured refspec does not cover it.
const trackSpec = "+refs/heads/" + Branch + ":refs/remotes/" + Remote + "/" + Branch

// git runs git inside dir. Repository hooks are disabled: they guard the code, and the
// tickets branch must not run a code repository's lint or build hooks on every change.
func git(dir string, args ...string) (string, error) {
	// core.symlinks=false: a link committed to the ticket branch is checked out as a plain
	// file, so nothing in the store can point outside it
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.symlinks=false"}, args...)...)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	cmd.Env = append(storeEnv(), "GIT_EDITOR=true", "GIT_TERMINAL_PROMPT=0")
	if detached.Load() {
		Detach(cmd)
	}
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

// repoLocalEnv are the variables git sets for hooks and aliases (from git rev-parse
// --local-env-vars) that pin a command to one repository, index or work tree. Run from a hook
// of the code repository, they would point the store's git at the code branch and its index.
// Config given with "git -c" (GIT_CONFIG_PARAMETERS, GIT_CONFIG_COUNT) passes through, as
// git passes it to submodules: sandboxes set credentials and safe.directory that way.
var repoLocalEnv = []string{"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_OBJECT_DIRECTORY",
	"GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE", "GIT_INDEX_FILE",
	"GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX", "GIT_SHALLOW_FILE",
	"GIT_COMMON_DIR", "GIT_NAMESPACE"}

// storeEnv is the environment without repoLocalEnv, for every git that gtix runs: the store's
// own commands, and those that find the code repository from the working directory.
func storeEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.Contains(repoLocalEnv, k)
	})
}

// codeCmd runs git in the working directory (the code repository) with storeEnv.
func codeCmd(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Env = storeEnv()
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// CodeRoot is the top directory of the code repository around the working directory.
func CodeRoot() (string, error) { return codeCmd("rev-parse", "--show-toplevel") }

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

// forgetWorktree removes git's record of the store worktree at root when its directory is
// gone, and nothing else ("git worktree prune" would drop every missing worktree, also one on
// an unmounted disk).
func forgetWorktree(root string) {
	if _, err := os.Stat(root); err == nil {
		return
	}
	dirs, _ := filepath.Glob(filepath.Join(filepath.Dir(root), "worktrees", "*"))
	for _, d := range dirs {
		if b, err := os.ReadFile(filepath.Join(d, "gitdir")); err == nil && filepath.Clean(strings.TrimSpace(string(b))) == filepath.Join(root, ".git") {
			_ = os.RemoveAll(d)
		}
	}
}

const gitattributes = "*.jsonl merge=union\n"
const gitignore = ".lock\n*.tmp\n"

// branchReadme is what GitHub and friends show for the ticket branch: where it comes from.
const branchReadme = `# Tickets

This branch holds the tickets of this repository, one markdown file per ticket with its log.
It is managed by gtix, https://gtix.dev, and has no history in common with the code branches:
do not merge it.

` + "```sh" + `
go install gtix.dev@latest
gtix.dev init   # checks this branch out in a hidden worktree, .git/gtix.dev
gtix.dev list   # or: gtix.dev mon
` + "```" + `
`

// Init creates the store. In plain mode (dir given) it creates dir/tickets. In git mode it
// checks out the gtix.dev branch into <git-common-dir>/gtix.dev, fetching it from origin when
// it exists there and creating it as an orphan branch otherwise.
func Init(dir string) (*Store, string, error) {
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, "", err
		}
		if err := os.MkdirAll(filepath.Join(abs, "tickets"), 0o755); err != nil {
			return nil, "", err
		}
		if err := writeIfMissing(filepath.Join(abs, ".gitignore"), gitignore); err != nil {
			return nil, "", err
		}
		return &Store{Root: abs}, "created plain store " + abs, nil
	}
	root, repo, err := locate()
	if err != nil {
		return nil, "", errors.New("not inside a git repository (use --dir for a plain store)")
	}
	s := &Store{Root: root, Git: true, Repo: repo}
	if _, err := os.Stat(filepath.Join(root, "tickets")); err == nil {
		return s, "store already initialized at " + root, nil
	}
	// a store worktree deleted by hand is still registered: forget it before adding it again
	forgetWorktree(root)
	how := ""
	switch {
	case refExists(repo, "refs/heads/"+Branch):
		how = "checked out existing branch " + Branch
	case hasRemote(repo) && remoteBranchExists(repo):
		if _, err := git(repo, "fetch", "-q", Remote, trackSpec); err != nil {
			return nil, "", err
		}
		if _, err := git(repo, "branch", Branch, Remote+"/"+Branch); err != nil {
			return nil, "", err
		}
		how = "fetched branch " + Branch + " from " + Remote
	}
	if how != "" {
		if _, err := git(repo, "worktree", "add", root, Branch); err != nil {
			return nil, "", err
		}
		if hasRemote(repo) && remoteBranchExists(repo) {
			_, _ = git(root, "branch", "--set-upstream-to", Remote+"/"+Branch)
		}
	} else {
		if _, err := git(repo, "worktree", "add", "--orphan", "-b", Branch, root); err != nil {
			return nil, "", err
		}
		how = "created orphan branch " + Branch
	}
	if err := os.MkdirAll(filepath.Join(root, "tickets"), 0o755); err != nil {
		return nil, "", err
	}
	for name, content := range map[string]string{".gitattributes": gitattributes, ".gitignore": gitignore, "README.md": branchReadme, "tickets/.keep": ""} {
		if err := writeIfMissing(filepath.Join(root, name), content); err != nil {
			return nil, "", err
		}
	}
	if err := s.commit("gtix: init"); err != nil {
		return nil, "", err
	}
	return s, fmt.Sprintf("%s; store at %s", how, root), nil
}

func writeIfMissing(path, content string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func refExists(dir, ref string) bool {
	_, err := git(dir, "show-ref", "--verify", "--quiet", ref)
	return err == nil
}

func hasRemote(dir string) bool {
	out, err := git(dir, "remote")
	return err == nil && slices.Contains(strings.Fields(out), Remote)
}

func remoteBranchExists(dir string) bool {
	_, err := git(dir, "ls-remote", "--exit-code", "--heads", Remote, Branch)
	return err == nil
}

// commit records every pending change of the store, if any. Ticket files are added with
// -f: an ignore rule of the user (core.excludesFile) or on the branch must not keep them, or
// their logs, out of the history without a word.
func (s *Store) commit(msg string) error {
	if _, err := git(s.Root, "add", "-A", "--", "."); err != nil {
		return err
	}
	if found, _ := filepath.Glob(filepath.Join(s.Root, "tickets", "*.*")); len(found) > 0 {
		if _, err := git(s.Root, "add", "-A", "-f", "--", ":(glob)tickets/*.md", ":(glob)tickets/*.jsonl"); err != nil &&
			!strings.Contains(err.Error(), "did not match") {
			return err
		}
	}
	pending := s.Pending()
	if _, err := git(s.Root, "diff", "--cached", "--quiet"); err == nil {
		_ = os.Remove(s.pendingPath()) // nothing staged: whatever was pending is committed
		return nil
	}
	switch {
	case len(pending) == 1 && msg == "gtix: pending changes":
		msg = pending[0]
	case len(pending) > 0: // one commit for the batch, every change named in it
		lines := pending
		if msg != "gtix: pending changes" {
			lines = append(lines, msg)
		}
		msg = fmt.Sprintf("gtix: %d changes\n\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if _, err := git(s.Root, "commit", "-q", "-m", msg); err != nil {
		e := &UncommittedError{Err: err}
		if low := strings.ToLower(err.Error()); strings.Contains(low, "sign") || strings.Contains(low, "passphrase") ||
			strings.Contains(low, "load key") || strings.Contains(low, "failed to write commit object") {
			e.Hint = signingHint(s.Root)
		}
		return e
	}
	_ = os.Remove(s.pendingPath())
	return nil
}

// UncommittedError is a commit of the store that failed after the change was written: the
// tickets show the change, and the next change or sync commits it. Its message says so, with
// what git needed when that can be told from the configuration (a signing key to unlock).
type UncommittedError struct {
	Err  error
	Hint string
}

// Saved is how the message of an UncommittedError starts; the monitor looks for it in the
// output of the commands it runs.
const Saved = "saved, not committed yet"

func (e *UncommittedError) Error() string {
	msg := Saved + " (the next change or `gtix.dev sync` commits it): " + e.Err.Error()
	if e.Hint != "" {
		msg += "\n" + e.Hint
	}
	return msg
}

func (e *UncommittedError) Unwrap() error { return e.Err }

// NeedsYou reports whether err is git stopping for something only the user can give: a
// signing key to unlock, a passphrase, a password or a host key to confirm for origin.
func NeedsYou(err error) bool {
	var unc *UncommittedError
	if errors.As(err, &unc) {
		return unc.Hint != ""
	}
	low := strings.ToLower(err.Error())
	for _, s := range []string{"permission denied", "passphrase", "authentication failed", "could not read username",
		"could not read password", "host key verification failed", "terminal prompts disabled", "load key"} {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
}

// signingHint says how to unlock the key git signs commits with, when it signs them.
func signingHint(dir string) string {
	if on, _ := git(dir, "config", "--bool", "commit.gpgsign"); strings.TrimSpace(on) != "true" {
		return ""
	}
	format, _ := git(dir, "config", "gpg.format")
	key, _ := git(dir, "config", "user.signingkey")
	key = strings.TrimSpace(key)
	switch strings.TrimSpace(format) {
	case "ssh":
		if k := strings.TrimSuffix(key, ".pub"); k != key {
			return "git signs commits with " + k + ": load it into your ssh-agent (ssh-add " + k + "), then run `gtix.dev sync`"
		}
		return "git signs commits with an SSH key: load it into your ssh-agent (ssh-add), then run `gtix.dev sync`"
	case "x509":
		return "git signs commits with an X.509 certificate: unlock it, then run `gtix.dev sync`"
	}
	return "git signs commits with GPG: unlock the key in gpg-agent (for example by signing anything in a terminal), then run `gtix.dev sync`"
}

// SyncStatus describes the store relative to the last fetched remote state.
type SyncStatus struct {
	Remote        bool // origin exists
	Tracking      bool // origin/gtix.dev is known locally
	Ahead, Behind int
	Dirty         bool // changes written but not committed
	Pending       int  // of them, the changes the monitor left for s to commit
}

// Status reports ahead/behind against the last fetch, without contacting the remote.
func (s *Store) Status() SyncStatus {
	var st SyncStatus
	if !s.Git {
		return st
	}
	// --no-optional-locks: the monitor polls this while other processes commit, and the
	// optional index refresh of a plain status would take index.lock and make them fail.
	if out, err := git(s.Root, "--no-optional-locks", "status", "--porcelain"); err == nil {
		st.Dirty = strings.TrimSpace(out) != ""
	}
	st.Pending = len(s.Pending())
	st.Remote = hasRemote(s.Root)
	if !st.Remote || !refExists(s.Root, "refs/remotes/"+Remote+"/"+Branch) {
		return st
	}
	st.Tracking = true
	if out, err := git(s.Root, "rev-list", "--left-right", "--count", Branch+"..."+Remote+"/"+Branch); err == nil {
		if f := strings.Fields(out); len(f) == 2 {
			st.Ahead, _ = strconv.Atoi(f[0])
			st.Behind, _ = strconv.Atoi(f[1])
		}
	}
	return st
}

// SyncResult summarizes one sync.
type SyncResult struct {
	Pulled, Pushed int
	Resolved       []string // files whose conflicts were resolved automatically
	Renamed        []string // local tickets that got a new id: "old → new"
}

func (r SyncResult) String() string {
	s := fmt.Sprintf("pulled %d, pushed %d commit(s)", r.Pulled, r.Pushed)
	if len(r.Resolved) > 0 {
		s += "; auto-resolved " + strings.Join(r.Resolved, ", ")
	}
	if len(r.Renamed) > 0 {
		s += "; renamed " + strings.Join(r.Renamed, ", ") + " (the id was taken upstream)"
	}
	return s
}

// Sync rebases the local gtix.dev branch onto origin/gtix.dev and pushes it. Conflicts on a
// ticket are resolved to the side with the newer `updated` time; logs are unioned.
func (s *Store) Sync() (SyncResult, error) {
	var res SyncResult
	if !s.Git {
		return res, errors.New("sync needs a git store")
	}
	if !hasRemote(s.Root) {
		return res, fmt.Errorf("no remote %q: add one to the repository to sync", Remote)
	}
	unlock, err := s.lock()
	if err != nil {
		return res, err
	}
	defer unlock()
	if err := s.recover(); err != nil {
		return res, err
	}
	defer s.busy()()
	if err := s.commit("gtix: pending changes"); err != nil {
		return res, err
	}
	for attempt := 0; ; attempt++ {
		if remoteBranchExists(s.Root) {
			if _, err := git(s.Root, "fetch", "-q", Remote, trackSpec); err != nil {
				return res, err
			}
			st := s.Status()
			res.Pulled += st.Behind
			if st.Behind > 0 && st.Ahead > 0 {
				if err := s.rebaseSettling(&res); err != nil {
					return res, err
				}
			} else if st.Behind > 0 {
				if _, err := git(s.Root, "merge", "-q", "--ff-only", Remote+"/"+Branch); err != nil {
					return res, err
				}
			}
		}
		ahead := s.Status().Ahead
		if !s.Status().Tracking {
			out, _ := git(s.Root, "rev-list", "--count", Branch)
			ahead, _ = strconv.Atoi(strings.TrimSpace(out))
		}
		if ahead == 0 {
			return res, nil
		}
		_, err := git(s.Root, "push", "-q", "-u", Remote, Branch)
		if err == nil {
			res.Pushed += ahead
			return res, nil
		}
		if attempt == 2 {
			return res, fmt.Errorf("push kept failing, another clone is pushing concurrently: %w", err)
		}
	}
}

// rebaseSettling rebases; when a local ticket's id was taken upstream meanwhile, it gives the
// local ticket a new id and rebases again.
func (s *Store) rebaseSettling(res *SyncResult) error {
	for range 20 {
		err := s.rebase(res)
		var c *IDCollision
		if !errors.As(err, &c) {
			return err
		}
		id, serr := s.settleCollision(c)
		if serr != nil {
			return fmt.Errorf("%w; settling it failed: %v", err, serr)
		}
		res.Renamed = append(res.Renamed, c.ID+" → "+id)
		Notify(fmt.Sprintf("%s (%q) was also created in another clone: the local one is now %s", c.ID, c.Local, id))
	}
	return errors.New("too many id collisions")
}

// rebase replays the local commits onto upstream, resolving ticket conflicts. Any stop it
// cannot explain (a failed commit: signing, a lock) aborts the rebase, so a local commit is
// never dropped: only a replayed commit that became empty is skipped.
func (s *Store) rebase(res *SyncResult) error {
	_, err := git(s.Root, "-c", "rebase.backend=merge", "rebase", "-q", Remote+"/"+Branch)
	abort := func(err error) error {
		_, _ = git(s.Root, "rebase", "--abort")
		return fmt.Errorf("rebase failed and was aborted, nothing was lost: %w", err)
	}
	for step := 0; err != nil; step++ {
		if step > 1000 || !s.rebasing() {
			return abort(err)
		}
		out, lerr := git(s.Root, "diff", "--name-only", "-z", "--diff-filter=U")
		if lerr != nil {
			return abort(lerr)
		}
		files := strings.FieldsFunc(out, func(r rune) bool { return r == 0 })
		if len(files) == 0 {
			if _, derr := git(s.Root, "diff", "--cached", "--quiet", "HEAD"); derr != nil {
				return abort(err) // changes are staged, so the commit itself failed
			}
			// the replayed commit became empty after taking upstream: drop it. A failed skip
			// that stopped on the next conflict goes round again; any other failure aborts.
			if _, err = git(s.Root, "rebase", "--skip"); err != nil {
				if out, _ := git(s.Root, "diff", "--name-only", "--diff-filter=U"); strings.TrimSpace(out) == "" {
					return abort(err)
				}
			}
			continue
		}
		for _, f := range files {
			if rerr := s.resolve(f); rerr != nil {
				_, _ = git(s.Root, "rebase", "--abort")
				return fmt.Errorf("resolving %s: %w", ticket.Clean(f, false), rerr)
			}
			if name := ticket.Clean(filepath.Base(f), false); !slices.Contains(res.Resolved, name) { // once per sync
				res.Resolved = append(res.Resolved, name)
			}
		}
		_, err = git(s.Root, "rebase", "--continue")
	}
	return nil
}

// keepsClaim reports whether the upstream ticket holds a claim that the local side would take
// over with a competing claim: both are in progress or in review, by different people or by
// different starts (two agents under one name; every start draws a new claim token). A
// pushed claim is never overwritten by a later sync, so the clone that syncs second loses the
// race and `claim` notices it. A local release or hand-over (stop, reassignment to nobody)
// is not a competing claim and follows the newer-update rule.
func keepsClaim(upstream, local *ticket.Ticket) bool {
	active := func(t *ticket.Ticket) bool {
		return (t.Status == ticket.InProgress || t.Status == ticket.InReview) && t.Assignee != ""
	}
	return active(upstream) && active(local) && (local.Assignee != upstream.Assignee || local.Claim != upstream.Claim)
}

// NewClaim returns a token that tells one start of a ticket from any other.
func NewClaim() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ErrIDCollision means two clones created different tickets with the same id.
var ErrIDCollision = errors.New("ticket id collision")

// resolve settles a conflicted file. During a rebase stage 2 is the upstream side and stage
// 3 the local commit being replayed. Logs are unioned. For a ticket, an upstream claim by
// someone else wins; otherwise the newer "updated" wins, upstream on a tie.
func (s *Store) resolve(file string) error {
	ours, okOurs := stage(s.Root, 2, file)
	theirs, okTheirs := stage(s.Root, 3, file)
	var merged []byte
	switch {
	case !strings.HasPrefix(file, "tickets/"): // the branch's own files: upstream wins
		merged = ours
		if !okOurs {
			merged = theirs
		}
	case strings.HasSuffix(file, ".jsonl"):
		merged = unionLines(ours, theirs)
	case !okOurs || !okTheirs: // deleted on one side: keep the surviving ticket
		merged = ours
		if !okOurs {
			merged = theirs
		}
	case strings.HasSuffix(file, ".md"):
		a, errA := ticket.Parse(ours)
		b, errB := ticket.Parse(theirs)
		switch {
		case errA != nil && errB != nil:
			return fmt.Errorf("neither side parses: %v / %v", errA, errB)
		case errA == nil && errB == nil && !a.Created.Equal(b.Created) && !sameTicket(a, b):
			return &IDCollision{ID: a.ID, Upstream: a.Title, Local: b.Title}
		case errA != nil:
			merged = theirs
		case errB != nil, keepsClaim(a, b), !b.Updated.After(a.Updated):
			merged = ours
		default:
			merged = theirs
		}
	default:
		return errors.New("not a ticket file")
	}
	if err := writeNew(filepath.Join(s.Root, file), merged); err != nil {
		return err
	}
	_, err := git(s.Root, "add", "-f", "--", file)
	return err
}

// sameTicket tells a ticket created twice from the same source (one import in two clones)
// from two different tickets that got the same id: the same title and description.
func sameTicket(a, b *ticket.Ticket) bool {
	return a.Title == b.Title && a.Description == b.Description && a.Type == b.Type
}

// rebasing reports whether a rebase is stopped in the store worktree, by either backend.
func (s *Store) rebasing() bool {
	for _, dir := range []string{"rebase-merge", "rebase-apply"} {
		out, err := git(s.Root, "rev-parse", "--git-path", dir)
		if err != nil {
			continue
		}
		p := strings.TrimSpace(out)
		if !filepath.IsAbs(p) {
			p = filepath.Join(s.Root, p)
		}
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func stage(dir string, n int, file string) ([]byte, bool) {
	out, err := git(dir, "show", fmt.Sprintf(":%d:%s", n, file))
	return []byte(out), err == nil
}

// unionLines keeps every distinct line of both sides, in time order of the JSON entries.
func unionLines(a, b []byte) []byte {
	seen := map[string]bool{}
	var lines []string
	for _, l := range strings.Split(string(a)+"\n"+string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !seen[l] {
			seen[l] = true
			lines = append(lines, l)
		}
	}
	entries, _ := parseLog([]byte(strings.Join(lines, "\n")))
	if len(entries) != len(lines) { // unparsable lines: keep raw order rather than lose them
		return []byte(strings.Join(lines, "\n") + "\n")
	}
	var buf bytes.Buffer
	for _, l := range sortLinesByEntries(lines) {
		buf.WriteString(l + "\n")
	}
	return buf.Bytes()
}

func sortLinesByEntries(lines []string) []string {
	type pair struct {
		line string
		e    ticket.Entry
	}
	ps := make([]pair, len(lines))
	for i, l := range lines {
		e, _ := parseLog([]byte(l))
		ps[i] = pair{l, e[0]}
	}
	slices.SortStableFunc(ps, func(x, y pair) int { return x.e.TS.Compare(y.e.TS) })
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.line
	}
	return out
}
