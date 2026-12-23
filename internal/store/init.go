package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gtix.dev/internal/ticket"
)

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
		if p.from == foundPlain && (o.Repo != "" || o.Branch != "" || o.Shared || o.Adopt) { // a store above, outside git
			return nil, "", errors.New("not inside a git repository (use --dir for a plain store)")
		}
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
	if p.dir != "" && p.dir != abs && p.from != foundPlain { // a store further up does not stop one here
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
	case p.top == "" && filepath.Base(abs) == PlainDir:
		how += "; commands find it from " + filepath.Dir(abs) + " and the directories below it"
	case p.top == "":
		how += "; commands find it only with GTIX_DIR: export GTIX_DIR=" + abs + " (in your shell profile, say), or use the name " + PlainDir + ", which they find"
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
