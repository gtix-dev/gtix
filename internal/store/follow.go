package store

import (
	"encoding/json"
	"fmt"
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
		for _, old := range sortedKeys(need) {
			to := need[old]
			if s.Exists(to) { // a ticket of this clone has the id: the rebase settles that clash
				Notify(fmt.Sprintf("%s was renamed to %s in another clone, but %s is a ticket here too", old, to, to))
				continue
			}
			if err := s.RenameTicket(old, to); err != nil {
				return nil, err
			}
			done = append(done, old+" → "+to)
		}
		if len(done) == 0 {
			return nil, nil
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
	out, err := git(s.Root, "diff", "--no-renames", "--name-only", "--diff-filter=D", onto, s.trackRef(), "--", "tickets/")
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
	diff, err := git(s.Root, "diff", "--no-renames", "--no-color", "-U0", onto, s.trackRef(), "--", ":(glob)tickets/*.jsonl")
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
