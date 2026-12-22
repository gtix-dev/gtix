package coderepo

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gtix.dev/internal/ticket"
)

// Scopes bind code branches to a scope (a feature) in the local git config of the clone,
// branch.<name>.gtixScope: git never commits, pushes or merges it, renaming a branch
// carries it along and deleting the branch removes it. A branch without a binding inherits
// the scope of the branch it was created from, found in the reflog, and is bound to it on
// first use. An empty value binds a branch to no scope, which also stops inheritance.

const scopeKey = "gtixScope"

// ScopeInfo is the scope in effect and where it comes from.
type ScopeInfo struct {
	Name   string `json:"scope"`
	Branch string `json:"branch,omitempty"`
	How    How    `json:"how"` // one of the How constants
	From   string `json:"from,omitempty"`
}

// How says where the scope in effect comes from: ScopeInfo.How.
type How string

const (
	HowFlag      How = "--scope"    // the command line names it
	HowEnv       How = "GTIX_SCOPE" // the variable names it
	HowBound     How = "bound"      // the branch is bound to it
	HowInherited How = "inherited"  // just now, from the branch From
	HowNone      How = "none"       // the branch is bound to no scope
	HowUnbound   How = "unbound"
	HowDetached  How = "detached"
	HowNoGit     How = "no git"
)

// branchScope reads the binding of a branch: the scope and whether one is set at all.
func branchScope(branch string) (string, bool) {
	out, err := Git("config", "--get", "branch."+branch+"."+scopeKey)
	return out, err == nil
}

// CurrentScope resolves the scope for the working directory, binding the current branch
// when it inherits one.
func CurrentScope() (ScopeInfo, error) {
	if s := os.Getenv("GTIX_SCOPE"); s != "" {
		if err := ticket.ValidateScope(s); err != nil && s != ticket.NoScope {
			return ScopeInfo{}, fmt.Errorf("GTIX_SCOPE: %w", err)
		}
		return ScopeInfo{Name: s, How: HowEnv}, nil
	}
	if _, err := Git("rev-parse", "--git-dir"); err != nil {
		return ScopeInfo{How: HowNoGit}, nil
	}
	branch := Branch()
	if branch == "" {
		return ScopeInfo{How: HowDetached}, nil
	}
	if name, ok := branchScope(branch); ok {
		if name == "" {
			return ScopeInfo{Branch: branch, How: HowNone}, nil
		}
		return ScopeInfo{Name: name, Branch: branch, How: HowBound}, nil
	}
	name, from, ok := inheritScope(branch, map[string]bool{branch: true})
	if !ok {
		return ScopeInfo{Branch: branch, How: HowUnbound}, nil
	}
	if err := BindScope(branch, name); err != nil {
		return ScopeInfo{}, err
	}
	return ScopeInfo{Name: name, Branch: branch, How: HowInherited, From: from}, nil
}

// inheritScope finds the scope an unbound branch gets from the branches it may have been
// created from, following unbound ones up (path holds the branches on the way, against
// cycles). Every candidate must come to the same scope; a candidate bound to no scope, or
// one that is unbound all the way up, counts as no scope.
func inheritScope(b string, path map[string]bool) (name, from string, ok bool) {
	if len(path) > 8 {
		return "", "", false
	}
	n := 0
	for _, c := range createdFrom(b) {
		if path[c] {
			continue
		}
		cn, cf, cok := "", c, false
		if s, bound := branchScope(c); bound {
			cn, cok = s, s != ""
		} else {
			next := maps.Clone(path)
			next[c] = true
			cn, cf, cok = inheritScope(c, next)
		}
		if !cok {
			cn = ""
		}
		if n > 0 && cn != name {
			return "", "", false
		}
		name, from, n = cn, cf, n+1
	}
	return name, from, name != ""
}

// BindScope binds a branch to a scope; "" binds it to no scope.
func BindScope(branch, name string) error {
	if branch == "" {
		return errors.New("not on a branch: check out the feature branch, or set GTIX_SCOPE")
	}
	if name != "" && name != ticket.NoScope { // names can come from ticket files: never let one reach git as an option
		if err := ticket.ValidateScope(name); err != nil {
			return err
		}
	}
	if _, err := Git("config", "branch."+branch+"."+scopeKey, name); err != nil {
		return fmt.Errorf("bind %s to scope %q: %w", branch, name, err)
	}
	return nil
}

// reflogEntry is one line of a reflog file: "<old> <new> <who> <unixtime> <tz>\t<message>".
type reflogEntry struct {
	sha string
	at  int64
	msg string
}

func readReflog(path string) []reflogEntry {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []reflogEntry
	for l := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		head, msg, ok := strings.Cut(l, "\t")
		f := strings.Fields(head)
		if !ok || len(f) < 4 {
			continue
		}
		at, _ := strconv.ParseInt(f[len(f)-2], 10, 64)
		out = append(out, reflogEntry{sha: f[1], at: at, msg: msg})
	}
	return out
}

// checkout parses "checkout: moving from A to B".
func (e reflogEntry) checkout() (from, to string, ok bool) {
	rest, ok := strings.CutPrefix(e.msg, "checkout: moving from ")
	if !ok {
		return "", "", false
	}
	return strings.Cut(rest, " to ")
}

// createdFrom finds the local branches a branch may have been created from, in the reflogs.
//   - "git branch b base", "git switch -c b base": the branch's reflog names the parent.
//   - "git switch -c b", "git checkout -b b" record "Created from HEAD" and, in the same
//     second, a HEAD checkout from the parent into b.
//   - "git branch b", "git worktree add -b b ..." record "Created from HEAD" without a
//     checkout: the parent is the branch a worktree's HEAD was on at that moment, at the
//     commit b was created at.
//
// Every worktree's HEAD log is read, so a branch created in another worktree is found too.
// Two of these within the same second can be mistaken for each other.
func createdFrom(branch string) []string {
	common, err := Git("rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil
	}
	log := readReflog(filepath.Join(common, "logs", "refs", "heads", filepath.FromSlash(branch)))
	if len(log) == 0 {
		return nil
	}
	created := log[0]
	from, ok := strings.CutPrefix(created.msg, "branch: Created from ")
	if !ok {
		return nil
	}
	if from != "HEAD" {
		if b := localBranch(from); b != "" {
			return []string{b}
		}
		return localsOf(from) // created from a remote's branch (origin/X): the local X, or what tracks it
	}
	// every worktree: its HEAD log and the file naming its branch now
	type wt struct {
		log  []reflogEntry
		head string
	}
	heads := []wt{{readReflog(filepath.Join(common, "logs", "HEAD")), filepath.Join(common, "HEAD")}}
	dirs, _ := filepath.Glob(filepath.Join(common, "worktrees", "*"))
	slices.Sort(dirs)
	for _, d := range dirs {
		heads = append(heads, wt{readReflog(filepath.Join(d, "logs", "HEAD")), filepath.Join(d, "HEAD")})
	}
	// switch -c: the checkout into the branch right at its creation
	var parent string
	var when int64
	for _, h := range heads {
		for _, e := range h.log {
			if src, dst, ok := e.checkout(); ok && dst == branch && e.at >= created.at && e.at <= created.at+1 {
				if parent == "" || e.at < when {
					parent, when = src, e.at
				}
				break
			}
		}
	}
	if parent != "" {
		return onlyIf(localBranch(parent))
	}
	// Created without a checkout (git branch x, git worktree add -b x): the branch of the
	// worktree that was on the creation commit. A worktree's branch at that moment is where its
	// last checkout before went, or where its next checkout after came from, or, without
	// checkouts, the branch it is on now. When worktrees on several branches were all on that
	// commit, each of them is a candidate.
	found := map[string]bool{}
	for _, h := range heads {
		on, next, sha := "", "", ""
		for _, e := range h.log {
			if e.at > created.at {
				if src, _, ok := e.checkout(); ok && next == "" {
					next = src
				}
				continue
			}
			sha = e.sha
			if _, dst, ok := e.checkout(); ok {
				on = dst
			}
		}
		if on == "" {
			on = next
		}
		if on == "" {
			if b, err := os.ReadFile(h.head); err == nil {
				on = strings.TrimPrefix(strings.TrimSpace(string(b)), "ref: refs/heads/")
			}
		}
		if on != "" && on != branch && sha == created.sha {
			if b := localBranch(on); b != "" {
				found[b] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(found))
}

// localsOf finds the local branches that stand for a remote-tracking branch (origin/X): the
// local X, else the local branches whose upstream it is.
func localsOf(ref string) []string {
	ref = strings.TrimPrefix(ref, "refs/remotes/")
	if _, err := Git("show-ref", "--verify", "-q", "refs/remotes/"+ref); err != nil {
		return nil
	}
	remotes, _ := Git("remote")
	remote := "" // the longest remote the ref is under (remotes foo and foo/bar: foo/bar/x is foo/bar's)
	for r := range strings.FieldsSeq(remotes) {
		if strings.HasPrefix(ref, r+"/") && len(r) > len(remote) {
			remote = r
		}
	}
	name := strings.TrimPrefix(ref, remote+"/")
	if remote == "" || name == "HEAD" {
		return nil
	}
	if b := localBranch(name); b != "" {
		return []string{b}
	}
	out, _ := Git("for-each-ref", "--format=%(refname:lstrip=2) %(upstream)", "refs/heads/") // full names, never git's shortened heads/x
	var tracking []string
	for l := range strings.SplitSeq(out, "\n") {
		if b, up, ok := strings.Cut(l, " "); ok && up == "refs/remotes/"+ref {
			tracking = append(tracking, b)
		}
	}
	return tracking
}

func onlyIf(b string) []string {
	if b == "" {
		return nil
	}
	return []string{b}
}

// localBranch returns name if it is a local branch.
func localBranch(name string) string {
	name = strings.TrimPrefix(name, "refs/heads/")
	if _, err := Git("show-ref", "--verify", "-q", "refs/heads/"+name); err != nil {
		return ""
	}
	return name
}

// ScopeBranches lists the local branches bound to each scope in this clone, sorted; branches
// bound to no scope are under "".
func ScopeBranches() map[string][]string {
	out, err := Git("config", "--get-regexp", `^branch\..*\.`+strings.ToLower(scopeKey)+`$`)
	if err != nil || out == "" {
		return nil
	}
	by := map[string][]string{}
	for l := range strings.SplitSeq(out, "\n") {
		key, scope, _ := strings.Cut(l, " ")
		branch := strings.TrimSuffix(strings.TrimPrefix(key, "branch."), "."+strings.ToLower(scopeKey))
		by[scope] = append(by[scope], branch)
	}
	for _, bs := range by {
		slices.Sort(bs)
	}
	return by
}

// ResolveCommit gives the full hash of a commit of the code repository, or an error.
func ResolveCommit(ref string) (string, error) {
	if strings.HasPrefix(ref, "-") {
		return "", fmt.Errorf("%q is not a commit", ref)
	}
	out, err := Git("rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil || out == "" {
		return "", fmt.Errorf("%q is not a commit of this repository", ref)
	}
	return out, nil
}

// OnCurrentBranch reports whether a commit of the code repository is contained in HEAD.
func OnCurrentBranch(sha string) bool {
	_, err := Git("merge-base", "--is-ancestor", sha, "HEAD")
	return err == nil
}

// HeadCommit is the commit checked out in the code repository and how many files differ
// from it (uncommitted changes); "" when there is none.
func HeadCommit() (string, int) {
	sha, err := Git("rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return "", 0
	}
	out, _ := Git("status", "--porcelain", "--untracked-files=normal")
	n := 0
	for l := range strings.SplitSeq(out, "\n") {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	return sha, n
}

// CommitsSince counts the commits of HEAD that are not in sha, or -1 when sha is unknown.
func CommitsSince(sha string) int {
	if !OnCurrentBranch(sha) { // another branch: a count would mix in unrelated work
		return -1
	}
	out, err := Git("rev-list", "--count", sha+"..HEAD")
	if err != nil {
		return -1
	}
	n := 0
	fmt.Sscan(out, &n)
	return n
}
