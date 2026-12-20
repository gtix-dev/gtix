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

// gitCmd is git with args inside the store repository dir, set up as every store command
// is. Repository hooks are disabled: they guard the code, and the tickets branch must not
// run a code repository's lint or build hooks on every change.
func gitCmd(dir string, args ...string) *exec.Cmd {
	// core.symlinks=false: a link committed to the ticket branch is checked out as a plain
	// file, so nothing in the store can point outside it
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.symlinks=false"}, args...)...)
	// LC_ALL=C: gtix reads git's messages (a push rejected because another clone pushed
	// first), which a translated git would word differently.
	cmd.Env = append(storeEnv(), "GIT_EDITOR=true", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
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
	cmd.Env = append(storeEnv(), "LC_ALL=C") // its messages are read too ("not a git repository", "git version")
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

var formatContent = strconv.Itoa(FormatVersion) + "\n"

// branchReadme is what GitHub and friends show for the ticket branch: where it comes from.
const branchReadme = `# Tickets

This branch holds tickets, one markdown file per ticket with its log. It is managed by gtix,
https://gtix.dev, and has no history in common with any code branch: do not merge it.

` + "```sh" + `
go install gtix.dev/gtix@latest
gtix init   # in the code repository: checks the tickets out in a hidden directory
gtix list   # or: gtix mon
` + "```" + `
`

// InitOptions say where to create the store.
type InitOptions struct {
	Dir    string // a plain store in this directory (no git, no sync)
	Repo   string // a central repository for the tickets, instead of a branch of the code repository
	Branch string // the ticket branch; "" for the configured one, else gtix
	Shared bool   // also write the .gtix file, for the user to commit, so teammates use the same
	Adopt  bool   // switch this clone to what .gtix says, once nothing of the current store is unsynced
	PinDir bool   // with Dir: save it for the repository around the working directory (gtix.dir)
}

// InitWith creates the store. In plain mode (Dir) it creates Dir/tickets. In git mode the
// tickets live on a branch: of the code repository, checked out in a worktree at .git/gtix
// (fetched from origin when it exists there, else created), or of a central repository,
// cloned to .git/gtix. Where comes from the options, GTIX_REPO and GTIX_BRANCH, the clone's
// git config, or the .gtix file, in that order; init saves it to the clone's git config.
func InitWith(o InitOptions) (*Store, string, error) {
	p, perr := locate()
	if o.Dir != "" {
		return initDir(o, p, perr)
	}
	if perr != nil {
		if errors.Is(perr, ErrNotInitialized) {
			return nil, "", errors.New("not inside a git repository (use --dir for a plain store)")
		}
		return nil, "", perr
	}
	if p.dir != "" { // GTIX_DIR or gtix.dir decides, as for every command
		if o.Repo != "" || o.Branch != "" || o.Shared || o.Adopt { // a store made elsewhere would never be opened
			return nil, "", fmt.Errorf("%s names the store %s, which every command uses: %s first to set up the tickets with --repo, --branch, --shared or --adopt",
				p.from, ticket.Clean(p.dir, false), p.undo())
		}
		if !exists(filepath.Join(p.dir, "tickets")) { // nothing there (any more): a plain store
			return initDir(InitOptions{Dir: p.dir}, p, nil)
		}
		s, err := openDir(p.dir, p.from) // a store, which may need git (and a newer one)
		if err != nil {
			return nil, "", err
		}
		return s, "store already initialized: " + s.Where() + " (" + p.from + ")", nil
	}
	common, top := p.common, p.top
	if err := checkGit(); err != nil { // from here on a store of git's
		return nil, "", err
	}
	if o.Adopt {
		if o.Repo != "" || o.Branch != "" || o.Shared {
			return nil, "", errors.New("--adopt takes what .gtix says: no --repo, --branch or --shared with it")
		}
		if err := adopt(common, top); err != nil {
			return nil, "", err
		}
	}
	set, err := resolveSettings(top, Settings{Repo: o.Repo, Branch: o.Branch})
	if err != nil {
		return nil, "", err
	}
	if root := storeDir(common); exists(filepath.Join(root, "tickets")) {
		s := openAt(root, top)
		if (set.Repo != "" || set.Branch != "") && differs(set, s) {
			hint := "sync them, then remove " + root + " (and gtix.repo, gtix.branch from git config) and run init again"
			if set.From == SettingsFile {
				hint = "gtix init --adopt switches this clone to it once everything here is synced"
			}
			return nil, "", fmt.Errorf("the store at %s keeps %s, not %s (from %s); gtix does not move tickets on its own: %s",
				root, s.Where(), describeWhere(set.Repo, set.Branch), set.From, hint)
		}
		how := "store already initialized at " + root + " (" + s.Where() + ")"
		if f, ok := fileSettings(top); ok && differs(f, s) {
			how += "; " + SettingsFile + " names " + describeWhere(f.Repo, f.Branch) + ": gtix init --adopt switches to it once everything here is synced"
		}
		if o.Shared {
			w, err := writeShared(top, s, set)
			if err != nil {
				return nil, "", err
			}
			how += "; " + w
		}
		return s, how, nil
	}
	var s *Store
	var how string
	if set.Repo != "" {
		s, how, err = initCentral(common, top, set, o.Adopt)
	} else {
		s, how, err = initBranch(common, top, set.Branch)
	}
	if err != nil {
		return nil, "", err
	}
	if set.From != "" && set.From != "git config" {
		how += " (" + set.From + ")"
	}
	if err := pin(top, Settings{Repo: s.Central, Branch: pinnedBranch(s)}); err != nil {
		return nil, "", err
	}
	if o.Shared {
		w, err := writeShared(top, s, set)
		if err != nil {
			return nil, "", err
		}
		how += "; " + w
	}
	return s, how, nil
}

// writeShared writes the .gtix file that points teammates' clones at the store s, which
// init set up from set, and says what it did.
func writeShared(top string, s *Store, set Settings) (string, error) {
	file, _ := fileSettings(top)
	repo := shareable(top, s.Central, set, envSettings(), file)
	return WriteSettingsFile(top, Settings{Repo: repo, Branch: pinnedBranch(s)})
}

// initDir makes a plain store in o.Dir. A directory that GTIX_DIR or gtix.dir does not name
// is refused while one of them names another, since no command would open it; with PinDir
// the repository's commands use it from then on (git config gtix.dir).
func initDir(o InitOptions, p placement, perr error) (*Store, string, error) {
	abs, err := filepath.Abs(o.Dir)
	if err != nil {
		return nil, "", err
	}
	if p.dir != "" && p.dir != abs {
		return nil, "", fmt.Errorf("%s names the store %s, which every command uses, not %s: %s first",
			p.from, ticket.Clean(p.dir, false), abs, p.undo())
	}
	if o.PinDir {
		if perr != nil {
			return nil, "", perr
		}
		if root := storeDir(p.common); exists(filepath.Join(root, "tickets")) {
			return nil, "", fmt.Errorf("this repository has its store at %s already; gtix does not set up a second one", root)
		}
	}
	if err := os.MkdirAll(filepath.Join(abs, "tickets"), 0o755); err != nil {
		return nil, "", err
	}
	for name, content := range map[string]string{".gitignore": gitignore, FormatFile: formatContent} {
		if err := writeIfMissing(filepath.Join(abs, name), content); err != nil {
			return nil, "", err
		}
	}
	how := "created plain store " + abs
	switch {
	case p.dir == abs:
		how += " (" + p.from + ")"
	case o.PinDir:
		if _, err := git(p.top, "config", "--local", "gtix.dir", abs); err != nil {
			return nil, "", err
		}
		how += "; this repository uses it (git config gtix.dir)"
	default:
		how += "; commands use it with GTIX_DIR=" + abs
	}
	return &Store{Root: abs}, how, nil
}

// adopt takes this clone's store away so that init can set it up where .gtix says. It
// refuses while anything of the store is not on origin: the tickets stay where they were
// (gtix does not move them); moving them is for whoever changed .gtix.
func adopt(common, top string) error {
	f, ok := fileSettings(top)
	if !ok {
		return fmt.Errorf("there is no %s to adopt", SettingsFile)
	}
	if err := ValidateRepo(f.Repo); err != nil {
		return err
	}
	if err := ValidateBranch(f.Branch); err != nil {
		return err
	}
	root := storeDir(common)
	if exists(filepath.Join(root, "tickets")) {
		s := openAt(root, top)
		if !differs(f, s) {
			return pin(top, Settings{Repo: s.Central, Branch: pinnedBranch(s)})
		}
		st := s.Status()
		switch {
		case st.Dirty || st.Pending > 0:
			return fmt.Errorf("the store at %s has changes not committed yet: gtix sync first", root)
		case !st.Tracking:
			return fmt.Errorf("the store at %s has never been pushed: gtix sync first, so its tickets are not lost", root)
		case st.Ahead > 0:
			return fmt.Errorf("the store at %s has %d commit(s) not on origin: gtix sync first", root, st.Ahead)
		}
		if f.Repo != "" { // reachable before anything is taken away
			if _, err := git(top, "ls-remote", "--", f.Repo); err != nil {
				return fmt.Errorf("cannot reach %s, so this clone stays as it is: %w", ticket.Clean(f.Repo, false), err)
			}
		}
		if s.Central != "" {
			if err := os.RemoveAll(root); err != nil {
				return err
			}
		} else {
			if _, err := git(top, "worktree", "remove", "--force", root); err != nil {
				return err
			}
			if f.Repo != "" { // to a central repository: the code repository keeps no ticket refs (all on origin)
				_, _ = git(top, "branch", "-D", "--", s.Branch)
				_, _ = git(top, "update-ref", "-d", "refs/remotes/"+s.trackRef())
			}
		}
		Notify(fmt.Sprintf("left %s (everything there is on origin); now setting up %s", s.Where(), describeWhere(f.Repo, f.Branch)))
	}
	return pin(top, Settings{})
}

// pinnedBranch is the branch to save in git config: none for the default branch of the code
// repository, so the setting only appears when it says something.
func pinnedBranch(s *Store) string {
	if s.Central == "" && s.Branch == DefaultBranch {
		return ""
	}
	return s.Branch
}

// initBranch keeps the tickets on a branch of the code repository, checked out in a worktree.
// Without a configured branch it takes the one that exists, locally or on origin: gtix, else
// the earlier gtix.dev; and creates gtix when there is none.
func initBranch(common, top, branch string) (*Store, string, error) {
	if branch == "" {
		branch = DefaultBranch
		remote := hasRemote(top)
		for _, b := range []string{DefaultBranch, LegacyBranch} {
			if refExists(top, "refs/heads/"+b) || (remote && remoteBranchExists(top, b)) {
				branch = b
				break
			}
		}
	}
	root := filepath.Join(common, DefaultBranch)
	if branch == LegacyBranch { // where earlier versions, which may still run here, look for it
		root = filepath.Join(common, LegacyBranch)
	}
	s := &Store{Root: root, Git: true, Repo: top, Branch: branch}
	// a store worktree deleted by hand is still registered: forget it before adding it again
	forgetWorktree(root)
	how := ""
	switch {
	case refExists(top, "refs/heads/"+branch):
		if err := ticketBranch(top, "refs/heads/"+branch, branch); err != nil {
			return nil, "", err
		}
		how = "checked out existing branch " + branch
	case hasRemote(top) && remoteBranchExists(top, branch):
		if _, err := git(top, "fetch", "-q", Remote, s.trackSpec()); err != nil {
			return nil, "", err
		}
		if err := ticketBranch(top, "refs/remotes/"+s.trackRef(), branch); err != nil {
			return nil, "", err
		}
		if _, err := git(top, "branch", "--", branch, s.trackRef()); err != nil {
			return nil, "", err
		}
		how = "fetched branch " + branch + " from " + Remote
	}
	if how != "" {
		if _, err := git(top, "worktree", "add", root, branch); err != nil {
			return nil, "", err
		}
		if hasRemote(top) && remoteBranchExists(top, branch) {
			_, _ = git(root, "branch", "--set-upstream-to", s.trackRef())
		}
	} else {
		if _, err := git(top, "worktree", "add", "--orphan", "-b", branch, root); err != nil {
			return nil, "", err
		}
		how = "created orphan branch " + branch
	}
	if err := s.setUp(); err != nil {
		return nil, "", err
	}
	return s, fmt.Sprintf("%s; store at %s", how, root), nil
}

// initCentral keeps the tickets in a central repository: .git/gtix becomes a clone of it of
// its own, so the code repository holds no ticket ref that a push of it could publish. When
// the code repository already keeps tickets on a branch of its own, it says so and stops:
// moving them is the user's decision.
// ticketBranch refuses a branch that does not hold tickets: one without tickets/, or one
// that shares history with the code (a ticket branch starts from nothing). A mistyped
// --branch main, or a .gtix naming a code branch, would otherwise get the store's files
// committed onto the code, and pushed by the next sync.
func ticketBranch(top, ref, name string) error {
	if _, err := git(top, "cat-file", "-e", ref+":tickets"); err != nil {
		return fmt.Errorf("branch %s holds no tickets (a code branch?): name another branch for them", name)
	}
	if head, err := git(top, "rev-parse", "-q", "--verify", "HEAD"); err == nil && strings.TrimSpace(head) != "" {
		if _, err := git(top, "merge-base", "HEAD", ref); err == nil {
			return fmt.Errorf("branch %s shares history with the code: it is not a ticket branch", name)
		}
	}
	return nil
}

func initCentral(common, top string, set Settings, adopting bool) (*Store, string, error) {
	branch := set.Branch
	if branch == "" {
		branch = DefaultBranch
	}
	remote := hasRemote(top)
	for _, b := range []string{DefaultBranch, LegacyBranch} {
		// adopting, the team moved on: the branch it left is theirs to delete
		if !adopting && (refExists(top, "refs/heads/"+b) || (remote && remoteBranchExists(top, b))) {
			return nil, "", fmt.Errorf("this repository already keeps tickets on its branch %s; gtix does not move them on its own: "+
				"to use %s instead, copy them over (gtix export -A -c, then gtix import there), "+
				"commit a .gtix naming it, and run gtix init --adopt", b, set.Repo)
		}
	}
	root := filepath.Join(common, DefaultBranch)
	if exists(filepath.Join(root, ".git")) { // a clone with history: never thrown away here
		return nil, "", fmt.Errorf("%s holds a clone already; gtix does not delete it: sync it, then remove it by hand", root)
	}
	if err := os.RemoveAll(root); err != nil { // an empty or half-made directory
		return nil, "", err
	}
	if _, err := git(common, "init", "-q", "--initial-branch="+branch, "--", root); err != nil {
		return nil, "", err
	}
	if _, err := git(root, "remote", "add", Remote, set.Repo); err != nil {
		return nil, "", err
	}
	s := &Store{Root: root, Git: true, Repo: top, Branch: branch, Central: set.Repo}
	how := "created branch " + branch + " for " + set.Repo
	if _, err := git(root, "ls-remote", "--exit-code", "--heads", Remote, "refs/heads/"+branch); err == nil {
		if _, err := git(root, "fetch", "-q", Remote, s.trackSpec()); err != nil {
			return nil, "", err
		}
		if _, err := git(root, "reset", "-q", "--hard", s.trackRef()); err != nil {
			return nil, "", err
		}
		_, _ = git(root, "branch", "--set-upstream-to", s.trackRef())
		how = "fetched branch " + branch + " from " + set.Repo
	} else if exitCode(err) != 2 { // 2: reached, no such branch yet
		_ = os.RemoveAll(root)
		return nil, "", fmt.Errorf("cannot reach %s: %w", set.Repo, err)
	}
	if err := s.setUp(); err != nil {
		return nil, "", err
	}
	return s, fmt.Sprintf("%s; store at %s", how, root), nil
}

// setUp writes what every store has and commits it.
func (s *Store) setUp() error {
	if err := os.MkdirAll(filepath.Join(s.Root, "tickets"), 0o755); err != nil {
		return err
	}
	for name, content := range map[string]string{".gitattributes": gitattributes, ".gitignore": gitignore,
		"README.md": branchReadme, FormatFile: formatContent, "tickets/.keep": ""} {
		if err := writeIfMissing(filepath.Join(s.Root, name), content); err != nil {
			return err
		}
	}
	return s.commit("gtix: init")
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

// commit records every pending change of the store, if any. Ticket files are added with
// -f: an ignore rule of the user (core.excludesFile) or on the branch must not keep them, or
// their logs, out of the history without a word.
func (s *Store) commit(msg string) error {
	if _, err := git(s.Root, "add", "-A", "--", "."); err != nil {
		return err
	}
	var specs []string // only patterns that match: git refuses a pathspec that matches nothing
	for _, ext := range []string{"md", "jsonl"} {
		if found, _ := filepath.Glob(filepath.Join(s.Root, "tickets", "*."+ext)); len(found) > 0 {
			specs = append(specs, ":(glob)tickets/*."+ext)
		}
	}
	if len(specs) > 0 {
		if _, err := git(s.Root, append([]string{"add", "-A", "-f", "--"}, specs...)...); err != nil {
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
	msg := Saved + " (the next change or `gtix sync` commits it): " + e.Err.Error()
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
		if k, ok := strings.CutSuffix(key, ".pub"); ok {
			return "git signs commits with " + k + ": load it into your ssh-agent (ssh-add " + k + "), then run `gtix sync`"
		}
		return "git signs commits with an SSH key: load it into your ssh-agent (ssh-add), then run `gtix sync`"
	case "x509":
		return "git signs commits with an X.509 certificate: unlock it, then run `gtix sync`"
	}
	return "git signs commits with GPG: unlock the key in gpg-agent (for example by signing anything in a terminal), then run `gtix sync`"
}

// SyncStatus describes the store relative to the last fetched remote state.
type SyncStatus struct {
	Remote        bool // origin exists
	Tracking      bool // origin/<ticket branch> is known locally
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
	if !st.Remote || !refExists(s.Root, "refs/remotes/"+s.trackRef()) {
		return st
	}
	st.Tracking = true
	if out, err := git(s.Root, "rev-list", "--left-right", "--count", s.branch()+"..."+s.trackRef()); err == nil {
		if f := strings.Fields(out); len(f) == 2 {
			st.Ahead, _ = strconv.Atoi(f[0])
			st.Behind, _ = strconv.Atoi(f[1])
		}
	}
	return st
}

// pushRejected tells a push that lost a race (somebody pushed first: fetch and try again)
// from one that failed for another reason: access, network, a missing repository.
func pushRejected(err error) bool {
	low := strings.ToLower(err.Error())
	// "[remote rejected]" is not among them: that is a hook or a branch rule saying no, which
	// says the same on every try.
	for _, s := range []string{"[rejected]", "non-fast-forward", "fetch first", "stale info"} {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
}

// SyncResult summarizes one sync. It is what `gtix sync --json` prints: pulled and pushed
// count commits, resolved lists the files whose conflicts were resolved automatically,
// renamed the local tickets that got a new id ("old → new"), and changes what came in from
// the remote, one Change per event (see digestTicket), whether or not it is for the user.
type SyncResult struct {
	Pulled   int      `json:"pulled"`
	Pushed   int      `json:"pushed"`
	Resolved []string `json:"resolved"`
	Renamed  []string `json:"renamed"`
	Changes  []Change `json:"changes"`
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

// Sync rebases the local ticket branch onto its origin counterpart and pushes it. Conflicts on a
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
	if err := s.writable(); err != nil {
		return res, err
	}
	if err := s.commit("gtix: pending changes"); err != nil {
		return res, err
	}
	var base, tip string // the remote side of this sync: base..tip
	for attempt := 0; ; attempt++ {
		if remoteBranchExists(s.Root, s.branch()) {
			if _, err := git(s.Root, "fetch", "-q", Remote, s.trackSpec()); err != nil {
				return res, err
			}
			if v := s.formatAt(s.trackRef()); v > FormatVersion { // a newer gtix upgraded origin: do not write over it
				return res, fmt.Errorf("%w (origin has format %d, this gtix knows %d): upgrade gtix to sync here", ErrNewerFormat, v, FormatVersion)
			}
			st := s.Status()
			res.Pulled += st.Behind
			if st.Behind > 0 { // the digest spans from the first divergence to the last fetch
				if base == "" {
					base = revParse(s.Root, "merge-base", s.branch(), s.trackRef())
				}
				tip = revParse(s.Root, "rev-parse", "--verify", "-q", s.trackRef())
			}
			if st.Behind > 0 && st.Ahead > 0 {
				if err := s.rebaseSettling(&res); err != nil {
					return res, err
				}
			} else if st.Behind > 0 {
				if _, err := git(s.Root, "merge", "-q", "--ff-only", s.trackRef()); err != nil {
					return res, err
				}
			}
		}
		ahead := s.Status().Ahead
		if !s.Status().Tracking {
			out, _ := git(s.Root, "rev-list", "--count", s.branch())
			ahead, _ = strconv.Atoi(strings.TrimSpace(out))
		}
		if ahead == 0 {
			return s.synced(res, base, tip), nil
		}
		_, err := git(s.Root, "push", "-q", "-u", Remote, "refs/heads/"+s.branch()+":refs/heads/"+s.branch())
		if err == nil {
			res.Pushed += ahead
			return s.synced(res, base, tip), nil
		}
		// what was pulled is in the branch now and the next sync will not pull it again: a
		// failed push still says what came in
		if !pushRejected(err) { // not a race with another clone: retrying cannot help
			res.Changes = s.digest(base, tip, Actor())
			return res, fmt.Errorf("push to %s: %w", Remote, err)
		}
		if attempt == 2 {
			res.Changes = s.digest(base, tip, Actor())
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
	_, err := git(s.Root, "-c", "rebase.backend=merge", "rebase", "-q", s.trackRef())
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
	for l := range strings.SplitSeq(string(a)+"\n"+string(b), "\n") {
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
