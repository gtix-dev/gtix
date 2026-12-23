package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/safepath"
	"gtix.dev/internal/ticket"
)

// Where the tickets live. By default they are on a branch of the code repository, checked
// out in a hidden worktree and exchanged through the code repository's origin. With a
// central repository (gtix.repo) they live in another repository: the hidden directory is
// then a clone of its own, so no ticket ref ever exists in the code repository, and nothing
// done there (git push --all, --mirror) can publish them.

// DefaultBranch is the branch that holds the tickets unless configured otherwise.
const DefaultBranch = "gtix"

// LegacyBranch is the branch earlier versions used. Stores on it keep working unchanged:
// gtix finds them and stays on that branch, in the worktree .git/gtix.dev.
const LegacyBranch = "gtix.dev"

// Remote is the remote that sync uses: the code repository's origin, or for a central
// repository the origin of the store's own clone.
const Remote = "origin"

// SettingsFile is the optional file at the top of the code repository that names the
// ticket repository and branch for everyone who clones it, in git config syntax:
//
//	[gtix]
//		repo = git@example.com:team/tickets.git
//		branch = web
//
// gtix reads it only on an explicit `gtix init`, which saves what it found to the clone's
// git config (gtix.repo, gtix.branch). After that only the clone's own config counts: a
// change of the file does not redirect anybody's tickets without them running init again.
const SettingsFile = ".gtix"

// Settings name the ticket repository and branch, and where that came from.
type Settings struct {
	Repo   string // a URL of a central repository; "" for a branch of the code repository
	Branch string // the branch in that repository; "" for the default
	From   string // "--repo/--branch", "GTIX_REPO/GTIX_BRANCH", "git config" or ".gtix"
	given  string // Repo as written, before a relative path was made absolute
}

// ValidateRepo refuses what is not a repository URL or path: an option (a value starting
// with "-" would be read by git as one) and git's command transports.
func ValidateRepo(u string) error {
	switch {
	case u == "":
		return nil
	case strings.HasPrefix(u, "-"):
		return fmt.Errorf("repository %q: may not start with -", u)
	case strings.HasPrefix(u, "ext::"), strings.HasPrefix(u, "fd::"):
		return fmt.Errorf("repository %q: the ext:: and fd:: transports run commands; give a URL or a path", u)
	case strings.IndexFunc(u, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0:
		return fmt.Errorf("repository %q: contains a control character", u)
	}
	return nil
}

// absRepo makes a repository given as a relative path absolute, from base (the working
// directory for flags, the repository's top for .gtix): git resolves it from the store
// directory otherwise, inside .git. URLs and scp-like host:path stay as they are.
func absRepo(u, base string) string {
	if u == "" || filepath.IsAbs(u) || strings.Contains(u, "://") || strings.HasPrefix(u, "-") { // "-": left for ValidateRepo to refuse
		return u
	}
	if i := strings.IndexAny(u, ":/"); i > 0 && u[i] == ':' { // host:path
		return u
	}
	return filepath.Join(base, u)
}

// ValidateBranch refuses a branch name git would not take, or would read as an option.
func ValidateBranch(b string) error {
	if b == "" {
		return nil
	}
	if strings.HasPrefix(b, "-") {
		return fmt.Errorf("branch %q: may not start with -", b)
	}
	if _, err := coderepo.Git("check-ref-format", "--branch", b); err != nil {
		return fmt.Errorf("branch %q is not a valid branch name", b)
	}
	return nil
}

// pinned is what init saved to the clone's git config.
func pinned(top string) Settings {
	// --local: a gtix.branch in the user's global configuration is not a pin of this clone
	repo, _ := git(top, "config", "--local", "--get", "gtix.repo")
	branch, _ := git(top, "config", "--local", "--get", "gtix.branch")
	return Settings{Repo: strings.TrimSpace(repo), Branch: strings.TrimSpace(branch), From: "git config"}
}

// fileSettings is what the committed .gtix file says, if there is one.
func fileSettings(top string) (Settings, bool) {
	f := filepath.Join(top, SettingsFile)
	if _, err := os.Stat(f); err != nil || safepath.Confined(top, f) != nil {
		return Settings{}, false
	}
	repo, _ := git(top, "config", "-f", f, "--get", "gtix.repo")
	branch, _ := git(top, "config", "-f", f, "--get", "gtix.branch")
	given := strings.TrimSpace(repo) // a relative path is from the repository's top, for everyone
	return Settings{Repo: absRepo(given, top), Branch: strings.TrimSpace(branch), From: SettingsFile, given: given}, true
}

// envSettings is what GTIX_REPO and GTIX_BRANCH say; a relative path is from the working directory.
func envSettings() Settings {
	cwd, _ := os.Getwd()
	r := os.Getenv("GTIX_REPO")
	return Settings{Repo: absRepo(r, cwd), Branch: os.Getenv("GTIX_BRANCH"), From: "GTIX_REPO/GTIX_BRANCH", given: r}
}

// pinnedDir is the plain store init --dir saved for this repository; "" without one.
func pinnedDir(top string) string {
	d, _ := git(top, "config", "--local", "--get", "gtix.dir")
	return strings.TrimSpace(d)
}

// realPath is p with symbolic links resolved, or p when it cannot be.
func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// shareable is the repository to write into .gtix for a store whose central repository is
// central: a relative path as it was given (made relative to the top, where .gtix is read
// from), since teammates' clones are elsewhere; otherwise central itself.
func shareable(top, central string, given ...Settings) string {
	for _, g := range given { // a relative path given before (in .gtix too) keeps its spelling
		if g.given != "" && g.given != g.Repo && g.Repo == central {
			// git gives the top with links resolved (macOS: /var is /private/var), the
			// working directory may not: compare the same spelling of both
			if r, err := filepath.Rel(realPath(top), realPath(central)); err == nil {
				return filepath.ToSlash(r)
			}
		}
	}
	return central
}

// resolveSettings picks the settings for init: the flags, then GTIX_REPO and GTIX_BRANCH,
// then the clone's git config, then the .gtix file.
func resolveSettings(top string, flags Settings) (Settings, error) {
	choose := func() Settings {
		cwd, _ := os.Getwd()
		if flags.Repo != "" || flags.Branch != "" {
			flags.From, flags.given, flags.Repo = "--repo/--branch", flags.Repo, absRepo(flags.Repo, cwd)
			return flags
		}
		if e := envSettings(); e.Repo != "" || e.Branch != "" {
			return e
		}
		if p := pinned(top); p.Repo != "" || p.Branch != "" {
			return p
		}
		if f, ok := fileSettings(top); ok {
			return f
		}
		return Settings{}
	}
	s := choose()
	if err := ValidateRepo(s.Repo); err != nil {
		return s, err
	}
	return s, ValidateBranch(s.Branch)
}

// pin saves the settings init used to the clone's git config, so later commands follow them
// and not a .gtix file that changed meanwhile.
func pin(top string, s Settings) error {
	for key, val := range map[string]string{"gtix.repo": s.Repo, "gtix.branch": s.Branch} {
		if val == "" {
			_, _ = git(top, "config", "--unset", key)
			continue
		}
		if _, err := git(top, "config", key, val); err != nil {
			return err
		}
	}
	return nil
}

// WriteSettingsFile makes the .gtix file at the top of the code repository say exactly s,
// for the user to commit so that teammates' `gtix init` uses the same ticket repository and
// branch, and says what it did. A key s leaves empty is removed, so no earlier repository
// lingers; the default (the branch gtix of the code repository) needs no file at all.
func WriteSettingsFile(top string, s Settings) (string, error) {
	f := filepath.Join(top, SettingsFile)
	if err := safepath.Confined(top, f); err != nil {
		return "", err
	}
	_, statErr := os.Stat(f)
	had := statErr == nil
	if s.Repo == "" && s.Branch == "" && !had {
		return "the default needs no " + SettingsFile, nil
	}
	for key, val := range map[string]string{"gtix.repo": s.Repo, "gtix.branch": s.Branch} {
		if val == "" {
			if had {
				_, _ = git(top, "config", "-f", f, "--unset", key)
			}
			continue
		}
		if _, err := git(top, "config", "-f", f, key, val); err != nil {
			return "", err
		}
	}
	if s.Repo == "" && s.Branch == "" {
		if out, _ := git(top, "config", "-f", f, "--list"); strings.TrimSpace(out) == "" {
			if err := os.Remove(f); err != nil {
				return "", err
			}
			return "removed " + f + " (the default needs none): commit the removal", nil
		}
	}
	return "wrote " + f + ": commit it so teammates' `gtix init` uses the same", nil
}

// differs reports whether the .gtix settings name another place than the store's. A .gtix
// without a branch means the default: gtix, or for a branch store of an earlier version the
// gtix.dev init found then.
func differs(f Settings, s *Store) bool {
	if f.Repo != s.Central {
		return true
	}
	if f.Branch == "" {
		return s.Branch != DefaultBranch && (s.Central != "" || s.Branch != LegacyBranch)
	}
	return f.Branch != s.Branch
}

// checkPinned warns when the .gtix file names another ticket repository or branch than the
// one this clone uses: init pinned the earlier one, and gtix does not follow the file on its
// own.
func checkPinned(top string, s *Store) {
	f, ok := fileSettings(top)
	if !ok {
		return
	}
	if differs(f, s) {
		Notify(fmt.Sprintf("%s names %s, but this clone uses %s; gtix keeps what init pinned: gtix init --adopt switches to it once everything here is synced",
			SettingsFile, describeWhere(f.Repo, f.Branch), describeWhere(s.Central, s.Branch)))
	}
}

func describeWhere(repo, branch string) string {
	if branch == "" {
		branch = DefaultBranch
	}
	branch, repo = ticket.Clean(branch, false), ticket.Clean(repo, false) // .gtix is somebody else's text
	if repo == "" {
		return "branch " + branch + " of this repository"
	}
	return "branch " + branch + " of " + repo
}

// Where describes where the store's tickets live, for status and the monitor.
func (s *Store) Where() string {
	switch {
	case !s.Git:
		return "plain store " + s.Root
	case s.Central != "":
		return describeWhere(s.Central, s.Branch)
	}
	return describeWhere("", s.Branch)
}

// The format marker says which version of the store layout a store uses. A gtix that finds
// a newer one reads the tickets but refuses to change them, so an old binary on one machine
// cannot damage a store a newer one has upgraded. Stores are written as format 1, which every
// gtix knows; ShortFormat, from the commit that shortens the ids of a store on: a gtix that
// cannot follow renames made in another clone would bring the old tickets back.
const (
	FormatFile    = ".gtix-format"
	FormatVersion = 2 // the newest this gtix knows
	DefaultFormat = 1
	ShortFormat   = 2
)

// ErrNewerFormat means the store was written by a newer gtix.
var ErrNewerFormat = errors.New("this store uses a newer format than this gtix knows")

// format reads the store's format version: 0 when the marker is missing (stores made before
// it existed are version 1, and get the marker with their next change).
func (s *Store) format() (int, error) {
	b, err := os.ReadFile(filepath.Join(s.Root, FormatFile))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || v < 1 { // 0 means a missing marker; a written one starts at 1
		return 0, fmt.Errorf("%s: %q is not a format version", FormatFile, strings.TrimSpace(string(b)))
	}
	return v, nil
}

// formatAt is the format version a commit of the store carries; 0 without a marker.
func (s *Store) formatAt(rev string) int {
	out, err := git(s.Root, "show", rev+":"+FormatFile)
	if err != nil {
		return 0
	}
	v, _ := strconv.Atoi(strings.TrimSpace(out))
	return v
}

// writable refuses changes to a store of a newer format, and gives an older one its marker.
func (s *Store) writable() error {
	v, err := s.format()
	if err != nil {
		return err
	}
	if v > FormatVersion {
		return fmt.Errorf("%w (format %d, this gtix knows %d): upgrade gtix to change tickets here", ErrNewerFormat, v, FormatVersion)
	}
	if v == 0 {
		return os.WriteFile(filepath.Join(s.Root, FormatFile), []byte(formatContent), 0o644)
	}
	return nil
}

// MinGit is the oldest git gtix works with: `git worktree add --orphan` came with 2.42.
var MinGit = [2]int{2, 42}

var gitVersion = sync.OnceValues(func() ([3]int, error) {
	out, err := coderepo.Git("version")
	if err != nil {
		return [3]int{}, fmt.Errorf("git is not installed or not on PATH: %w", err)
	}
	return parseGitVersion(out)
})

func parseGitVersion(out string) ([3]int, error) {
	var v [3]int
	f := strings.Fields(out) // "git version 2.43.0" or "git version 2.39.3 (Apple Git-146)"
	if len(f) < 3 || f[0] != "git" || f[1] != "version" {
		return v, fmt.Errorf("cannot read the git version from %q", out)
	}
	for i, p := range strings.SplitN(f[2], ".", 4) {
		if i == 3 {
			break
		}
		n, err := strconv.Atoi(strings.TrimFunc(p, func(r rune) bool { return r < '0' || r > '9' }))
		if err != nil {
			if i == 0 {
				return v, fmt.Errorf("cannot read the git version from %q", out)
			}
			break
		}
		v[i] = n
	}
	return v, nil
}

// checkGit refuses a git older than MinGit, with what to do about it.
func checkGit() error {
	v, err := gitVersion()
	if err != nil {
		return err
	}
	if v[0] < MinGit[0] || (v[0] == MinGit[0] && v[1] < MinGit[1]) {
		return fmt.Errorf("gtix needs git %d.%d or newer, this is git %d.%d.%d: please upgrade git", MinGit[0], MinGit[1], v[0], v[1], v[2])
	}
	return nil
}

// Setup is what a repository already says about its tickets, for the init wizard: it asks
// only what is not decided yet, and offers what exists as the default.
type Setup struct {
	Top   string // the code repository's top directory; "" outside one
	Store bool   // a store is set up in this clone
	Where string // where init would keep the tickets, as decided so far; "" when nothing decides it
}

// Decided reports whether init has nothing to ask about where the tickets live.
func (s Setup) Decided() bool { return s.Where != "" }

// Inspect reads the Setup of the repository around the working directory. Outside one it
// returns an empty Setup: only a plain store is possible there.
func Inspect() Setup {
	p, err := locate()
	if err != nil {
		return Setup{}
	}
	s := Setup{Top: p.top}
	if p.dir != "" { // decided, as for every command
		s.Where = "in the directory " + ticket.Clean(p.dir, false) + " (" + p.from + ")"
		s.Store = exists(filepath.Join(p.dir, "tickets"))
		return s
	}
	if p.top == "" {
		return s
	}
	top, root := p.top, storeDir(p.common)
	// in the order init follows them; each step asks git only when the ones before decide nothing
	if exists(filepath.Join(root, "tickets")) {
		s.Store = true
		s.Where = "on the " + openAt(root, top).Where()
		return s
	}
	if env := envSettings(); env.Repo != "" || env.Branch != "" {
		s.Where = "on the " + describeWhere(env.Repo, env.Branch) + " (GTIX_REPO/GTIX_BRANCH)"
		return s
	}
	if pin := pinned(top); pin.Repo != "" || pin.Branch != "" {
		s.Where = "on the " + describeWhere(pin.Repo, pin.Branch)
		return s
	}
	if f, ok := fileSettings(top); ok {
		s.Where = "on the " + describeWhere(f.Repo, f.Branch) + " (" + SettingsFile + ")"
		return s
	}
	if b := existingTicketBranch(top); b != "" {
		s.Where = "on the " + describeWhere("", b)
	}
	return s
}

// existingTicketBranch is the first ticket branch (gtix, then gtix.dev) this clone or its origin
// has; "" with neither.
func existingTicketBranch(top string) string {
	remote := hasRemote(top)
	for _, b := range []string{DefaultBranch, LegacyBranch} {
		if _, err := git(top, "show-ref", "--verify", "-q", "refs/heads/"+b); err == nil || (remote && remoteBranchExists(top, b)) {
			return b
		}
	}
	return ""
}
