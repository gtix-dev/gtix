package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"gtix.dev/internal/ticket"
)

// IDsFile on the ticket branch switches short ids on for every clone ("short"): new ids get
// ShortDigits hex digits, and ids the history has had are never made again. Without it, new
// ids are as today: as long as most of the store's (at least 6 digits), else 10.
const IDsFile = ".gtix-ids"

// ShortIDs tells whether the store makes short ids.
func (s *Store) ShortIDs() bool {
	data, err := os.ReadFile(filepath.Join(s.Root, IDsFile))
	return err == nil && strings.TrimSpace(string(data)) == "short"
}

// SetShortIDs switches short ids on or off; call it inside Mutate.
func (s *Store) SetShortIDs(on bool) error {
	p := filepath.Join(s.Root, IDsFile)
	if on {
		return os.WriteFile(p, []byte("short\n"), 0o644)
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ShortDigits is the length of a short id among n tickets: the fewest hex digits, at least 4,
// whose ids outnumber the tickets a hundredfold, so that two clones making ids before they
// sync rarely make the same (4 digits up to 654 tickets, 5 up to 10484, 6 up to 167771).
func ShortDigits(n int) int {
	d, space := 4, 1<<16
	for space < 100*(n+1) && d < 32 {
		d, space = d+1, space*16
	}
	return d
}

// IDShape is the prefix and the number of hex digits the next new id gets.
func (s *Store) IDShape() (string, int) {
	prefix, digits := s.idFormat()
	if p := os.Getenv("GTIX_PREFIX"); p != "" {
		prefix = p
	}
	if s.ShortIDs() {
		ids, _ := s.IDs()
		digits = shortDigitsFor(len(ids))
	}
	return prefix, digits
}

// usedBefore tells whether a new short id would mean another ticket than its own: the store
// has had the id (a deleted or renamed ticket, whose id restore and old notes still mean),
// or one it starts with (an id given in full that no ticket has resolves to a ticket whose
// id starts with it). The ids the history has had are read once per commit of the branch.
func (s *Store) usedBefore(id string) bool {
	head := revParse(s.Root, "rev-parse", "HEAD")
	usedCache.Lock()
	defer usedCache.Unlock()
	if usedCache.root != s.Root || usedCache.head != head || usedCache.ids == nil {
		used, err := s.everUsed()
		if err != nil {
			return false // cannot tell (no history yet): the live files still count
		}
		usedCache.root, usedCache.head, usedCache.ids = s.Root, head, used
	}
	p, h, ok := hexID(id)
	if !ok {
		return usedCache.ids[id]
	}
	for n := 4; n <= len(h); n++ {
		if usedCache.ids[p+"-"+h[:n]] {
			return true
		}
	}
	return false
}

// usedCache is everUsed of the store last asked, as of its HEAD.
var usedCache struct {
	sync.Mutex
	root, head string
	ids        map[string]bool
}

// everUsed is every ticket id the history of the ticket branch has had, live ones included.
func (s *Store) everUsed() (map[string]bool, error) {
	used := map[string]bool{}
	ids, err := s.IDs()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		used[id] = true
	}
	if !s.Git {
		return used, nil
	}
	out, err := git(s.Root, "log", "--no-renames", "--name-only", "--format=", "HEAD", "--", "tickets/")
	if err != nil {
		return nil, err
	}
	for l := range strings.SplitSeq(out, "\n") {
		if id, ok := strings.CutSuffix(strings.TrimPrefix(l, "tickets/"), ".md"); ok {
			used[id] = true
		}
	}
	return used, nil
}

// ShortPlan is how switching short ids on shortens the ids of the store: every id of the form
// <prefix>-<hex> longer than n hex digits is cut to n, n the smallest (at least 4) that makes
// no two tickets the same id and no id one the history has had (old ids keep meaning their
// ticket). Other ids stay. It returns the renames and n.
func (s *Store) ShortPlan() (map[string]string, int, error) {
	ids, err := s.IDs()
	if err != nil {
		return nil, 0, err
	}
	used, err := s.everUsed()
	if err != nil {
		return nil, 0, err
	}
	longest := 0
	for _, id := range ids {
		if _, h, ok := hexID(id); ok {
			longest = max(longest, len(h))
		}
	}
	for n := 4; n < longest; n++ {
		plan, ok := map[string]string{}, true
		target := map[string]bool{}
		for _, id := range ids {
			to := id
			if p, h, isHex := hexID(id); isHex && len(h) > n {
				to = p + "-" + h[:n]
				if used[to] {
					ok = false
					break
				}
				plan[id] = to
			}
			if target[to] {
				ok = false
				break
			}
			target[to] = true
		}
		if ok {
			return plan, n, nil
		}
	}
	return map[string]string{}, max(longest, 4), nil
}

// hexID splits an id <prefix>-<hex> (lower-case hex digits, at least 4).
func hexID(id string) (string, string, bool) {
	i := strings.LastIndexByte(id, '-')
	if i <= 0 || len(id)-i-1 < 4 || strings.Trim(id[i+1:], "0123456789abcdef") != "" {
		return "", "", false
	}
	return id[:i], id[i+1:], true
}

// ShortenIDs switches short ids on: it renames the store's tickets by ShortPlan, logs each
// rename on its ticket (entry makes the line, as gtix rename's), writes the switch and the
// format older gtix refuse (ShortFormat), all in one commit. Changes waiting for a commit
// are committed first. Should gtix die before the commit, the next change puts the store
// back as it was (the fold marker); should a step fail, so does this. It returns the renames.
func (s *Store) ShortenIDs(by string, entry func(old, new string) ticket.Entry) (map[string]string, error) {
	if !s.Git || s.Repo == "" {
		return nil, errors.New("short ids need a store gtix keeps in git, not a GTIX_DIR one")
	}
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := s.recover(); err != nil {
		return nil, err
	}
	defer s.busy()()
	if err := s.writable(); err != nil {
		return nil, err
	}
	if err := s.commit("gtix: pending changes"); err != nil {
		return nil, err
	}
	plan, _, err := s.ShortPlan()
	if err != nil {
		return nil, err
	}
	head := revParse(s.Root, "rev-parse", "HEAD")
	if err := os.WriteFile(s.foldPath(), []byte(head+" "+head+"\n"), 0o644); err != nil {
		return nil, err
	}
	defer os.Remove(s.foldPath())
	err = s.RenameMany(plan)
	for _, old := range sortedKeys(plan) {
		if err == nil {
			err = s.Append(entry(old, plan[old]))
		}
	}
	if err == nil {
		err = s.SetShortIDs(true)
	}
	if err == nil {
		err = beforeShortCommit()
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(s.Root, FormatFile), []byte(strconv.Itoa(ShortFormat)+"\n"), 0o644)
	}
	if err == nil {
		msg := fmt.Sprintf("gtix: ids short (%s renamed) by %s", Plural(len(plan), "ticket"), by)
		err = s.commit(msg)
	}
	if err != nil {
		_ = s.putBack(head)
		return nil, err
	}
	return plan, nil
}

func Plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// shortDigitsFor is ShortDigits; tests fix it.
var shortDigitsFor = ShortDigits

// beforeShortCommit runs just before ShortenIDs commits: tests fail or die there.
var beforeShortCommit = func() error { return nil }

// HasRemote tells whether the store has origin to sync with.
func (s *Store) HasRemote() bool { return s.Git && hasRemote(s.Root) }
