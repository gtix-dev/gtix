// Package store keeps gtix tickets on disk and, in git mode, commits every change to a
// dedicated branch: of the code repository (gtix by default), or of a central repository.
//
// Layout of the store root:
//
//	tickets/<id>.md      ticket: YAML frontmatter + markdown description
//	tickets/<id>.jsonl   append-only log, merged with git's union driver
//	.gitattributes       *.jsonl merge=union
//	.lock                local writer lock (ignored by git)
package store

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/ticket"
)

// ErrNotInitialized means no store was found for the current directory.
var ErrNotInitialized = errors.New("no gtix store here: run `gtix init` in a git repository, `gtix init --dir " + PlainDir + "` anywhere else, or set GTIX_DIR")

// PlainDir is the plain store's usual directory: outside a git repository, commands find it in
// the working directory or the nearest directory above it that has one.
const PlainDir = ".gtix-tickets"

// foundPlain is the placement's from for a PlainDir found that way.
const foundPlain = "found " + PlainDir

// Store is an opened ticket store.
type Store struct {
	Root    string // store directory: a worktree of the code repository, or a clone of Central
	Git     bool   // commit changes and allow sync
	Repo    string // the code repository the store belongs to, "" in plain mode and GTIX_DIR
	Branch  string // the branch that holds the tickets, in git mode
	Central string // the central repository's URL when the tickets live there, else ""
}

// branch is the ticket branch, DefaultBranch for a store opened without one.
func (s *Store) branch() string {
	if s.Branch == "" {
		return DefaultBranch
	}
	return s.Branch
}

// trackRef is the remote-tracking ref of the ticket branch.
func (s *Store) trackRef() string { return Remote + "/" + s.branch() }

// trackSpec fetches the ticket branch into its remote-tracking ref explicitly, so sync also
// works in shallow and single-branch clones whose configured refspec does not cover it.
func (s *Store) trackSpec() string {
	return "+refs/heads/" + s.branch() + ":refs/remotes/" + Remote + "/" + s.branch()
}

// headBranch is the branch checked out in dir, "" when there is none. coderepo.Branch does the
// same for the code repository; this one reads another directory (the store's worktree or
// clone) with the store's git environment, so it stays apart.
func headBranch(dir string) string {
	out, err := git(dir, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// rebasedBranch is the branch a rebase stopped in the store is of (HEAD is on none then), "" when
// there is none.
func (s *Store) rebasedBranch() string {
	for _, dir := range []string{"rebase-merge", "rebase-apply"} {
		if name, err := os.ReadFile(filepath.Join(s.adminDir(), dir, "head-name")); err == nil {
			if b, ok := strings.CutPrefix(strings.TrimSpace(string(name)), "refs/heads/"); ok {
				return b
			}
		}
	}
	return ""
}

// openAt opens the store whose files are at root (a worktree or a clone), reading its branch
// and, for a clone, the central repository it came from.
func openAt(root, repo string) *Store {
	s := &Store{Root: root, Git: true, Repo: repo, Branch: headBranch(root)}
	if s.Branch == "" {
		s.Branch = s.rebasedBranch()
	}
	if fi, err := os.Stat(filepath.Join(root, ".git")); err == nil && fi.IsDir() {
		url, _ := git(root, "config", "--get", "remote."+Remote+".url")
		s.Central = strings.TrimSpace(url)
	}
	return s
}

// Open finds the store: $GTIX_DIR if set, else the store directory (storeDir: .git/gtix, or
// .git/gtix.dev of earlier versions) of the repository that contains the working directory.
func Open() (*Store, error) {
	p, err := locate()
	if err != nil {
		return nil, err
	}
	if p.dir != "" {
		return openDir(p.dir, p.from)
	}
	common, top := p.common, p.top
	if err := checkGit(); err != nil {
		return nil, err
	}
	root := storeDir(common)
	if _, err := os.Stat(filepath.Join(root, "tickets")); err != nil {
		if err := restore(common, top, root); err != nil {
			return nil, err
		}
		root = storeDir(common) // a store on gtix.dev is set up where earlier versions look for it
	}
	if err := repairWorktree(root); err != nil {
		return nil, err
	}
	s := openAt(root, top)
	checkPinned(top, s)
	return s, nil
}

// openDir opens a store in a directory of its own: a plain one, or a checkout of a ticket
// branch, which then commits and syncs. Only a checkout whose commit has the tickets (and
// the format marker, or the name of a ticket branch) counts: a code repository given here
// stays a plain store, or gtix would commit (and sync) the code branch, and a plain store's
// own files never make it one.
func openDir(dir, from string) (*Store, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(abs, "tickets")); err != nil {
		return nil, fmt.Errorf("%s names %s, which has no tickets/ directory: `gtix init` sets it up", from, abs)
	}
	if exists(filepath.Join(abs, ".git")) { // a checkout: only git can say whether of a ticket branch
		if _, err := gitVersion(); err != nil { // any git can say; a guess could write a ticket branch without commits
			return nil, fmt.Errorf("%s is a git checkout, and telling whether it holds a ticket branch needs git: %w", abs, err)
		}
	}
	head := headBranch(abs)
	isStore := head != "" && treeHas(abs, "tickets") && (treeHas(abs, FormatFile) || head == DefaultBranch || head == LegacyBranch)
	if isStore { // and abs is the top of that checkout (paths may differ by symlinks)
		prefix, err := git(abs, "rev-parse", "--show-prefix")
		isStore = err == nil && strings.TrimSpace(prefix) == ""
	}
	if !isStore {
		return &Store{Root: abs}, nil // a plain store, in a code repository's top too: no git needed
	}
	if err := checkGit(); err != nil { // a git store needs a git new enough for it
		return nil, err
	}
	return openAt(abs, ""), nil // a clone of a central repository names it, as .git/gtix does
}

// treeHas reports whether the checked-out commit of dir has the path.
func treeHas(dir, path string) bool {
	_, err := git(dir, "cat-file", "-e", "HEAD:"+path)
	return err == nil
}

// restore sets up a store whose directory is gone (deleted by hand), from what init saved
// for this clone, never from .gtix, which only init reads. A central clone that is still
// there only lost files: they are checked out again, so commits not pushed yet survive.
// A fresh clone of a repository that keeps its tickets on a branch is set up the same way,
// from the branch the clone already has from origin.
func restore(common, top, root string) error {
	p := pinned(top)
	if p.Repo != "" && exists(filepath.Join(root, ".git")) {
		if _, err := git(root, "checkout", "HEAD", "--", "."); err != nil {
			return fmt.Errorf("restore the store at %s: %w", root, err)
		}
		Notify("the store's files were missing; checked them out again at " + root)
		return nil
	}
	o := InitOptions{Repo: p.Repo, Branch: p.Branch}
	first := false
	if p.Repo == "" {
		if o.Branch = branchToRestore(top, p.Branch); o.Branch == "" {
			if p.Branch != "" { // init pinned a branch that is gone: not for gtix to guess
				return ErrNotInitialized
			}
			if _, ok := fileSettings(top); ok {
				return notInitialized{"no gtix store in this clone yet: this repository's " + SettingsFile +
					" says where its tickets are; `gtix init` sets this clone up from it"}
			}
			if o.Branch = branchOnOrigin(top); o.Branch == "" {
				return ErrNotInitialized
			}
			first = true
		}
	}
	s, _, err := InitWith(o)
	if err != nil {
		if first {
			return fmt.Errorf("set up the store from %s/%s: %w", Remote, o.Branch, err)
		}
		return fmt.Errorf("restore the store: %w", err)
	}
	if first {
		Notify("first use in this clone: set up the store from " + Remote + "/" + o.Branch + " at " + s.Root +
			"; `gtix init --wizard` connects agents (AGENTS.md, harnesses)")
		return nil
	}
	Notify("the store was missing; set it up again at " + s.Root + " (" + s.Where() + ")")
	return nil
}

// notInitialized is ErrNotInitialized with a hint that fits the repository.
type notInitialized struct{ msg string }

func (e notInitialized) Error() string        { return e.msg }
func (e notInitialized) Is(target error) bool { return target == ErrNotInitialized }

// branchOnOrigin is the ticket branch that a clone has from origin without a local branch
// of it, as a fresh clone has: gtix, else the earlier gtix.dev; "" when origin has neither.
// Only refs the clone already has count, so no command waits on the network for this.
func branchOnOrigin(top string) string {
	for _, b := range []string{DefaultBranch, LegacyBranch} {
		if refExists(top, "refs/remotes/"+Remote+"/"+b) {
			return b
		}
	}
	return ""
}

// branchToRestore is the ticket branch of the code repository that a missing worktree held:
// the pinned one, else the default, else the earlier name; "" when none exists.
func branchToRestore(top, pinnedBranch string) string {
	for _, b := range []string{pinnedBranch, DefaultBranch, LegacyBranch} {
		if b != "" && refExists(top, "refs/heads/"+b) {
			return b
		}
	}
	return ""
}

// storeDir is the hidden store directory in the repository's git directory: .git/gtix, or
// .git/gtix.dev for a store that earlier versions made (they look for it there).
func storeDir(common string) string {
	legacy := filepath.Join(common, LegacyBranch)
	if _, err := os.Stat(filepath.Join(legacy, "tickets")); err == nil {
		if _, err := os.Stat(filepath.Join(common, DefaultBranch, "tickets")); err != nil {
			return legacy
		}
	}
	return filepath.Join(common, DefaultBranch)
}

// repairWorktree fixes the links between the repository and the store worktree, which hold
// absolute paths and break when the repository is moved or copied. It only writes inside
// this repository: after a copy, "git worktree repair" would rewrite the original's link.
func repairWorktree(root string) error {
	linkPath := filepath.Join(root, ".git")
	link, err := os.ReadFile(linkPath)
	if err != nil {
		return nil // not a linked worktree; nothing to repair
	}
	gitdir := filepath.Clean(strings.TrimSpace(strings.TrimPrefix(string(link), "gitdir:")))
	own := filepath.Join(filepath.Dir(root), "worktrees", filepath.Base(gitdir))
	if gitdir != own { // moved or copied: the link points into another (or no) repository
		if _, err := os.Stat(own); err != nil {
			return fmt.Errorf("store worktree %s: its git data %s is missing", root, own)
		}
		if err := os.WriteFile(linkPath, []byte("gitdir: "+own+"\n"), 0o644); err != nil {
			return err
		}
	}
	back := filepath.Join(own, "gitdir")
	if cur, err := os.ReadFile(back); err != nil || filepath.Clean(strings.TrimSpace(string(cur))) != linkPath {
		return os.WriteFile(back, []byte(linkPath+"\n"), 0o644)
	}
	return nil
}

// adminDir is the git directory of the store worktree (<common>/worktrees/<name>).
func (s *Store) adminDir() string {
	link, err := os.ReadFile(filepath.Join(s.Root, ".git"))
	if err != nil {
		return filepath.Join(s.Root, ".git")
	}
	return filepath.Clean(strings.TrimSpace(strings.TrimPrefix(string(link), "gitdir:")))
}

// refsDir is where the store's branch refs are: the code repository's git directory for a
// worktree (<common>/worktrees/<name> is two levels below it), the store's own for a clone.
func (s *Store) refsDir() string {
	admin := s.adminDir()
	if admin == filepath.Join(s.Root, ".git") {
		return admin
	}
	return filepath.Dir(filepath.Dir(admin))
}

// placement is where the store is. Open, init and the init wizard all take it from locate,
// so they never disagree about it.
type placement struct {
	dir, from   string // a store in a directory of its own and what names it (GTIX_DIR or gtix.dir); "" for the repository's store
	common, top string // the code repository; "" outside one
}

// undo is how to stop dir being the store.
func (p placement) undo() string {
	switch p.from {
	case "GTIX_DIR":
		return "unset GTIX_DIR"
	case foundPlain:
		return "remove or rename " + p.dir
	}
	return "git config --unset gtix.dir"
}

// locate decides where the store is, in this order: GTIX_DIR; the plain directory init saved
// for the repository (git config gtix.dir); the repository's store directory (storeDir);
// outside a repository, the nearest PlainDir (here or above).
func locate() (placement, error) {
	common, top, rerr := locateRepo()
	if d := os.Getenv("GTIX_DIR"); d != "" {
		abs, err := filepath.Abs(d)
		if err != nil {
			return placement{}, err
		}
		p := placement{dir: abs, from: "GTIX_DIR"} // a plain store needs neither git nor a repository
		if rerr == nil {
			p.common, p.top = common, top
		}
		return p, nil
	}
	if rerr != nil {
		if errors.Is(rerr, ErrNotInitialized) {
			if d := nearestPlain(); d != "" {
				return placement{dir: d, from: foundPlain}, nil
			}
		}
		return placement{}, rerr
	}
	p := placement{common: common, top: top}
	if d := pinnedDir(top); d != "" {
		if !filepath.IsAbs(d) { // set by hand: from the top, as everything of the repository's
			d = filepath.Join(top, d)
		}
		p.dir, p.from = filepath.Clean(d), "git config gtix.dir"
	}
	return p, nil
}

// nearestPlain is the PlainDir with tickets in the working directory or the nearest directory
// above it, "" if none. Only the user's own counts (ownedByMe).
func nearestPlain() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		if d := filepath.Join(dir, PlainDir); exists(filepath.Join(d, "tickets")) && ownedByMe(d) {
			return d
		}
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		dir = up
	}
}

// locateRepo returns the git directory shared by all worktrees of the code repository around
// the working directory, and the top of its working tree.
func locateRepo() (common, top string, err error) {
	// from a hook: the working directory decides, not GIT_DIR
	out, err := coderepo.Git("rev-parse", "--path-format=absolute", "--git-common-dir", "--show-toplevel")
	if err != nil {
		// say the real cause: no git, too old a git, or a repository git refuses to read
		// (one owned by somebody else, say); only "not a git repository" is none here
		if gerr := checkGit(); gerr != nil {
			return "", "", gerr
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) && !strings.Contains(string(ee.Stderr), "not a git repository") {
			msg, _, _ := strings.Cut(strings.TrimSpace(string(ee.Stderr)), "\n")
			return "", "", fmt.Errorf("git cannot read the repository here: %s", ticket.Clean(msg, false))
		}
		return "", "", ErrNotInitialized
	}
	lines := strings.Split(out, "\n")
	if len(lines) < 2 {
		return "", "", ErrNotInitialized
	}
	return lines[0], lines[1], nil
}

func (s *Store) ticketsDir() string { return filepath.Join(s.Root, "tickets") }

func (s *Store) path(id, ext string) string { return filepath.Join(s.ticketsDir(), id+ext) }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }
