package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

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
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	cmd.Env = append(os.Environ(), "GIT_EDITOR=true", "GIT_TERMINAL_PROMPT=0")
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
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

// commit records every pending change of the store, if any.
func (s *Store) commit(msg string) error {
	if _, err := git(s.Root, "add", "-A"); err != nil {
		return err
	}
	if _, err := git(s.Root, "diff", "--cached", "--quiet"); err == nil {
		return nil // nothing staged
	}
	_, err := git(s.Root, "commit", "-q", "-m", msg)
	return err
}

// SyncStatus describes the store relative to the last fetched remote state.
type SyncStatus struct {
	Remote        bool // origin exists
	Tracking      bool // origin/gtix.dev is known locally
	Ahead, Behind int
	Dirty         bool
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
}

func (r SyncResult) String() string {
	s := fmt.Sprintf("pulled %d, pushed %d commit(s)", r.Pulled, r.Pushed)
	if len(r.Resolved) > 0 {
		s += "; auto-resolved " + strings.Join(r.Resolved, ", ")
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
				if err := s.rebase(&res); err != nil {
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

func (s *Store) rebase(res *SyncResult) error {
	_, err := git(s.Root, "rebase", "-q", Remote+"/"+Branch)
	for step := 0; err != nil; step++ {
		out, lerr := git(s.Root, "diff", "--name-only", "--diff-filter=U")
		files := strings.Fields(out)
		if lerr == nil && len(files) == 0 && step < 1000 && s.rebasing() {
			// the replayed commit became empty after taking upstream: drop it
			if _, serr := git(s.Root, "rebase", "--skip"); serr == nil {
				return nil
			} else {
				err = serr
				continue
			}
		}
		if lerr != nil || len(files) == 0 || step > 1000 {
			_, _ = git(s.Root, "rebase", "--abort")
			return fmt.Errorf("rebase failed and was aborted: %w", err)
		}
		for _, f := range files {
			if rerr := s.resolve(f); rerr != nil {
				_, _ = git(s.Root, "rebase", "--abort")
				return fmt.Errorf("resolving %s: %w", f, rerr)
			}
			res.Resolved = append(res.Resolved, filepath.Base(f))
		}
		_, err = git(s.Root, "rebase", "--continue")
	}
	return nil
}

// keepsClaim reports whether the upstream ticket holds a claim that the local side would take
// over with a competing claim: both are in progress or in review, for different people. A
// pushed claim is never overwritten by a later sync, so the clone that syncs second loses the
// race and `claim` notices it. A local release or hand-over (stop, reassignment to nobody)
// is not a competing claim and follows the newer-update rule.
func keepsClaim(upstream, local *ticket.Ticket) bool {
	active := func(t *ticket.Ticket) bool {
		return (t.Status == ticket.InProgress || t.Status == ticket.InReview) && t.Assignee != ""
	}
	return active(upstream) && active(local) && local.Assignee != upstream.Assignee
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
		case errA == nil && errB == nil && !a.Created.Equal(b.Created):
			return fmt.Errorf("%w: %s was created independently in two clones (%q and %q); "+
				"rename one with `gtix.dev edit` on its clone and sync again", ErrIDCollision, a.ID, a.Title, b.Title)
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
	if err := os.WriteFile(filepath.Join(s.Root, file), merged, 0o644); err != nil {
		return err
	}
	_, err := git(s.Root, "add", file)
	return err
}

// rebasing reports whether a rebase is stopped in the store worktree.
func (s *Store) rebasing() bool {
	out, err := git(s.Root, "rev-parse", "--git-path", "rebase-merge")
	if err != nil {
		return false
	}
	p := strings.TrimSpace(out)
	if !filepath.IsAbs(p) {
		p = filepath.Join(s.Root, p)
	}
	_, err = os.Stat(p)
	return err == nil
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
