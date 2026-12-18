// Package store keeps rrplan tickets on disk and, in git mode, commits every change to the
// dedicated rrplan branch.
//
// Layout of the store root:
//
//	tickets/<id>.md      ticket: YAML frontmatter + markdown description
//	tickets/<id>.jsonl   append-only log, merged with git's union driver
//	.gitattributes       *.jsonl merge=union
//	.lock                local writer lock (ignored by git)
package store

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/rrusinov/rrplan/internal/ticket"
)

// Branch is the git branch that holds the tickets.
const Branch = "rrplan"

// ErrNotInitialized means no store was found for the current directory.
var ErrNotInitialized = errors.New("no rrplan store here: run `rrplan init` inside a git repository, or set RRPLAN_DIR")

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
	Root string // store directory (a git worktree of Branch in git mode)
	Git  bool   // commit changes and allow sync
	Repo string // the code repository the store belongs to, "" in plain mode
}

// Open finds the store: $RRPLAN_DIR if set, else <git-common-dir>/rrplan of the repository
// that contains the working directory.
func Open() (*Store, error) {
	if dir := os.Getenv("RRPLAN_DIR"); dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(filepath.Join(abs, "tickets")); err != nil {
			return nil, fmt.Errorf("RRPLAN_DIR %s has no tickets/ directory: run `rrplan init`", abs)
		}
		_, gitErr := os.Stat(filepath.Join(abs, ".git"))
		return &Store{Root: abs, Git: gitErr == nil}, nil
	}
	root, repo, err := locate()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(root, "tickets")); err != nil {
		return nil, ErrNotInitialized
	}
	return &Store{Root: root, Git: true, Repo: repo}, nil
}

// locate returns the store path of the repository around the working directory.
func locate() (root, repo string, err error) {
	out, err := exec.Command("git", "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-toplevel").Output()
	if err != nil {
		return "", "", ErrNotInitialized
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 {
		return "", "", ErrNotInitialized
	}
	return filepath.Join(lines[0], Branch), lines[1], nil
}

func (s *Store) ticketsDir() string         { return filepath.Join(s.Root, "tickets") }
func (s *Store) path(id, ext string) string { return filepath.Join(s.ticketsDir(), id+ext) }

// Actor names who acts: $RRPLAN_ACTOR, else git user.name, else $USER.
func Actor() string {
	if a := os.Getenv("RRPLAN_ACTOR"); a != "" {
		return a
	}
	if out, err := exec.Command("git", "config", "user.name").Output(); err == nil {
		if n := strings.TrimSpace(string(out)); n != "" {
			return n
		}
	}
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "unknown"
}

// CodeBranch is the branch checked out in the working directory, "" outside git.
func CodeBranch() string {
	out, err := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// NewID returns an unused id: <prefix>-<10 hex>, prefix from $RRPLAN_PREFIX (default "rp").
func (s *Store) NewID() (string, error) {
	prefix := os.Getenv("RRPLAN_PREFIX")
	if prefix == "" {
		prefix = "rp"
	}
	for range 10 {
		b := make([]byte, 5) // 40 bits: ids must not collide across clones that work offline
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		id := prefix + "-" + hex.EncodeToString(b)
		if _, err := os.Stat(s.path(id, ".md")); errors.Is(err, fs.ErrNotExist) {
			return id, nil
		}
	}
	return "", errors.New("could not find a free ticket id")
}

// Get reads one ticket.
func (s *Store) Get(id string) (*ticket.Ticket, error) {
	if err := ValidateID(id); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(s.path(id, ".md"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("ticket %s not found", id)
	}
	if err != nil {
		return nil, err
	}
	t, err := ticket.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", id, err)
	}
	return t, nil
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
		if ok && (strings.HasPrefix(id, partial) || strings.HasSuffix(id, partial)) {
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

// Put writes a ticket. Call it inside Mutate.
func (s *Store) Put(t *ticket.Ticket) error {
	if err := ValidateID(t.ID); err != nil {
		return err
	}
	data, err := t.Render()
	if err != nil {
		return err
	}
	tmp := s.path(t.ID, ".md.tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path(t.ID, ".md"))
}

// Append adds an entry to the ticket's log. Call it inside Mutate.
func (s *Store) Append(e ticket.Entry) error {
	if err := ValidateID(e.Ticket); err != nil {
		return err
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.path(e.Ticket, ".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// Log reads a ticket's log in time order.
func (s *Store) Log(id string) ([]ticket.Entry, error) {
	data, err := os.ReadFile(s.path(id, ".jsonl"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseLog(data), nil
}

func parseLog(data []byte) []ticket.Entry {
	var out []ticket.Entry
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var e ticket.Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, b ticket.Entry) int { return a.TS.Compare(b.TS) })
	return out
}

// Mutate runs fn under the store's writer lock and, in git mode, commits what fn changed.
func (s *Store) Mutate(msg string, fn func() error) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := fn(); err != nil {
		return err
	}
	if !s.Git {
		return nil
	}
	return s.commit(msg)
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

// LastActivity maps each ticket to the time of its newest log entry or update.
func (sn *Snapshot) LastActivity() map[string]time.Time {
	m := make(map[string]time.Time, len(sn.Tickets))
	for _, t := range sn.Tickets {
		m[t.ID] = t.Updated
		if l := sn.Logs[t.ID]; len(l) > 0 && l[len(l)-1].TS.After(m[t.ID]) {
			m[t.ID] = l[len(l)-1].TS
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
			data, err := os.ReadFile(filepath.Join(l.S.ticketsDir(), name))
			switch {
			case err != nil:
				c.err = err
			case isTicket:
				c.t, c.err = ticket.Parse(data)
			default:
				c.log = parseLog(data)
			}
		}
		next[name] = c
		switch {
		case c.err != nil:
			sn.Errors = append(sn.Errors, fmt.Sprintf("%s: %v", name, c.err))
		case isTicket:
			sn.Tickets = append(sn.Tickets, c.t)
		default:
			sn.Logs[strings.TrimSuffix(name, ".jsonl")] = c.log
		}
	}
	l.cache = next
	return sn, nil
}
