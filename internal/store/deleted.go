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
}

// source is the revision that still has the ticket.
func (d Deletion) source() string {
	if d.Pending {
		return "HEAD"
	}
	return d.Commit + "^"
}

// Deleted says how ticket id was deleted; ok is false when it was not (the id never
// existed, it exists, it was renamed, or the store keeps no history).
func (s *Store) Deleted(id string) (Deletion, bool) {
	d, ok, _ := s.deleted(id)
	return d, ok
}

func (s *Store) deleted(id string) (Deletion, bool, error) {
	if !s.Git || ticket.ValidateID(id) != nil || s.Exists(id) {
		return Deletion{}, false, nil
	}
	path := "tickets/" + id + ".md"
	if _, err := git(s.Root, "cat-file", "-e", "HEAD:"+path); err == nil { // gone, not committed yet
		return Deletion{Pending: true}, true, nil
	}
	return s.lastDeletion(id)
}

// DeletedBefore is Deleted for an id another ticket has now (renamed onto it): the last
// commit that deleted an earlier ticket of that id, unless a live ticket is that one (the
// same ticket, or restored already under a new id): told by the creation time, which
// restore and rename keep.
func (s *Store) DeletedBefore(id string) (Deletion, bool) {
	if !s.Git || ticket.ValidateID(id) != nil || !s.Exists(id) {
		return Deletion{}, false
	}
	d, ok, _ := s.lastDeletion(id)
	if !ok {
		return d, false
	}
	live, err := s.Get(id)
	md, berr := s.blobAt(d.source(), id+".md", maxTicketSize)
	if err != nil || berr != nil {
		return d, false
	}
	gone, err := ticket.Parse([]byte(md))
	if err != nil || gone.Created.Equal(live.Created) {
		return d, false
	}
	ids, _ := s.IDs()
	for _, other := range ids { // restored already, under a new id
		if o, err := s.Get(other); err == nil && o.Created.Equal(gone.Created) {
			return d, false
		}
	}
	return d, true
}

// lastDeletion is the last commit that deleted ticket id, not counting renames.
func (s *Store) lastDeletion(id string) (Deletion, bool, error) {
	path := "tickets/" + id + ".md"
	out, err := git(s.Root, "log", "-1", "--diff-filter=D", "--format=%H%x00%an%x00%aI%x00%s", "HEAD", "--", path)
	if err != nil {
		return Deletion{}, false, err
	}
	f := strings.Split(strings.TrimSpace(out), "\x00")
	if len(f) != 4 {
		return Deletion{}, false, nil
	}
	// git sees a rename only with both paths in view: one in the commit found is no deletion
	st, err := git(s.Root, "diff-tree", "-r", "-M", "--name-status", "--no-commit-id", f[0], "--", "tickets/")
	if err != nil {
		return Deletion{}, false, err
	}
	for l := range strings.SplitSeq(st, "\n") {
		if p := strings.Split(l, "\t"); len(p) == 3 && strings.HasPrefix(p[0], "R") && p[1] == path {
			return Deletion{}, false, nil
		}
	}
	when, _ := time.Parse(time.RFC3339, f[2])
	return Deletion{Commit: f[0], Author: f[1], When: when, Subject: f[3]}, true, nil
}

// RenamedTo lists the live tickets whose log says they were renamed from id: restoring a
// deleted id would then copy one of them, or id was renamed and never deleted. A log line
// is no proof of when (clocks differ between clones), so it is a reason to ask, not to act.
func (s *Store) RenamedTo(id string) []string {
	entries, err := os.ReadDir(s.ticketsDir())
	if err != nil {
		return nil
	}
	needle := []byte(`"renamed from ` + id + `"`)
	var out []string
	for _, e := range entries {
		live, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if !ok || !s.Exists(live) {
			continue
		}
		data, err := readRegular(filepath.Join(s.ticketsDir(), e.Name()), maxLogSize)
		if err != nil || !bytes.Contains(data, needle) {
			continue
		}
		log, _ := parseLog(data)
		if slices.ContainsFunc(log, func(en ticket.Entry) bool { return isRename(en, id) }) {
			out = append(out, live)
		}
	}
	return out
}

// ResolveDeleted is Resolve for deleted tickets: the one deleted ticket whose id partial
// starts or ends, from the history of the ticket branch. Live tickets count too: one that
// matches makes it fail (it exists, or the id is ambiguous), never a deleted one chosen.
func (s *Store) ResolveDeleted(partial string) (string, error) {
	if err := ticket.ValidateID(partial); err != nil {
		return "", err
	}
	if s.Exists(partial) {
		return "", fmt.Errorf("ticket %s exists: there is nothing to restore", partial)
	}
	live, err := s.IDs()
	if err != nil {
		return "", err
	}
	var hits []string
	for _, id := range live {
		if strings.HasPrefix(id, partial) || strings.HasSuffix(id, partial) {
			hits = append(hits, id)
		}
	}
	if _, ok := s.Deleted(partial); ok {
		if len(hits) == 0 {
			return partial, nil
		}
		return "", fmt.Errorf("ambiguous id %s: %s, and the deleted %s", partial, strings.Join(hits, ", "), partial)
	}
	if !s.Git {
		return "", errors.New("this store keeps no history: there is nothing to restore from")
	}
	out, err := git(s.Root, "log", "--diff-filter=D", "--name-only", "--format=", "HEAD", "--", "tickets/")
	if err != nil {
		return "", err
	}
	pending, _ := git(s.Root, "diff", "--name-only", "--diff-filter=D", "HEAD", "--", "tickets/")
	nLive := len(hits)
	for l := range strings.SplitSeq(out+"\n"+pending, "\n") {
		id, ok := strings.CutSuffix(strings.TrimPrefix(l, "tickets/"), ".md")
		if !ok || slices.Contains(hits, id) || !(strings.HasPrefix(id, partial) || strings.HasSuffix(id, partial)) {
			continue
		}
		if _, ok := s.Deleted(id); ok {
			hits = append(hits, id)
		}
	}
	switch {
	case len(hits) == 0:
		return "", s.neverDeleted(partial)
	case len(hits) == 1 && nLive == 1:
		return "", fmt.Errorf("ticket %s exists: there is nothing to restore", hits[0])
	case len(hits) == 1:
		return hits[0], nil
	}
	return "", fmt.Errorf("ambiguous id %s: %s", partial, strings.Join(hits, ", "))
}

// neverDeleted says the history has no deleted ticket id, or may not: a shallow one.
func (s *Store) neverDeleted(id string) error {
	if out, _ := git(s.Root, "rev-parse", "--is-shallow-repository"); strings.TrimSpace(out) == "true" {
		return fmt.Errorf("ticket %s is not in the history here, which is shallow: git -C %s fetch --unshallow fetches the rest", id, s.Root)
	}
	return fmt.Errorf("ticket %s was never deleted from this store's history", id)
}

// Restore writes ticket id and its log back as they were before they were deleted. Call it
// inside Mutate. It refuses when a ticket with that id exists now, and writes nothing unless
// both files can be read back.
func (s *Store) Restore(id string) (Deletion, error) { return s.RestoreAs(id, id) }

// RestoreAs is Restore under the id as: for a deleted ticket whose id a live ticket has now
// (DeletedBefore), as is a new one; its log entries point at it.
func (s *Store) RestoreAs(id, as string) (Deletion, error) {
	if err := ticket.ValidateID(id); err != nil {
		return Deletion{}, err
	}
	if err := ticket.ValidateID(as); err != nil {
		return Deletion{}, err
	}
	if s.Exists(as) {
		return Deletion{}, fmt.Errorf("ticket %s exists: there is nothing to restore", as)
	}
	if !s.Git {
		return Deletion{}, errors.New("this store keeps no history: there is nothing to restore from")
	}
	d, ok, err := s.deleted(id)
	if as != id {
		d, ok = s.DeletedBefore(id)
	}
	if err != nil {
		return d, err
	}
	if !ok {
		return d, s.neverDeleted(id)
	}
	md, err := s.blobAt(d.source(), id+".md", maxTicketSize)
	if err != nil {
		return d, err
	}
	t, err := ticket.Parse([]byte(md))
	if err == nil {
		err = checkID(t, id)
	}
	if err != nil {
		return d, fmt.Errorf("%s: the deleted ticket cannot be read: %w", id, err)
	}
	log, err := s.blobAt(d.source(), id+".jsonl", maxLogSize)
	if err != nil {
		return d, err
	}
	if as != id {
		t.ID = as
		if err := s.Put(t); err != nil {
			return d, err
		}
		if log != "" {
			log = string(renameInLog([]byte(log), as))
		}
	} else if err := writeNew(s.path(id, ".md"), []byte(md)); err != nil {
		return d, err
	}
	if log == "" {
		return d, nil
	}
	return d, writeNew(s.path(as, ".jsonl"), []byte(log))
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
