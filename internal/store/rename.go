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
	log, _ := readRegular(s.path(old, ".jsonl"), maxLogSize)
	withOrigin(t, log)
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

// RenameMany renames tickets as RenameTicket does, many at once: references are rewritten in
// one pass over the store. The new ids must be free and the old ones exist; it checks all
// before it changes anything.
func (s *Store) RenameMany(plan map[string]string) error {
	taken := map[string]bool{}
	for _, old := range sortedKeys(plan) {
		to := plan[old]
		if err := ticket.ValidateID(to); err != nil {
			return err
		}
		if _, err := os.Lstat(s.path(to, ".md")); !errors.Is(err, fs.ErrNotExist) || taken[to] {
			return fmt.Errorf("ticket %s already exists", to)
		}
		if !s.Exists(old) {
			return fmt.Errorf("ticket %s not found", old)
		}
		taken[to] = true
	}
	for _, old := range sortedKeys(plan) {
		to := plan[old]
		t, err := s.Get(old)
		if err != nil {
			return err
		}
		log, _ := readRegular(s.path(old, ".jsonl"), maxLogSize)
		withOrigin(t, log)
		t.ID = to
		if err := s.Put(t); err != nil {
			return err
		}
		if err := os.Remove(s.path(old, ".md")); err != nil {
			return err
		}
		if data, err := readRegular(s.path(old, ".jsonl"), maxLogSize); err == nil {
			if err := writeNew(s.path(to, ".jsonl"), renameInLog(data, to)); err != nil {
				return err
			}
			if err := os.Remove(s.path(old, ".jsonl")); err != nil {
				return err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return s.rewriteRefs(plan)
}

// rewriteRefs points parents and deps at old ids of plan at their new ids, in one pass over
// the store.
func (s *Store) rewriteRefs(plan map[string]string) error {
	ids, err := s.IDs()
	if err != nil {
		return err
	}
	for _, id := range ids {
		o, err := s.Get(id)
		if err != nil {
			continue // unreadable: reported by every listing already
		}
		changed := false
		if to, ok := plan[o.Parent]; ok {
			o.Parent, changed = to, true
		}
		for i, d := range o.Deps {
			if to, ok := plan[d]; ok {
				o.Deps[i], changed = to, true
			}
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
// and lines it cannot read, and the order of the fields where it can.
func renameInLog(data []byte, id string) []byte {
	var out bytes.Buffer
	to, _ := json.Marshal(id)
	for line := range bytes.SplitSeq(bytes.TrimRight(data, "\n"), []byte("\n")) {
		var m map[string]json.RawMessage
		if json.Unmarshal(line, &m) == nil && !bytes.Equal(m["ticket"], to) {
			line = withTicket(line, m, to)
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	return out.Bytes()
}

// withTicket is a log line, whose fields are m, with the ticket field to.
func withTicket(line []byte, m map[string]json.RawMessage, to []byte) []byte {
	if from, ok := m["ticket"]; ok { // in place, when the first such text is the field
		at := append([]byte(`"ticket":`), from...)
		b := bytes.Replace(line, at, append([]byte(`"ticket":`), to...), 1)
		var n map[string]json.RawMessage
		if json.Unmarshal(b, &n) == nil && bytes.Equal(n["ticket"], to) {
			return b
		}
	}
	m["ticket"] = to
	if b, err := json.Marshal(m); err == nil {
		return b
	}
	return line
}

// beforeSettleCommit runs before the commit of settleCollision: tests die there.
var beforeSettleCommit = func() {}

// settleCollision squashes the unpushed commits into one, so that a rebase no longer replays
// the commit that created the colliding ticket, and gives that ticket a new id in it. A
// ticket created and deleted here since the last sync is in none of them: then nothing is
// renamed, and the id it returns is "".
func (s *Store) settleCollision(c *IDCollision) (string, error) {
	if base, err := git(s.Root, "merge-base", "refs/heads/"+s.branch(), s.trackRef()); err == nil {
		// should gtix die before the commit, the next change puts the branch and the files back
		base, head := strings.TrimSpace(base), revParse(s.Root, "rev-parse", "HEAD")
		if err := os.WriteFile(s.foldPath(), []byte(head+" "+base+"\n"), 0o644); err != nil {
			return "", err
		}
		defer os.Remove(s.foldPath())
		if _, err := git(s.Root, "reset", "-q", "--soft", base); err != nil {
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
	beforeSettleCommit()
	return id, s.commit(fmt.Sprintf("gtix: local changes; %s renamed to %s, its id was taken upstream", c.ID, id))
}
