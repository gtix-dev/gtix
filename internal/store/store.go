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
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"gtix.dev/internal/ticket"
)

// ErrNotInitialized means no store was found for the current directory.
var ErrNotInitialized = errors.New("no gtix store here: run `gtix init` inside a git repository, or set GTIX_DIR")

var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidateID rejects ids that are not safe as file names.
func ValidateID(id string) error {
	if !validID.MatchString(id) {
		return fmt.Errorf("invalid ticket id %q", id)
	}
	return nil
}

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

// headBranch is the branch checked out in dir, "" when there is none.
func headBranch(dir string) string {
	out, err := git(dir, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// openAt opens the store whose files are at root (a worktree or a clone), reading its branch
// and, for a clone, the central repository it came from.
func openAt(root, repo string) *Store {
	s := &Store{Root: root, Git: true, Repo: repo, Branch: headBranch(root)}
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
	if p.Repo == "" {
		if o.Branch = branchToRestore(top, p.Branch); o.Branch == "" {
			return ErrNotInitialized
		}
	}
	s, _, err := InitWith(o)
	if err != nil {
		return fmt.Errorf("restore the store: %w", err)
	}
	Notify("the store was missing; set it up again at " + s.Root + " (" + s.Where() + ")")
	return nil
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
	if p.from == "GTIX_DIR" {
		return "unset GTIX_DIR"
	}
	return "git config --unset gtix.dir"
}

// locate decides where the store is, in this order: GTIX_DIR; the plain directory init saved
// for the repository (git config gtix.dir); the repository's store directory (storeDir).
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

// locateRepo returns the git directory shared by all worktrees of the code repository around
// the working directory, and the top of its working tree.
func locateRepo() (common, top string, err error) {
	// from a hook: the working directory decides, not GIT_DIR
	out, err := codeCmd("rev-parse", "--path-format=absolute", "--git-common-dir", "--show-toplevel")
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

func (s *Store) ticketsDir() string         { return filepath.Join(s.Root, "tickets") }
func (s *Store) path(id, ext string) string { return filepath.Join(s.ticketsDir(), id+ext) }

// Actor names who acts: $GTIX_ACTOR, else git user.name, else $USER.
func Actor() string {
	if a := os.Getenv("GTIX_ACTOR"); a != "" {
		return a
	}
	if n, err := codeCmd("config", "user.name"); err == nil && n != "" {
		return n
	}
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "unknown"
}

// CodeBranch is the branch checked out in the working directory, "" outside git.
func CodeBranch() string {
	out, err := codeCmd("symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return "" // outside git, or a detached HEAD: no branch to record
	}
	return out
}

// NewID returns an unused id: <prefix>-<hex>. The prefix is $GTIX_PREFIX, else the one most
// tickets of the store have, else "gt"; the hex part is as long as theirs (at least 6
// digits), else 10. Ids made by clones that work offline can collide; sync then renames the
// local ticket.
func (s *Store) NewID() (string, error) {
	prefix, digits := s.idFormat()
	if p := os.Getenv("GTIX_PREFIX"); p != "" {
		prefix = p
	}
	for range 20 {
		b := make([]byte, (digits+1)/2)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		id := prefix + "-" + hex.EncodeToString(b)[:digits]
		if _, err := os.Stat(s.path(id, ".md")); errors.Is(err, fs.ErrNotExist) {
			return id, nil
		}
	}
	return "", errors.New("could not find a free ticket id")
}

// idFormat is the prefix and hex length most tickets of the store have.
func (s *Store) idFormat() (string, int) {
	ents, _ := os.ReadDir(filepath.Join(s.Root, "tickets"))
	type format struct {
		prefix string
		digits int
	}
	count := map[format]int{}
	best, most := format{"gt", 10}, 0
	for _, e := range ents {
		stem, ok := strings.CutSuffix(e.Name(), ".md")
		i := strings.LastIndexByte(stem, '-')
		if !ok || i <= 0 || ValidateID(stem) != nil {
			continue
		}
		h := stem[i+1:]
		if len(h) < 6 || strings.Trim(h, "0123456789abcdef") != "" {
			continue
		}
		f := format{stem[:i], min(len(h), 32)}
		if count[f]++; count[f] > most || count[f] == most && f.prefix+fmt.Sprint(f.digits) < best.prefix+fmt.Sprint(best.digits) {
			best, most = f, count[f]
		}
	}
	return best.prefix, best.digits
}

// Get reads one ticket.
func (s *Store) Get(id string) (*ticket.Ticket, error) {
	if err := ValidateID(id); err != nil {
		return nil, err
	}
	data, err := readRegular(s.path(id, ".md"), maxTicketSize)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("ticket %s not found", id)
	}
	if err != nil {
		return nil, err
	}
	t, err := ticket.Parse(data)
	if err == nil {
		err = checkID(t, id)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", id, err)
	}
	return t, nil
}

// checkID rejects a ticket file whose id is not its file name: working on it would write to
// the other ticket.
func checkID(t *ticket.Ticket, stem string) error {
	if t.ID != stem {
		return fmt.Errorf("its id is %q, not the file name: fix one of them", t.ID)
	}
	return nil
}

// Size limits for reading ticket files: a broken or hostile file must not exhaust memory.
const (
	maxTicketSize = 4 << 20
	maxLogSize    = 64 << 20
)

// readRegular reads a regular file, never through a symbolic link (the ticket branch comes
// from other clones, and a link could point anywhere), and refuses files over max bytes.
func readRegular(path string, max int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, errors.New("is a symbolic link, not a ticket file")
		}
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if info.Size() > max {
		return nil, fmt.Errorf("too large (%d bytes, at most %d)", info.Size(), max)
	}
	return io.ReadAll(io.LimitReader(f, max+1))
}

// Exists reports whether a ticket file is there, readable or not.
func (s *Store) Exists(id string) bool {
	_, err := os.Lstat(s.path(id, ".md"))
	return err == nil
}

// Resolve expands a unique id prefix or suffix to a full id.
func (s *Store) Resolve(partial string) (string, error) {
	if err := ValidateID(partial); err != nil {
		return "", err
	}
	if _, err := os.Stat(s.path(partial, ".md")); err == nil {
		return partial, nil
	}
	entries, err := os.ReadDir(s.ticketsDir())
	if err != nil {
		return "", err
	}
	var hits []string
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".md")
		if ok && ValidateID(id) == nil && (strings.HasPrefix(id, partial) || strings.HasSuffix(id, partial)) {
			hits = append(hits, id)
		}
	}
	switch len(hits) {
	case 0:
		return "", fmt.Errorf("ticket %s not found", partial)
	case 1:
		return hits[0], nil
	}
	return "", fmt.Errorf("ambiguous id %s: %s", partial, strings.Join(hits, ", "))
}

// CheckSize says whether Put would accept the ticket, so that a caller writing many (an
// import) can refuse before it writes the first.
func CheckSize(t *ticket.Ticket) error {
	_, err := rendered(t)
	return err
}

func rendered(t *ticket.Ticket) ([]byte, error) {
	data, err := t.Render()
	if err != nil {
		return nil, err
	}
	if len(data) > maxTicketSize { // readers refuse it: do not write what cannot be read back
		return nil, fmt.Errorf("ticket %s would be %d bytes, at most %d: shorten the description", t.ID, len(data), maxTicketSize)
	}
	return data, nil
}

// Put writes a ticket. Call it inside Mutate.
func (s *Store) Put(t *ticket.Ticket) error {
	if err := ValidateID(t.ID); err != nil {
		return err
	}
	data, err := rendered(t)
	if err != nil {
		return err
	}
	tmp := s.path(t.ID, ".md.tmp")
	if err := writeNew(tmp, data); err != nil {
		return err
	}
	return os.Rename(tmp, s.path(t.ID, ".md"))
}

// Append adds an entry to the ticket's log. Call it inside Mutate.
func (s *Store) Append(e ticket.Entry) error {
	if err := ValidateID(e.Ticket); err != nil {
		return err
	}
	if _, err := s.Get(e.Ticket); err != nil { // no log for a missing or refused ticket file
		return err
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.path(e.Ticket, ".jsonl"), os.O_CREATE|os.O_APPEND|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o644)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return fmt.Errorf("log of %s is a symbolic link: refusing to write through it", e.Ticket)
		}
		return err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return fmt.Errorf("log of %s is not a regular file", e.Ticket)
	}
	// A write cut short by a crash leaves a last line without its newline: end it, so the
	// new entry is not glued onto it and both become unreadable.
	if info, err := f.Stat(); err == nil && info.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, info.Size()-1); err == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// Log reads a ticket's log in time order.
func (s *Store) Log(id string) ([]ticket.Entry, error) {
	if err := ValidateID(id); err != nil {
		return nil, err
	}
	data, err := readRegular(s.path(id, ".jsonl"), maxLogSize)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	log, _ := parseLog(data)
	return log, nil
}

// parseLog reads a JSONL log, skipping lines that do not parse; it returns how many it
// skipped (a write cut short by a crash, a bad hand edit).
func parseLog(data []byte) ([]ticket.Entry, int) {
	var out []ticket.Entry
	bad := 0
	// The file is already in memory (and bounded by the read): split it in place rather than
	// through a Scanner, whose buffer per log was most of what loading a large store allocated.
	for line := range bytes.Lines(data) {
		var e ticket.Entry
		switch {
		case len(bytes.TrimSpace(line)) == 0:
		case json.Unmarshal(line, &e) == nil:
			e.Clean()
			out = append(out, e)
		default:
			bad++
		}
	}
	slices.SortStableFunc(out, func(a, b ticket.Entry) int { return a.TS.Compare(b.TS) })
	return out, bad
}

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

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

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

// Snapshot is the whole store at one moment.
type Snapshot struct {
	Tickets []*ticket.Ticket
	Logs    map[string][]ticket.Entry
	Errors  []string // files that could not be parsed
}

// LastActivity maps each ticket to the time of its newest log entry or update; for work in
// progress, to its assignee's last entry.
func (sn *Snapshot) LastActivity() map[string]time.Time {
	m := make(map[string]time.Time, len(sn.Tickets))
	for _, t := range sn.Tickets {
		m[t.ID] = t.Updated
		if l := sn.Logs[t.ID]; len(l) > 0 && l[len(l)-1].TS.After(m[t.ID]) {
			m[t.ID] = l[len(l)-1].TS
		}
		if t.Status != ticket.InProgress || t.Assignee == "" {
			continue
		}
		// Work in progress is as fresh as its assignee's last entry (or the start): edits by
		// others (re-parenting, labels) do not show that anyone still works on it.
		var own time.Time
		for _, e := range sn.Logs[t.ID] {
			if (e.Actor == t.Assignee || e.To == ticket.InProgress) && e.TS.After(own) {
				own = e.TS
			}
		}
		if !own.IsZero() {
			m[t.ID] = own
		}
	}
	return m
}

// Recent returns the newest n log entries across all tickets, newest first.
func (sn *Snapshot) Recent(n int) []ticket.Entry {
	ids := make([]string, 0, len(sn.Logs))
	for id := range sn.Logs {
		ids = append(ids, id)
	}
	slices.Sort(ids) // map order is random: fix it so equal timestamps keep their order
	var all []ticket.Entry
	for _, id := range ids {
		all = append(all, sn.Logs[id]...)
	}
	slices.SortStableFunc(all, func(a, b ticket.Entry) int { return b.TS.Compare(a.TS) })
	return all[:min(n, len(all))]
}

// Loader reads snapshots, re-parsing only files whose size or mtime changed.
type Loader struct {
	S     *Store
	cache map[string]cached
}

type cached struct {
	mod  time.Time
	size int64
	t    *ticket.Ticket
	log  []ticket.Entry
	err  error
	warn string // the file loaded, with a problem worth showing
}

// Load reads the current snapshot.
func (l *Loader) Load() (*Snapshot, error) {
	entries, err := os.ReadDir(l.S.ticketsDir())
	if err != nil {
		return nil, err
	}
	next := make(map[string]cached, len(entries))
	sn := &Snapshot{Logs: map[string][]ticket.Entry{}}
	for _, e := range entries {
		name := e.Name()
		isTicket, isLog := strings.HasSuffix(name, ".md"), strings.HasSuffix(name, ".jsonl")
		if !isTicket && !isLog {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue // removed while listing
		}
		c, ok := l.cache[name]
		if !ok || !c.mod.Equal(info.ModTime()) || c.size != info.Size() {
			c = cached{mod: info.ModTime(), size: info.Size()}
			max := int64(maxLogSize)
			if isTicket {
				max = maxTicketSize
			}
			data, err := readRegular(filepath.Join(l.S.ticketsDir(), name), max)
			stem := strings.TrimSuffix(strings.TrimSuffix(name, ".md"), ".jsonl")
			switch {
			case err != nil:
				c.err = err
			case ValidateID(stem) != nil:
				c.err = errors.New("not a valid ticket file name")
			case isTicket:
				if c.t, c.err = ticket.Parse(data); c.err == nil {
					c.err = checkID(c.t, stem)
				}
			default:
				var bad int
				if c.log, bad = parseLog(data); bad > 0 {
					c.warn = fmt.Sprintf("%s: %d unreadable log line(s) skipped", name, bad)
				}
			}
		}
		next[name] = c
		switch {
		case c.err != nil:
			sn.Errors = append(sn.Errors, ticket.Clean(fmt.Sprintf("%s: %v", name, c.err), false))
		case isTicket:
			sn.Tickets = append(sn.Tickets, c.t)
		default:
			sn.Logs[strings.TrimSuffix(name, ".jsonl")] = c.log
			if c.warn != "" {
				sn.Errors = append(sn.Errors, ticket.Clean(c.warn, false))
			}
		}
	}
	l.cache = next
	have := make(map[string]bool, len(sn.Tickets))
	for _, t := range sn.Tickets {
		have[t.ID] = true
	}
	for id := range sn.Logs {
		if !have[id] && ValidateID(id) == nil {
			if _, err := os.Lstat(l.S.path(id, ".md")); errors.Is(err, fs.ErrNotExist) {
				sn.Errors = append(sn.Errors, id+".jsonl: a log without its ticket (renamed or deleted in another clone?)")
			}
		}
	}
	slices.Sort(sn.Errors)
	return sn, nil
}
