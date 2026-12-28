package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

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
// id starts, or ends, with it). digits is the least hex digits of an id it may not start with.
func (s *Store) usedBefore(id string, used map[string]bool, digits int) bool {
	p, h, ok := hexID(id)
	if !ok {
		return used[id]
	}
	for n := digits; n <= len(h); n++ {
		if used[p+"-"+h[:n]] {
			return true
		}
	}
	return endsUsed(id, "", used)
}

// endsUsed tells whether id ends with one the store has had (at least 4 characters), which
// was (the id it had) did not: that old id, given in full, would be ambiguous from now on.
func endsUsed(id, was string, used map[string]bool) bool {
	for i := 1; i <= len(id)-4; i++ {
		if used[id[i:]] && !strings.HasSuffix(was, id[i:]) {
			return true
		}
	}
	return false
}

// everUsed is every ticket id the store has had, live ones included: in the history of the
// ticket branch, or named by a log as the old id of a renamed ticket.
func (s *Store) everUsed() (map[string]bool, error) {
	used, err := s.oldIDs()
	if err != nil {
		return nil, err
	}
	ids, err := s.IDs()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		used[id] = true
	}
	h, err := s.history()
	if err != nil {
		return nil, err
	}
	for id := range h.Used {
		used[id] = true
	}
	return used, nil
}

// ShortPlan is how switching short ids on shortens the ids of the store: every id of the form
// <prefix>-<hex> longer than n hex digits is cut to n, n the smallest (at least 4) that makes
// no two tickets the same id and no id one the history has had, or one that ends with such an
// id (old ids keep meaning their ticket). Other ids stay. It returns the renames and n.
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
				if used[to] || endsUsed(to, id, used) {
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
	stuck := false // not put back: the marker stays, and the next change tries again
	defer func() {
		if !stuck {
			_ = os.Remove(s.foldPath())
		}
	}()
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
		var unc *UncommittedError
		if errors.As(err, &unc) { // not "saved": it is put back
			if err = unc.Err; unc.Hint != "" {
				err = fmt.Errorf("%w (%s)", err, unc.Hint)
			}
		}
		if perr := s.putBack(head); perr != nil {
			stuck = true
			return nil, fmt.Errorf("%w; and the store could not be put back to %s: %v", err, head, perr)
		}
		return nil, fmt.Errorf("nothing was changed: %w", err)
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
