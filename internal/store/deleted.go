package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gtix.dev/internal/ticket"
)

// Deletion is how a ticket was deleted: by a commit of the ticket branch, or by a change
// not committed yet (Pending: the monitor defers its commits).
type Deletion struct {
	Commit, Author, Subject string
	When                    time.Time
	Pending                 bool
	ID                      string // the id it had then
	Before                  string // the old id it was asked for by, "" for the one it had
}

// source is the revision that still has the ticket.
func (d Deletion) source() string {
	if d.Pending {
		return "HEAD"
	}
	return d.Commit + "^"
}

// Deleted says how the ticket last deleted under this id was deleted; ok is false when there is
// none (the id never existed, it exists, its ticket was renamed or is back, or the store
// keeps no history).
func (s *Store) Deleted(id string) (Deletion, bool) {
	if ticket.ValidateID(id) != nil || s.Exists(id) {
		return Deletion{}, false
	}
	gone, err := s.lost(func(g grave) bool { return g.ID == id })
	if err != nil || len(gone) == 0 {
		return Deletion{}, false
	}
	return gone[0].Deletion, true
}

// RenamedTo lists the live tickets whose log says they had id before (renamed from it, or
// restored under another as it was taken): restoring a
// deleted id would then copy one of them, or id was renamed and never deleted. A log line
// is no proof of when (clocks differ between clones), so it is a reason to ask, not to act.
func (s *Store) RenamedTo(id string) []string {
	entries, err := os.ReadDir(s.ticketsDir())
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		live, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if !ok || !s.Exists(live) {
			continue
		}
		data, err := readRegular(filepath.Join(s.ticketsDir(), e.Name()), maxLogSize)
		if err != nil || !bytes.Contains(data, []byte(id)) {
			continue
		}
		for l := range bytes.Lines(data) {
			if old, ok := hadID(l); ok && old == id && live != id {
				out = append(out, live)
				break
			}
		}
	}
	return out
}

// ResolveDeleted is Resolve for deleted tickets: the one whose id partial is, else that had it
// before, else whose id partial starts or ends; of several the last deleted, and the others
// are named. Live tickets count too: one that matches makes it fail (it exists, or the id is
// ambiguous), unless another ticket that had its id was deleted. With exact, live tickets
// partial is only a part of do not matter, and neither does it that the ticket is back.
func (s *Store) ResolveDeleted(partial string, exact bool) (Deletion, error) {
	if err := ticket.ValidateID(partial); err != nil {
		return Deletion{}, err
	}
	live, err := s.Matching(partial)
	if err != nil {
		return Deletion{}, err
	}
	gone, err := s.lost(func(g grave) bool { return slices.Contains(g.IDs, partial) })
	if err != nil {
		return Deletion{}, err
	}
	if len(gone) > 0 {
		if len(live) > 0 && live[0] != partial && !exact {
			return Deletion{}, fmt.Errorf("ambiguous id %s: %s, and the deleted %s", partial, strings.Join(live, ", "), gone[0].ID)
		}
		return lastOf(gone, partial), nil
	}
	if exact {
		graves, err := s.graves()
		if err != nil {
			return Deletion{}, err
		}
		var now trait // of the ticket that has the id, which is not to be copied over itself
		if s.Exists(partial) {
			now = s.liveTrait(partial)
		}
		graves = slices.DeleteFunc(graves, func(g grave) bool { return !slices.Contains(g.IDs, partial) || g.same(now) })
		if len(graves) > 0 {
			i := max(slices.IndexFunc(graves, func(g grave) bool { return g.ID == partial }), 0)
			return graves[i].Deletion, nil
		}
	}
	if len(live) == 1 && live[0] == partial {
		return Deletion{}, fmt.Errorf("ticket %s exists: there is nothing to restore", partial)
	}
	if to := s.RenamedTo(partial); len(live) == 0 && len(to) > 0 {
		hint := fmt.Sprintf(": restoring it would copy it; --force restores one deleted as %s before anyway", partial)
		if exact {
			hint = ""
		}
		return Deletion{}, fmt.Errorf("ticket %s was not deleted, it was renamed to %s%s", partial, strings.Join(to, ", "), hint)
	}
	if !s.Git {
		return Deletion{}, errors.New("this store keeps no history: there is nothing to restore from")
	}
	if gone, err = s.lost(func(g grave) bool { return strings.HasPrefix(g.ID, partial) || strings.HasSuffix(g.ID, partial) }); err != nil {
		return Deletion{}, err
	}
	hits := slices.Clone(live)
	for _, g := range gone {
		if !slices.Contains(hits, g.ID) {
			hits = append(hits, g.ID)
		}
	}
	switch {
	case len(hits) == 0:
		return Deletion{}, s.neverDeleted(partial)
	case len(hits) > 1:
		return Deletion{}, fmt.Errorf("ambiguous id %s: %s", partial, strings.Join(hits, ", "))
	case len(gone) == 0:
		return Deletion{}, fmt.Errorf("ticket %s exists: there is nothing to restore", hits[0])
	}
	return lastOf(gone, hits[0]), nil
}

// lastOf is the ticket of gone, those that had the id, it means: one deleted under it, the last,
// else the last deleted.
func lastOf(gone []grave, id string) Deletion {
	i := max(slices.IndexFunc(gone, func(g grave) bool { return g.ID == id }), 0)
	d := gone[i].Deletion
	if d.ID != id {
		d.Before = id
		Notify(fmt.Sprintf("%s was renamed to %s", id, d.ID))
	}
	var others []string
	for j, g := range gone {
		if j != i {
			others = append(others, fmt.Sprintf("%s (%q)", g.ID, ticket.Clean(g.Title, false)))
		}
	}
	if len(others) > 0 {
		Notify(fmt.Sprintf("other deleted tickets had the id %s too: %s", id, strings.Join(others, ", ")))
	}
	return d
}

// neverDeleted says the history has no deleted ticket id, or may not: a shallow one.
func (s *Store) neverDeleted(id string) error {
	if out, _ := git(s.Root, "rev-parse", "--is-shallow-repository"); strings.TrimSpace(out) == "true" {
		return fmt.Errorf("ticket %s is not in the history here, which is shallow: git -C %s fetch --unshallow fetches the rest", id, s.Root)
	}
	return fmt.Errorf("ticket %s was never deleted from this store's history", id)
}

// Restore writes the ticket last deleted under this id, and its log, back as they were. Call it
// inside Mutate. It refuses when a ticket with that id exists now.
func (s *Store) Restore(id string) (Deletion, error) { return s.RestoreAs(id, id) }

// RestoreAs is Restore under the id as.
func (s *Store) RestoreAs(id, as string) (Deletion, error) {
	d, err := s.ResolveDeleted(id, true)
	if err != nil {
		return d, err
	}
	return d, s.RestoreDeleted(d, as)
}

// RestoreDeleted writes a deleted ticket (ResolveDeleted) and its log back under the id as, its
// own or, when another ticket has that now, a new one, which its log entries then point at.
// Call it inside Mutate. It writes nothing unless both files can be read back.
func (s *Store) RestoreDeleted(d Deletion, as string) error {
	if err := ticket.ValidateID(as); err != nil {
		return err
	}
	if s.Exists(as) {
		return fmt.Errorf("ticket %s exists: there is nothing to restore", as)
	}
	md, err := s.blobAt(d.source(), d.ID+".md", maxTicketSize)
	if err != nil {
		return err
	}
	t, err := ticket.Parse([]byte(md))
	if err == nil {
		err = checkID(t, d.ID)
	}
	if err != nil {
		return fmt.Errorf("%s: the deleted ticket cannot be read: %w", d.ID, err)
	}
	log, err := s.blobAt(d.source(), d.ID+".jsonl", maxLogSize)
	if err != nil {
		return err
	}
	if as != d.ID {
		withOrigin(t, []byte(log))
		t.ID = as
		if err := s.Put(t); err != nil {
			return err
		}
		if log != "" {
			log = string(renameInLog([]byte(log), as))
		}
	} else if err := writeNew(s.path(as, ".md"), []byte(md)); err != nil {
		return err
	}
	if log == "" {
		return nil
	}
	return writeNew(s.path(as, ".jsonl"), []byte(log))
}

// blobAt is the file tickets/<name> at revision rev, "" when rev has none; one larger than
// max is refused before it is read.
func (s *Store) blobAt(rev, name string, max int) (string, error) {
	spec := rev + ":tickets/" + name
	ls, err := git(s.Root, "ls-tree", rev, "--", "tickets/"+name)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(ls) == "" {
		return "", nil
	}
	size, err := git(s.Root, "cat-file", "-s", spec)
	if err != nil {
		return "", err
	}
	if n, err := strconv.Atoi(strings.TrimSpace(size)); err != nil || n > max {
		return "", fmt.Errorf("%s: the deleted file is larger than gtix reads (%s bytes)", name, strings.TrimSpace(size))
	}
	return git(s.Root, "cat-file", "blob", spec)
}
