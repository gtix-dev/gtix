package store

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gtix.dev/internal/ticket"
)

// A sync makes one commit of the local ones, and of a ticket changed or renamed, and then
// deleted, in them that commit says only that it is gone: the changes and the last id would be
// in no history, and restore would bring back what origin had. So sync notes such tickets
// first (noteDeleted) and puts two commits on top of what it pushes (keepDeleted): the tickets
// as they were last, and their deletion again. A ticket origin never had is not among them:
// it was deleted before anyone else saw it, and stays unseen.

// keepFile lists them while a sync runs, "<commit> <id>" each, the last deleted last: one cut
// short leaves it to the next.
const keepFile = "gtix-keep"

const (
	keptSubject    = "gtix: keep deleted tickets as they were last"
	deletedSubject = "gtix: and delete them: "
)

// beforeKeep runs before the tickets noted are committed: tests fail there.
var beforeKeep = func() error { return nil }

func (s *Store) keepPath() string { return filepath.Join(s.adminDir(), keepFile) }

// noteDeleted notes the tickets the commits not on origin yet deleted.
func (s *Store) noteDeleted() error {
	base := revParse(s.Root, "merge-base", "HEAD", s.trackRef())
	if base == "" {
		return nil
	}
	out, err := git(s.Root, "rev-list", s.trackRef()+"..HEAD")
	if err != nil {
		return err
	}
	local := map[string]bool{}
	for _, c := range strings.Fields(out) {
		local[c] = true
	}
	gone, err := s.lost(func(g grave) bool { return local[g.Commit] })
	if err != nil || len(gone) == 0 {
		return err
	}
	h, err := s.history()
	if err != nil {
		return err
	}
	old, _ := os.ReadFile(s.keepPath())
	text := string(old)
	for _, g := range slices.Backward(gone) {
		if md := s.blobID(base, g.ID+".md"); md != "" && md == s.blobID(g.source(), g.ID+".md") && s.blobID(base, g.ID+".jsonl") == s.blobID(g.source(), g.ID+".jsonl") {
			continue // deleted as origin has it; or the commit is a sync's, and the version is noted already
		}
		was, err := s.traitsAt(base, g.IDs)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(was, g.same) ||
			slices.ContainsFunc(h.Graves, func(o grave) bool { return !local[o.Commit] && g.same(o.trait) }) {
			text += g.Commit + "^ " + g.ID + "\n"
		}
	}
	if text == "" {
		return nil
	}
	return os.WriteFile(s.keepPath(), []byte(text), 0o644)
}

// traitsAt is the traits of those of ids that are tickets at rev.
func (s *Store) traitsAt(rev string, ids []string) ([]trait, error) {
	of, err := s.traitsOf(rev, ids)
	var out []trait
	for _, id := range sortedKeys(of) {
		out = append(out, of[id])
	}
	return out, err
}

// traitsOf is traitsAt by id.
func (s *Store) traitsOf(rev string, ids []string) (map[string]trait, error) {
	var names []string
	for _, id := range ids {
		names = append(names, id+".md", id+".jsonl")
	}
	files, err := s.filesAt(rev, names)
	if err != nil { // one too large to read, perhaps: without it
		files = map[string][]byte{}
		for _, n := range names {
			if one, err := s.filesAt(rev, []string{n}); err == nil {
				files[n] = one[n]
			}
		}
	}
	out := map[string]trait{}
	for _, id := range ids {
		if md := files[id+".md"]; md != nil {
			out[id], _ = traitOf(id, md, files[id+".jsonl"])
		}
	}
	return out, nil
}

// keptTicket is a ticket keepDeleted puts into the history: its files as git has them.
type keptTicket struct {
	trait
	id, md, log string // md and log: blobs, log "" without one
}

// keepDeleted commits the tickets noted, unless the history has them as they were or they are
// back. The files of the store are not touched: the last commit has them as they are.
func (s *Store) keepDeleted() error {
	data, err := os.ReadFile(s.keepPath())
	if err != nil {
		return nil
	}
	if err := beforeKeep(); err != nil {
		return err
	}
	var keep []keptTicket
	for l := range strings.Lines(string(data)) {
		rev, id, ok := strings.Cut(strings.TrimSpace(l), " ")
		if !ok || ticket.ValidateID(id) != nil {
			continue
		}
		k := keptTicket{id: id, md: s.blobID(rev, id+".md"), log: s.blobID(rev, id+".jsonl")}
		t, err := s.traitsAt(rev, []string{id})
		if err != nil || len(t) == 0 || k.md == "" {
			Notify(fmt.Sprintf("the last changes of the deleted ticket %s cannot be read, and are not kept in the history", id))
			continue
		}
		k.trait = t[0]
		keep = append(slices.DeleteFunc(keep, func(o keptTicket) bool { return o.same(k.trait) }), k)
	}
	ids, err := s.IDs()
	if err != nil {
		return err
	}
	for _, id := range ids {
		t, err := s.Get(id)
		if err != nil || !slices.ContainsFunc(keep, func(k keptTicket) bool { return k.Created.Equal(t.Created) }) {
			continue
		}
		live := s.liveTrait(id)
		keep = slices.DeleteFunc(keep, func(k keptTicket) bool { return k.same(live) })
	}
	h, err := s.history()
	if err != nil {
		return err
	}
	keep = slices.DeleteFunc(keep, func(k keptTicket) bool {
		return slices.ContainsFunc(h.Graves, func(g grave) bool {
			return g.ID == k.id && s.blobID(g.source(), k.id+".md") == k.md && s.blobID(g.source(), k.id+".jsonl") == k.log
		})
	})
	if len(keep) > 0 {
		if err := s.commitKept(keep); err != nil {
			return err
		}
	}
	return os.Remove(s.keepPath())
}

// blobID is the object of a ticket file at rev, "" when it has none.
func (s *Store) blobID(rev, name string) string {
	return revParse(s.Root, "rev-parse", "--verify", "-q", rev+":tickets/"+name)
}

// commitKept commits the tickets and then the tree of HEAD again, in an index of its own. An id
// another ticket has, too, is freed in a commit before: each deletion is one of files, never
// one ticket written over another, which readHistory would not see.
func (s *Store) commitKept(keep []keptTicket) error {
	dir, err := os.MkdirTemp(s.adminDir(), "gtix-index-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	index := func(in string, args ...string) (string, error) {
		cmd := gitCmd(s.Root, args...)
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+filepath.Join(dir, "index"))
		cmd.Stdin = strings.NewReader(in)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
		}
		return strings.TrimSpace(string(out)), nil
	}
	commit := func(tree, parent, msg string) (string, error) {
		args := []string{"commit-tree", tree, "-p", parent, "-m", msg}
		if on, _ := git(s.Root, "config", "--bool", "commit.gpgsign"); strings.TrimSpace(on) == "true" {
			args = append(args, "-S")
		}
		return index("", args...)
	}
	head := revParse(s.Root, "rev-parse", "--verify", "-q", "HEAD")
	if _, err := index("", "read-tree", "HEAD"); err != nil {
		return err
	}
	tip := head
	// put writes the tickets, or removes their files, and commits
	put := func(tickets []keptTicket, remove bool, msg string) error {
		var in strings.Builder
		for _, k := range tickets {
			for name, blob := range map[string]string{k.id + ".md": k.md, k.id + ".jsonl": k.log} {
				mode := "100644"
				if remove || blob == "" {
					mode, blob = "0", strings.Repeat("0", len(k.md))
				}
				fmt.Fprintf(&in, "%s %s\ttickets/%s\n", mode, blob, name)
			}
		}
		if _, err := index(in.String(), "update-index", "--index-info"); err != nil {
			return err
		}
		tree, err := index("", "write-tree")
		if err != nil {
			return err
		}
		tip, err = commit(tree, tip, msg)
		return err
	}
	taken := slices.DeleteFunc(slices.Clone(keep), func(k keptTicket) bool { return s.blobID(head, k.id+".md") == "" })
	if len(taken) > 0 {
		if err := put(taken, true, keptSubject); err != nil {
			return err
		}
	}
	for len(keep) > 0 { // a commit has one ticket with an id
		var now, later []keptTicket
		var names []string
		for _, k := range keep {
			if slices.Contains(names, k.id) {
				later = append(later, k)
			} else {
				now, names = append(now, k), append(names, k.id)
			}
		}
		if err := put(now, false, keptSubject); err != nil {
			return err
		}
		if err := put(now, true, deletedSubject+strings.Join(names, ", ")); err != nil {
			return err
		}
		keep = later
	}
	if len(taken) > 0 {
		if tip, err = commit(head+"^{tree}", tip, keptSubject); err != nil {
			return err
		}
	}
	_, err = git(s.Root, "update-ref", "-m", "gtix sync", "HEAD", tip, head)
	return err
}
