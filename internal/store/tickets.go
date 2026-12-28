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
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"gtix.dev/internal/ticket"
)

// Size limits for reading ticket files: a broken or hostile file must not exhaust memory.
const (
	maxTicketSize = 4 << 20
	maxLogSize    = 64 << 20
)

// NewID returns an unused id: <prefix>-<hex>. The prefix is $GTIX_PREFIX, else the one most
// tickets of the store have, else "gt"; the hex part is as long as theirs (at least 6
// digits), else 10; with short ids (IDsFile) ShortDigits long, and never an id the history
// has had. Ids made by clones that work offline can collide; sync then renames the local
// ticket.
func (s *Store) NewID() (string, error) {
	prefix, digits := s.IDShape()
	short := s.ShortIDs()
	var used map[string]bool
	if short {
		var err error
		if used, err = s.everUsed(); err != nil {
			return "", err
		}
	}
	for i := range 50 {
		least := 1
		if i >= 40 { // hand-made ids of a few digits may leave no other
			least = 4
		}
		b := make([]byte, (digits+1)/2)
		if _, err := randRead(b); err != nil {
			return "", err
		}
		id := prefix + "-" + hex.EncodeToString(b)[:digits]
		if _, err := os.Stat(s.path(id, ".md")); errors.Is(err, fs.ErrNotExist) && !(short && s.usedBefore(id, used, least)) {
			return id, nil
		}
	}
	return "", errors.New("could not find a free ticket id")
}

// randRead fills new ids; tests fix it.
var randRead = rand.Read

// idFormat is the prefix most tickets of the store have (among ids of 4 hex digits or more)
// and the hex length most have (among those of 6 or more), else gt and 10.
func (s *Store) idFormat() (string, int) {
	ents, _ := os.ReadDir(filepath.Join(s.Root, "tickets"))
	type format struct {
		prefix string
		digits int
	}
	count := map[format]int{}
	best, most := format{"gt", 10}, 0
	short, shortPrefix, shortMost := map[string]int{}, "", 0
	for _, e := range ents {
		stem, ok := strings.CutSuffix(e.Name(), ".md")
		i := strings.LastIndexByte(stem, '-')
		if !ok || i <= 0 || ticket.ValidateID(stem) != nil {
			continue
		}
		h := stem[i+1:]
		if len(h) < 4 || strings.Trim(h, "0123456789abcdef") != "" {
			continue
		}
		if len(h) < 6 { // a short id: its prefix counts when no id is longer
			if short[stem[:i]]++; short[stem[:i]] > shortMost || short[stem[:i]] == shortMost && stem[:i] < shortPrefix {
				shortPrefix, shortMost = stem[:i], short[stem[:i]]
			}
			continue
		}
		f := format{stem[:i], min(len(h), 32)}
		if count[f]++; count[f] > most || count[f] == most && f.prefix+fmt.Sprint(f.digits) < best.prefix+fmt.Sprint(best.digits) {
			best, most = f, count[f]
		}
	}
	if most == 0 && shortMost > 0 {
		return shortPrefix, 10
	}
	return best.prefix, best.digits
}

// isRename tells the log entry a rename writes (gtix rename) from text logged by hand.
func isRename(en ticket.Entry, from string) bool {
	return en.Kind == ticket.KindUpdate && en.Msg == "renamed from "+from
}

// isAnyRename tells the log entry of a rename, whatever the old id.
func isAnyRename(en ticket.Entry) bool {
	old, ok := strings.CutPrefix(en.Msg, "renamed from ")
	return ok && en.Kind == ticket.KindUpdate && ticket.ValidateID(old) == nil
}

// Get reads one ticket.
func (s *Store) Get(id string) (*ticket.Ticket, error) {
	if err := ticket.ValidateID(id); err != nil {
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

// Resolve expands a unique id prefix or suffix to a full id. An id no ticket has any more,
// because the ticket was renamed (gtix rename, short ids: its log has the update "renamed
// from <id>"), resolves to the live ticket that says so, and Notify tells: agents and notes
// keep their old ids. When other tickets have ids that start or end with it, it is ambiguous.
// (A clash settled by sync is not followed: the id stays upstream's.)
func (s *Store) Resolve(partial string) (string, error) {
	hits, err := s.Matching(partial)
	if err != nil {
		return "", err
	}
	if len(hits) == 1 && hits[0] == partial {
		return partial, nil
	}
	to := s.RenamedTo(partial)
	for _, id := range to {
		hits = slices.DeleteFunc(hits, func(h string) bool { return h == id })
	}
	switch {
	case len(to) > 0 && len(hits) > 0:
		return "", fmt.Errorf("ambiguous id %s: %s was renamed from it, and it is part of %s", partial, strings.Join(to, ", "), strings.Join(hits, ", "))
	case len(to) > 1:
		return "", fmt.Errorf("ticket %s was renamed to %s", partial, strings.Join(to, ", "))
	case len(to) == 1:
		// which ticket is meant is the user's to say
		if gone, err := s.lost(func(g grave) bool { return slices.Contains(g.IDs, partial) }); err != nil {
			return "", err
		} else if len(gone) > 0 {
			return "", fmt.Errorf("ticket %s was renamed to %s, and another ticket that had the id was deleted (%s, %q)", partial, to[0], gone[0].ID, ticket.Clean(gone[0].Title, false))
		}
		Notify(fmt.Sprintf("%s was renamed to %s", partial, to[0]))
		return to[0], nil
	case len(hits) == 0:
		return "", fmt.Errorf("ticket %s not found", partial)
	case len(hits) == 1:
		return hits[0], nil
	}
	return "", fmt.Errorf("ambiguous id %s: %s", partial, strings.Join(hits, ", "))
}

// Matching is the live tickets partial names by the ids they have now: the one with that id,
// else those whose id starts or ends with it.
func (s *Store) Matching(partial string) ([]string, error) {
	if err := ticket.ValidateID(partial); err != nil {
		return nil, err
	}
	if s.Exists(partial) {
		return []string{partial}, nil
	}
	ids, err := s.IDs()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ids, func(id string) bool {
		return !strings.HasPrefix(id, partial) && !strings.HasSuffix(id, partial)
	}), nil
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
	if err := ticket.ValidateID(t.ID); err != nil {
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
	if err := ticket.ValidateID(e.Ticket); err != nil {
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
	if err := ticket.ValidateID(id); err != nil {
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

// Delete removes the files of ticket id: the ticket and its log, if it has one. The history
// of the ticket branch keeps them. Call it inside Mutate; references to the ticket in other
// tickets are the caller's.
func (s *Store) Delete(id string) error {
	if err := ticket.ValidateID(id); err != nil {
		return err
	}
	if err := os.Remove(s.path(id, ".md")); err != nil {
		return err
	}
	if err := os.Remove(s.path(id, ".jsonl")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// IDs lists the ids of every ticket file of the store, readable or not.
func (s *Store) IDs() ([]string, error) {
	entries, err := os.ReadDir(s.ticketsDir())
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".md"); ok && ticket.ValidateID(id) == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}
