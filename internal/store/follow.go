package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"gtix.dev/internal/ticket"
)

// followRenames makes the local commits not on origin yet follow the renames origin made
// meanwhile (gtix rename, short ids), before the rebase: otherwise a local change to a
// renamed ticket would bring its old file back beside the new one. Only renames that touch
// local work count: a renamed ticket changed here, or one a ticket changed here refers to
// (parent, deps). The local commits become one (fold), with the same renames made in it;
// the rebase then meets the renamed ticket on both sides and settles it as any conflict. It
// returns how many changes the folded commit has, 0 when nothing was done. Never in a
// GTIX_DIR store (its branch is its owner's) nor across a merge.
func (s *Store) followRenames() (int, error) {
	onto := revParse(s.Root, "merge-base", "HEAD", s.trackRef())
	if onto == "" {
		return 0, nil
	}
	renames, err := s.upstreamRenames(onto)
	if err != nil || len(renames) == 0 {
		return 0, err
	}
	out, err := git(s.Root, "diff", "--no-renames", "--name-only", onto, "HEAD", "--", "tickets/")
	if err != nil {
		return 0, err
	}
	changed := map[string]bool{}
	for _, p := range strings.Fields(out) {
		changed[p] = true
	}
	touched := func(id string) bool { return changed["tickets/"+id+".md"] || changed["tickets/"+id+".jsonl"] }
	referred := s.referred(changed)
	need := map[string]string{}
	for _, old := range sortedKeys(renames) {
		to := renames[old]
		if !s.Exists(old) {
			if !touched(old) {
				continue
			}
			switch here := s.renamedHere(old, changed); {
			case here == to: // the same rename on both sides: the rebase settles the two
			case here != "": // renamed to two ids: theirs, with the changes made here
				need[here] = to
			default: // deleted here, renamed there: theirs stays
				Notify(fmt.Sprintf("%s was renamed to %s in another clone, and deleted here: %s kept", old, to, to))
			}
			continue
		}
		if touched(old) || referred[old] {
			need[old] = to
		}
	}
	if len(need) == 0 {
		return 0, nil
	}
	if merges, _ := git(s.Root, "rev-list", "--merges", onto+"..HEAD"); strings.TrimSpace(merges) != "" {
		Notify("not following the renames of another clone: a merge among the local commits")
		return 0, nil
	}
	n, err := s.fold(func() ([]string, error) {
		var done []string
		plan := map[string]string{}
		for _, old := range sortedKeys(need) {
			to := need[old]
			if s.Exists(to) { // a ticket of this clone has the id: the rebase settles that clash
				Notify(fmt.Sprintf("%s was renamed to %s in another clone, but %s is a ticket here too", old, to, to))
				continue
			}
			plan[old] = to
			done = append(done, old+" → "+to)
		}
		if len(done) == 0 {
			return nil, nil
		}
		if err := s.RenameMany(plan); err != nil {
			return nil, err
		}
		if len(done) > 20 {
			done = append(done[:20], fmt.Sprintf("and %d more", len(done)-20))
		}
		return []string{"gtix: followed the renames of another clone: " + strings.Join(done, ", ")}, nil
	})
	if err != nil {
		return 0, fmt.Errorf("following the renames of another clone: %w", err)
	}
	if n > 1 && !SquashOn(s.Root) {
		Notify(fmt.Sprintf("the %d local changes became one commit, to follow the renames of another clone", n))
	}
	return n, nil
}

// upstreamRenames maps each id origin renamed since onto to its id now: the ticket file was
// there at onto and is gone upstream, and a log line upstream added says "renamed from" it
// (a rename's update entry). A chain (x to y to z) maps x to z.
func (s *Store) upstreamRenames(onto string) (map[string]string, error) {
	return s.renamesIn(onto, s.trackRef())
}

// renamesIn is the renames from..to made: old ticket file gone, a rename line added to the
// new ticket's log; old → the id it has at to.
func (s *Store) renamesIn(from, to string) (map[string]string, error) {
	out, err := git(s.Root, "diff", "--no-renames", "--name-only", "--diff-filter=D", from, to, "--", "tickets/")
	if err != nil {
		return nil, err
	}
	gone := map[string]bool{}
	for _, p := range strings.Fields(out) {
		if id, ok := strings.CutSuffix(strings.TrimPrefix(p, "tickets/"), ".md"); ok {
			gone[id] = true
		}
	}
	if len(gone) == 0 {
		return nil, nil
	}
	diff, err := git(s.Root, "diff", "--no-renames", "--no-color", "-U0", from, to, "--", ":(glob)tickets/*.jsonl")
	if err != nil {
		return nil, err
	}
	renames := map[string]string{}
	file := ""
	for l := range strings.SplitSeq(diff, "\n") {
		if f, ok := strings.CutPrefix(l, "+++ b/tickets/"); ok {
			file, _ = strings.CutSuffix(f, ".jsonl")
			continue
		}
		if !strings.HasPrefix(l, "+") || strings.HasPrefix(l, "+++") || file == "" || !strings.Contains(l, `"renamed from `) {
			continue
		}
		var en ticket.Entry
		if json.Unmarshal([]byte(l[1:]), &en) != nil || en.Kind != ticket.KindUpdate {
			continue
		}
		if old, ok := strings.CutPrefix(en.Msg, "renamed from "); ok && gone[old] && old != file {
			renames[old] = file
		}
	}
	return renames, nil
}

// followLocalRenames makes what the rebase took from origin follow the renames made here
// (local maps old → new id, from before the rebase): a ticket changed there and renamed here
// came back under its old id beside the new one; the two become the new one (the newer
// ticket file, both logs), and tickets that refer to an old id refer to the new one. One
// commit; nothing when nothing needs it.
func (s *Store) followLocalRenames(local map[string]string) ([]string, error) {
	if err := beforeFollowLocal(); err != nil {
		return nil, err
	}
	plan := map[string]string{}
	var merged []string
	for _, old := range sortedKeys(local) {
		to := local[old]
		if !s.Exists(to) { // renamed on, or deleted, later here
			continue
		}
		if !s.renamedFromIn(to, old) { // not the ticket renamed here (an id taken meanwhile)
			continue
		}
		plan[old] = to
		fixed, err := s.ownID(to)
		if err != nil {
			return nil, err
		}
		if fixed {
			merged = append(merged, old)
		}
		if s.Exists(old) {
			if err := s.mergeInto(old, to); err != nil {
				return nil, err
			}
			merged = append(merged, old)
		}
	}
	if len(plan) == 0 {
		return nil, nil
	}
	refs, err := s.rewriteRefs(plan)
	if err != nil || len(merged) == 0 && !refs {
		return merged, err
	}
	var done []string
	for _, old := range sortedKeys(plan) {
		done = append(done, old+" → "+plan[old])
	}
	if len(done) > 20 {
		done = append(done[:20], fmt.Sprintf("and %d more", len(done)-20))
	}
	return merged, s.commit("gtix: followed the renames made here in what came from another clone: " + strings.Join(done, ", "))
}

// beforeFollowLocal runs as followLocalRenames starts: tests fail there.
var beforeFollowLocal = func() error { return nil }

// renamedFromIn tells whether ticket id's log (as a file: its lines may carry another id
// yet, see ownID) says it was renamed from old.
func (s *Store) renamedFromIn(id, old string) bool {
	data, err := readRegular(s.path(id, ".jsonl"), maxLogSize)
	if err != nil {
		return false
	}
	for l := range strings.SplitSeq(string(data), "\n") {
		var en ticket.Entry
		if strings.Contains(l, `"renamed from `) && json.Unmarshal([]byte(l), &en) == nil && isRename(en, old) {
			return true
		}
	}
	return false
}

// ownID gives ticket id's files its id where the rebase put another's: git may pair a
// ticket renamed here with its old file changed upstream, and merge that change into the new
// file, old id and log lines included. It tells whether it changed anything.
func (s *Store) ownID(id string) (bool, error) {
	changed := false
	md, err := readRegular(s.path(id, ".md"), maxTicketSize)
	if err != nil {
		return false, err
	}
	if t, err := ticket.Parse(md); err == nil && t.ID != id {
		t.ID = id
		if err := s.Put(t); err != nil {
			return false, err
		}
		changed = true
	}
	data, err := readRegular(s.path(id, ".jsonl"), maxLogSize)
	if errors.Is(err, fs.ErrNotExist) {
		return changed, nil
	}
	if err != nil {
		return false, err
	}
	for l := range strings.SplitSeq(string(data), "\n") {
		var en ticket.Entry
		if json.Unmarshal([]byte(l), &en) == nil && en.Ticket != "" && en.Ticket != id {
			return true, os.WriteFile(s.path(id, ".jsonl"), renameInLog(data, id), 0o644)
		}
	}
	return changed, nil
}

// mergeInto makes ticket old, back from another clone, part of to: the newer of the two
// ticket files (by updated) under to's id, the log lines of old that to has not.
func (s *Store) mergeInto(old, to string) error {
	o, err := s.Get(old)
	if err != nil {
		return err
	}
	t, err := s.Get(to)
	if err != nil {
		return err
	}
	if o.Updated.After(t.Updated) {
		o.ID = to
		if err := s.Put(o); err != nil {
			return err
		}
	}
	theirs, err := readRegular(s.path(old, ".jsonl"), maxLogSize)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	mine, err := readRegular(s.path(to, ".jsonl"), maxLogSize)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	have := map[string]bool{}
	for l := range strings.SplitSeq(string(mine), "\n") {
		have[l] = true
	}
	out := strings.TrimRight(string(mine), "\n")
	for l := range strings.SplitSeq(string(renameInLog(theirs, to)), "\n") {
		if l != "" && !have[l] {
			out += "\n" + l
			have[l] = true
		}
	}
	if err := os.WriteFile(s.path(to, ".jsonl"), []byte(strings.TrimLeft(out, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	for _, ext := range []string{".md", ".jsonl"} {
		if err := os.Remove(s.path(old, ext)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// renamedHere is the ticket changed here (among changed paths) that was renamed from old, if
// one was.
func (s *Store) renamedHere(old string, changed map[string]bool) string {
	for _, p := range sortedKeys(changed) {
		id, ok := strings.CutSuffix(strings.TrimPrefix(p, "tickets/"), ".jsonl")
		if !ok || !s.Exists(id) {
			continue
		}
		if log, err := s.Log(id); err == nil && slices.ContainsFunc(log, func(en ticket.Entry) bool { return isRename(en, old) }) {
			return id
		}
	}
	return ""
}

// referred is the ids the tickets changed here (among changed paths) have as parent or deps,
// each ticket read once.
func (s *Store) referred(changed map[string]bool) map[string]bool {
	out := map[string]bool{}
	for p := range changed {
		other, ok := strings.CutSuffix(strings.TrimPrefix(p, "tickets/"), ".md")
		if !ok || !s.Exists(other) {
			continue
		}
		if t, err := s.Get(other); err == nil {
			if t.Parent != "" {
				out[t.Parent] = true
			}
			for _, d := range t.Deps {
				out[d] = true
			}
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
