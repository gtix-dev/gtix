package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gtix.dev/internal/ticket"
)

// history is what gtix knows of the past of the ticket branch: every id a commit had, and
// the tickets commits deleted.
type history struct {
	Format string
	Head   string // the commit it is of
	Used   map[string]bool
	Graves []grave // the last deleted first
}

// grave is a ticket as it was when a commit deleted it. A ticket deleted, restored and deleted
// again has two.
type grave struct {
	Deletion
	trait
	IDs []string // every id it had, by its log, the last one included
}

// trait is what tells the versions of one ticket from those of others, whatever its id.
type trait struct {
	Created time.Time // zero when the ticket cannot be read; rename and restore keep it
	Origin  string    // the first id it had: tickets of one import can share their time
	Title   string    // for people
}

// same tells whether two versions are one ticket's.
func (a trait) same(b trait) bool {
	return !a.Created.IsZero() && a.Created.Equal(b.Created) && a.Origin == b.Origin
}

// traitOf reads the files of ticket id; ids is every id it had. The ticket says its first id
// once it has had another (withOrigin); one renamed by a gtix that did not write that yet has
// it in the first entry of its log that names an old id.
func traitOf(id string, md, log []byte) (t trait, ids []string) {
	ids = []string{id}
	if tk, err := ticket.Parse(md); err == nil {
		t.Created, t.Title = tk.Created, tk.Title
		if ticket.ValidateID(tk.Origin) == nil {
			t.Origin = tk.Origin
		}
	}
	for l := range bytes.Lines(log) {
		old, ok := hadID(l)
		if !ok {
			continue
		}
		if t.Origin == "" { // perhaps the id it has again
			t.Origin = old
		}
		if !slices.Contains(ids, old) {
			ids = append(ids, old)
		}
	}
	if t.Origin == "" {
		t.Origin = id
	}
	if !slices.Contains(ids, t.Origin) {
		ids = append(ids, t.Origin)
	}
	return t, ids
}

// withOrigin gives t, still as it was under its old id, with that log, its first id to keep
// under another one. It is written once and never changes: every version of the ticket has
// it, in whatever order clones merge its log.
func withOrigin(t *ticket.Ticket, log []byte) {
	if ticket.ValidateID(t.Origin) != nil {
		of, _ := traitOf(t.ID, nil, log)
		t.Origin = of.Origin
	}
}

// liveTrait is the trait of a ticket as it is now.
func (s *Store) liveTrait(id string) trait {
	md, _ := readRegular(s.path(id, ".md"), maxTicketSize)
	log, _ := readRegular(s.path(id, ".jsonl"), maxLogSize)
	t, _ := traitOf(id, md, log)
	return t
}

// historyFile, in the worktree's git directory, keeps the history read, so that a command
// reads the commits since only. gtix can do without it.
const (
	historyFile   = "gtix-history"
	historyFormat = "gtix-history-6"
)

var historyCache struct {
	sync.Mutex
	root string
	h    *history
}

// history reads the history up to HEAD. Of commits a sync replaced since (squashed, rebased)
// the ids stay used, but what they deleted is forgotten: the commits that replace them say it.
// Not to be changed by the caller.
func (s *Store) history() (*history, error) {
	historyCache.Lock()
	defer historyCache.Unlock()
	head := revParse(s.Root, "rev-parse", "--verify", "-q", "HEAD")
	if !s.Git || head == "" {
		return &history{}, nil // no commit yet
	}
	if historyCache.root == s.Root && historyCache.h.Head == head {
		return historyCache.h, nil
	}
	path := filepath.Join(s.adminDir(), historyFile)
	h, rng := &history{}, head
	if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, h) == nil && h.Format == historyFormat {
		if base := revParse(s.Root, "merge-base", h.Head, head); base != "" {
			gone, err := git(s.Root, "rev-list", base+".."+h.Head)
			if err != nil {
				return nil, err
			}
			replaced := map[string]bool{}
			for _, c := range strings.Fields(gone) {
				replaced[c] = true
			}
			h.Graves = slices.DeleteFunc(h.Graves, func(g grave) bool { return replaced[g.Commit] })
			rng = base + ".." + head
		}
	}
	if rng == head {
		h = &history{}
	}
	if h.Used == nil {
		h.Used = map[string]bool{}
	}
	h.Format, h.Head = historyFormat, head
	if err := s.readHistory(h, rng); err != nil {
		return nil, err
	}
	// a shallow history may grow at its other end
	if sh, _ := git(s.Root, "rev-parse", "--is-shallow-repository"); strings.TrimSpace(sh) == "false" {
		if data, err := json.Marshal(h); err == nil {
			writeCache(path, string(data))
		}
	}
	historyCache.root, historyCache.h = s.Root, h
	return h, nil
}

// writeCache writes a file gtix can do without, whole or not at all.
func writeCache(path, text string) {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+"-*")
	if err != nil {
		return
	}
	_, werr := f.WriteString(text)
	if err := errors.Join(werr, f.Close()); err != nil || os.Rename(f.Name(), path) != nil {
		_ = os.Remove(f.Name())
	}
}

// fileChange is what a commit that removed tickets did to the files of one id: the objects before
// and after, "" for none.
type fileChange struct{ md, log, nowMD, nowLog string }

// removal is a commit that removed tickets, or put another in the place of one.
type removal struct {
	Deletion
	changes map[string]*fileChange
}

// readHistory adds the commits of rng to h, with a git for the commits and one for many of
// the files they changed.
func (s *Store) readHistory(h *history, rng string) error {
	out, err := git(s.Root, "log", "--no-renames", "--raw", "--no-abbrev", "--format=commit %H%x00%an%x00%aI%x00%s", rng, "--", "tickets/")
	if err != nil {
		return err
	}
	// a ticket deleted, and another that got its id in the same commit (a squashed sync): to git
	// a file changed, but only then does its creation time or first id change
	out2, err := git(s.Root, "log", "--no-renames", "--no-textconv", "--text", "--diff-filter=M", "-G^(created|origin): ", "--format=%H", rng, "--", ":(glob)tickets/*.md")
	if err != nil {
		return err
	}
	replaces := map[string]bool{}
	for _, c := range strings.Fields(out2) {
		replaces[c] = true
	}
	var graves []grave
	var some []removal
	files := 0
	read := func() error {
		g, err := s.gravesIn(some)
		graves, some, files = append(graves, g...), nil, 0
		return err
	}
	for c := range strings.SplitSeq("\n"+out, "\ncommit ") {
		head, list, _ := strings.Cut(c, "\n")
		f := strings.Split(head, "\x00")
		if len(f) != 4 {
			continue
		}
		r := removal{Deletion{Commit: f[0], Author: f[1], Subject: f[3]}, map[string]*fileChange{}}
		r.When, _ = time.Parse(time.RFC3339, f[2])
		removes := replaces[r.Commit]
		for l := range strings.SplitSeq(list, "\n") {
			about, p, _ := strings.Cut(l, "\t") // :mode mode object object how
			a := strings.Fields(about)
			name, ok := strings.CutPrefix(p, "tickets/")
			ext := filepath.Ext(name)
			id := strings.TrimSuffix(name, ext)
			if !ok || len(a) != 5 || ext != ".md" && ext != ".jsonl" || ticket.ValidateID(id) != nil {
				continue
			}
			for i := range a {
				if strings.Trim(a[i], "0") == "" {
					a[i] = ""
				}
			}
			ch := r.changes[id]
			if ch == nil {
				ch = &fileChange{}
				r.changes[id] = ch
			}
			if ext == ".md" {
				h.Used[id] = true
				ch.md, ch.nowMD = a[2], a[3]
				removes = removes || a[3] == ""
			} else {
				ch.log, ch.nowLog = a[2], a[3]
			}
		}
		if !removes {
			continue
		}
		some, files = append(some, r), files+4*len(r.changes)
		if files > 20000 { // not all of a long history in memory
			if err := read(); err != nil {
				return err
			}
		}
	}
	if err := read(); err != nil {
		return err
	}
	for _, g := range graves {
		for _, id := range g.IDs {
			h.Used[id] = true
		}
	}
	h.Graves = append(graves, h.Graves...)
	return nil
}

// ticketless tells that a ticket file cannot be read.
func ticketless(md []byte) bool {
	_, err := ticket.Parse(md)
	return err != nil
}

// gravesIn is the tickets the commits deleted: those whose files are gone, or are another
// ticket's now, and that were not renamed.
func (s *Store) gravesIn(commits []removal) ([]grave, error) {
	limit := map[string]int{}
	for _, r := range commits {
		for _, ch := range r.changes {
			for oid, n := range map[string]int{ch.md: maxTicketSize, ch.nowMD: maxTicketSize, ch.log: maxLogSize, ch.nowLog: maxLogSize} {
				limit[oid] = max(n, limit[oid])
			}
		}
	}
	delete(limit, "")
	oids, data := sortedKeys(limit), map[string][]byte{}
	err := s.objects(oids, func(i, size int, r io.Reader) error {
		if size > limit[oids[i]] {
			return nil // larger than gtix reads: without it
		}
		b := make([]byte, size)
		_, err := io.ReadFull(r, b)
		data[oids[i]] = b
		return err
	})
	if err != nil {
		return nil, err
	}
	var out []grave
	for _, r := range commits {
		ids := sortedKeys(r.changes)
		var now []trait // the tickets changed or added
		for _, id := range ids {
			if ch := r.changes[id]; ch.nowMD != "" {
				t, _ := traitOf(id, data[ch.nowMD], data[ch.nowLog])
				now = append(now, t)
			}
		}
		for _, id := range ids {
			ch := r.changes[id]
			if ch.md == "" {
				continue
			}
			g := grave{Deletion: r.Deletion}
			g.ID = id
			g.trait, g.IDs = traitOf(id, data[ch.md], data[ch.log])
			switch {
			case slices.ContainsFunc(now, g.same): // it is still there, under this id or another
			case ch.nowMD != "" && (g.Created.IsZero() || ticketless(data[ch.nowMD])): // no telling
			default:
				out = append(out, g)
			}
		}
	}
	return out, nil
}

// gravesOf reads the tickets ids as they were before the deletion.
func (s *Store) gravesOf(d Deletion, ids []string) []grave {
	var names []string
	for _, id := range ids {
		names = append(names, id+".md", id+".jsonl")
	}
	files, err := s.filesAt(d.source(), names)
	if err != nil { // one too large to read, perhaps: without it
		files = map[string][]byte{}
		for _, n := range names {
			one, _ := s.filesAt(d.source(), []string{n})
			files[n] = one[n]
		}
	}
	var out []grave
	for _, id := range ids {
		g := grave{Deletion: d}
		g.ID = id
		g.trait, g.IDs = traitOf(id, files[id+".md"], files[id+".jsonl"])
		out = append(out, g)
	}
	return out
}

// pendingGraves is the tickets deleted and not committed yet; a rename not committed looks the
// same, but the ticket is live.
func (s *Store) pendingGraves() []grave {
	out, _ := git(s.Root, "diff", "--no-renames", "--name-status", "HEAD", "--", ":(glob)tickets/*.md")
	var removed, changed []string
	for l := range strings.SplitSeq(out, "\n") {
		how, p, _ := strings.Cut(l, "\t")
		id, ok := strings.CutSuffix(strings.TrimPrefix(p, "tickets/"), ".md")
		switch {
		case !ok || ticket.ValidateID(id) != nil:
		case how == "D":
			removed = append(removed, id)
		default:
			changed = append(changed, id)
		}
	}
	for _, g := range s.gravesOf(Deletion{Pending: true}, changed) {
		if now := s.liveTrait(g.ID); !now.Created.IsZero() && !g.Created.IsZero() && !now.same(g.trait) {
			removed = append(removed, g.ID)
		}
	}
	return s.gravesOf(Deletion{Pending: true}, removed)
}

// graves is every deletion there was, the last first.
func (s *Store) graves() ([]grave, error) {
	if !s.Git {
		return nil, nil
	}
	h, err := s.history()
	if err != nil {
		return nil, err
	}
	return append(s.pendingGraves(), h.Graves...), nil
}

// lost is the deleted tickets that are not back, whatever their id, each as it was when it was
// deleted last, with every id it had; of them those that match, the last deleted first.
func (s *Store) lost(match func(grave) bool) ([]grave, error) {
	graves, err := s.graves()
	if err != nil {
		return nil, err
	}
	var tickets []*grave
	at := map[int64][]*grave{} // by creation time
	for _, g := range graves {
		key := g.Created.UnixNano()
		if i := slices.IndexFunc(at[key], func(o *grave) bool { return o.same(g.trait) }); i >= 0 {
			for _, id := range g.IDs {
				if o := at[key][i]; !slices.Contains(o.IDs, id) {
					o.IDs = append(slices.Clip(o.IDs), id)
				}
			}
			continue
		}
		tickets, at[key] = append(tickets, &g), append(at[key], &g)
	}
	var out []grave
	for _, g := range tickets {
		if match(*g) {
			out = append(out, *g)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	ids, err := s.IDs()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		t, err := s.Get(id)
		if err != nil || !slices.ContainsFunc(out, func(g grave) bool { return g.Created.Equal(t.Created) }) {
			continue
		}
		live := s.liveTrait(id)
		out = slices.DeleteFunc(out, func(g grave) bool { return g.same(live) })
	}
	return out, nil
}
