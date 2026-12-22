package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"gtix.dev/internal/ticket"
)

// IDCollision is a sync stopped by two different tickets that two clones created with the
// same id. Sync settles it by giving the local ticket a new id.
type IDCollision struct {
	ID, Upstream, Local string // the id and both titles
}

func (e *IDCollision) Error() string {
	return fmt.Sprintf("%s was created independently in two clones (%q and %q)", e.ID, e.Upstream, e.Local)
}

func (e *IDCollision) Unwrap() error { return ErrIDCollision }

// RenameTicket gives ticket old the id new: its files, its log and every reference to it
// (parent, deps) in other tickets. Call it inside Mutate.
func (s *Store) RenameTicket(old, new string) error {
	if err := ticket.ValidateID(new); err != nil {
		return err
	}
	if _, err := os.Lstat(s.path(new, ".md")); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("ticket %s already exists", new)
	}
	t, err := s.Get(old)
	if err != nil {
		return err
	}
	t.ID = new
	if err := s.Put(t); err != nil {
		return err
	}
	if err := os.Remove(s.path(old, ".md")); err != nil {
		return err
	}
	if data, err := readRegular(s.path(old, ".jsonl"), maxLogSize); err == nil {
		if err := writeNew(s.path(new, ".jsonl"), renameInLog(data, new)); err != nil {
			return err
		}
		if err := os.Remove(s.path(old, ".jsonl")); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	entries, err := os.ReadDir(s.ticketsDir())
	if err != nil {
		return err
	}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".md")
		if !ok || id == new {
			continue
		}
		o, err := s.Get(id)
		if err != nil {
			continue // unreadable: reported by every listing already
		}
		changed := false
		if o.Parent == old {
			o.Parent, changed = new, true
		}
		if i := slices.Index(o.Deps, old); i >= 0 {
			o.Deps[i], changed = new, true
		}
		if changed {
			if err := s.Put(o); err != nil {
				return err
			}
		}
	}
	return nil
}

// renameInLog points every entry of a log at the new id, keeping fields it does not know
// and lines it cannot read.
func renameInLog(data []byte, id string) []byte {
	var out bytes.Buffer
	for line := range bytes.SplitSeq(bytes.TrimRight(data, "\n"), []byte("\n")) {
		var m map[string]json.RawMessage
		if json.Unmarshal(line, &m) == nil {
			m["ticket"], _ = json.Marshal(id)
			if b, err := json.Marshal(m); err == nil {
				line = b
			}
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	return out.Bytes()
}

// settleCollision squashes the unpushed commits into one, so that a rebase no longer replays
// the commit that created the colliding ticket, and gives that ticket a new id in it. A
// ticket created and deleted here since the last sync is in none of them: then nothing is
// renamed, and the id it returns is "".
func (s *Store) settleCollision(c *IDCollision) (string, error) {
	if base, err := git(s.Root, "merge-base", s.branch(), s.trackRef()); err == nil {
		if _, err := git(s.Root, "reset", "-q", "--soft", strings.TrimSpace(base)); err != nil {
			return "", err
		}
	} else if _, err := git(s.Root, "update-ref", "-d", "refs/heads/"+s.branch()); err != nil {
		return "", err // no common history (both clones ran init): start the branch anew
	}
	if _, err := os.Lstat(s.path(c.ID, ".md")); errors.Is(err, fs.ErrNotExist) {
		return "", s.commit(fmt.Sprintf("gtix: local changes; %s was created and deleted here", c.ID))
	}
	id, err := s.NewID()
	if err != nil {
		return "", err
	}
	if err := s.RenameTicket(c.ID, id); err != nil {
		return "", err
	}
	return id, s.commit(fmt.Sprintf("gtix: local changes; %s renamed to %s, its id was taken upstream", c.ID, id))
}
