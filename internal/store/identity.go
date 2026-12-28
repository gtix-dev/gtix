package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gtix.dev/internal/ticket"
)

// alike tells how well two versions of a ticket file, at two commits, fit one ticket: 0 not
// at all (another creation time, which a rename and restore keep, or no readable file), 1 the
// same creation time, 2 the same title too (tickets of one import can share the time). It is
// no proof alone: a rename needs its log entry as well.
func alike(a, b *ticket.Ticket) int {
	switch {
	case a == nil || b == nil || !a.Created.Equal(b.Created):
		return 0
	case a.Title != b.Title:
		return 1
	}
	return 2
}

// renamesIn is the renames from..to made: each id a ticket had at from and gave up for
// another, with the id it has at to (a chain x to y to z is x to z). The log at to says
// "renamed from" the old id (or that it was restored under this one), and the files are alike; git's own rename detection is not
// asked, it goes by the similarity of the text and gives up on many files. The old id may be
// another ticket's at to (two ids swapped). A mapping that is not one to one is left out.
func (s *Store) renamesIn(from, to string) (map[string]string, error) {
	diff, err := git(s.Root, "diff", "--no-renames", "--no-color", "--no-ext-diff", "--no-textconv", "--src-prefix=a/", "--dst-prefix=b/", "-U0", `-G"(renamed from|restored as) `, from, to, "--", ":(glob)tickets/*.jsonl")
	if err != nil {
		return nil, err
	}
	said := map[string][]string{} // the ids each log names, those from before from too: a renamed log is new as a whole
	file := ""
	for l := range strings.SplitSeq(diff, "\n") {
		if strings.HasPrefix(l, "+++ ") {
			f, ok := strings.CutPrefix(l, "+++ b/tickets/")
			if file, _ = strings.CutSuffix(f, ".jsonl"); !ok || ticket.ValidateID(file) != nil {
				file = ""
			}
			continue
		}
		if file == "" || !strings.HasPrefix(l, "+") {
			continue
		}
		if old, ok := hadID([]byte(l[1:])); ok && old != file {
			said[file] = append(said[file], old)
		}
	}
	if len(said) == 0 {
		return nil, nil
	}
	var names []string
	for f, olds := range said {
		names = append(names, f+".md")
		for _, old := range olds {
			names = append(names, old+".md")
		}
	}
	before, err := s.ticketsAt(from, names)
	if err != nil {
		return nil, err
	}
	after, err := s.ticketsAt(to, names)
	if err != nil {
		return nil, err
	}
	renames, fit, tied := map[string]string{}, map[string]int{}, map[string]bool{}
	for _, f := range sortedKeys(said) {
		best, n := "", 0
		for _, old := range said[f] {
			if m := alike(after[f], before[old]); m > 0 && m >= n && alike(after[old], before[old]) < m {
				best, n = old, m
			}
		}
		if best == "" || alike(after[f], before[f]) >= n { // or it has the id it had
			continue
		}
		switch {
		case n > fit[best]:
			renames[best], fit[best], tied[best] = f, n, false
		case n == fit[best]:
			tied[best] = true
		}
	}
	for old := range tied {
		if tied[old] {
			delete(renames, old)
		}
	}
	return renames, nil
}

// RestoredAs is how the log entry of a ticket restored under a new id starts: its own id is
// another ticket's now.
func RestoredAs(as, id string) string {
	return fmt.Sprintf("restored as %s (%s is another ticket's now)", as, id)
}

// hadID is the id the ticket had before, in the log entry of a rename or of a restore under a
// new id (which it may have been renamed from since).
func hadID(line []byte) (string, bool) {
	if old, ok := renamedFrom(line); ok {
		return old, true
	}
	var en ticket.Entry
	if !bytes.Contains(line, []byte(`"restored as `)) || json.Unmarshal(line, &en) != nil || en.Kind != ticket.KindUpdate {
		return "", false
	}
	msg, ok := strings.CutPrefix(en.Msg, "restored as ")
	as, rest, _ := strings.Cut(msg, " (")
	old, _, _ := strings.Cut(rest, " ")
	return old, ok && ticket.ValidateID(old) == nil && strings.HasPrefix(en.Msg, RestoredAs(as, old))
}

// renamedFrom is the old id in the log entry of a rename (gtix rename, short ids).
func renamedFrom(line []byte) (string, bool) {
	var en ticket.Entry
	if !bytes.Contains(line, []byte(`"renamed from `)) || json.Unmarshal(line, &en) != nil || en.Kind != ticket.KindUpdate {
		return "", false
	}
	old, ok := strings.CutPrefix(en.Msg, "renamed from ")
	return old, ok && ticket.ValidateID(old) == nil
}

// ticketsAt reads the ticket files <id>.md named, at revision rev; those not there or not
// readable are left out.
func (s *Store) ticketsAt(rev string, names []string) (map[string]*ticket.Ticket, error) {
	files, err := s.filesAt(rev, names)
	if err != nil {
		return nil, err
	}
	out := map[string]*ticket.Ticket{}
	for name, data := range files {
		if t, err := ticket.Parse(data); err == nil {
			out[strings.TrimSuffix(name, ".md")] = t
		}
	}
	return out, nil
}

// filesAt reads files of tickets/ at revision rev, all with one git; those not there are left
// out. One larger than gtix reads is an error.
func (s *Store) filesAt(rev string, names []string) (map[string][]byte, error) {
	names = slices.Clone(names)
	slices.Sort(names)
	names = slices.Compact(names)
	out := map[string][]byte{}
	if len(names) == 0 {
		return out, nil
	}
	// by object id, from one listing: given a path, git searches the directory for each
	ls, err := git(s.Root, "ls-tree", "-z", rev, "--", "tickets/")
	if err != nil {
		return nil, err
	}
	oids := map[string]string{}
	for l := range strings.SplitSeq(ls, "\x00") {
		about, p, _ := strings.Cut(l, "\t")
		if f := strings.Fields(about); len(f) == 3 && f[1] == "blob" {
			oids[strings.TrimPrefix(p, "tickets/")] = f[2]
		}
	}
	names = slices.DeleteFunc(names, func(n string) bool { return oids[n] == "" })
	if len(names) == 0 {
		return out, nil
	}
	var in strings.Builder
	for _, n := range names {
		in.WriteString(oids[n] + "\n")
	}
	cmd := gitCmd(s.Root, "cat-file", "--batch")
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stderr = strings.NewReader(in.String()), &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	read := func() error {
		r := bufio.NewReader(pipe)
		for _, n := range names {
			head, err := r.ReadString('\n')
			if err != nil {
				return err
			}
			head = strings.TrimSuffix(head, "\n")
			f := strings.Fields(head)
			if len(f) != 3 { // "missing": a damaged repository
				return fmt.Errorf("tickets/%s: git says %q", n, head)
			}
			size, err := strconv.Atoi(f[2])
			limit := maxTicketSize
			if strings.HasSuffix(n, ".jsonl") {
				limit = maxLogSize
			}
			if err != nil || size > limit {
				return fmt.Errorf("tickets/%s at %s is larger than gtix reads (%s bytes)", n, rev, f[2])
			}
			data := make([]byte, size+1) // and the newline git adds
			if _, err := io.ReadFull(r, data); err != nil {
				return err
			}
			out[n] = data[:size]
		}
		return nil
	}
	rerr := read()
	if rerr != nil {
		_ = cmd.Process.Kill()
	}
	if err := cmd.Wait(); rerr == nil && err != nil {
		return nil, fmt.Errorf("git cat-file: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, rerr
}

// lastDeletion is the last commit that deleted ticket id, not counting renames.
func (s *Store) lastDeletion(id string) (Deletion, bool, error) {
	seen, err := s.idsSeen()
	if err != nil {
		return Deletion{}, false, err
	}
	commit := seen[id]
	if commit == "" { // no commit deleted it
		return Deletion{}, false, nil
	}
	if _, err := git(s.Root, "merge-base", "--is-ancestor", commit, "HEAD"); err != nil {
		// a commit a sync has replaced since: ask the history itself
		out, err := git(s.Root, "log", "-1", "--no-renames", "--diff-filter=D", "--format=%H", "HEAD", "--", "tickets/"+id+".md")
		if err != nil {
			return Deletion{}, false, err
		}
		if commit = strings.TrimSpace(out); commit == "" {
			return Deletion{}, false, nil
		}
	}
	renames, err := s.renamesOf(commit)
	if err != nil {
		return Deletion{}, false, err
	}
	if renames[id] != "" {
		return Deletion{}, false, nil
	}
	out, err := git(s.Root, "log", "-1", "--format=%an%x00%aI%x00%s", commit)
	f := strings.Split(strings.TrimSpace(out), "\x00")
	if err != nil || len(f) != 3 {
		return Deletion{}, false, err
	}
	when, _ := time.Parse(time.RFC3339, f[1])
	return Deletion{Commit: commit, Author: f[0], When: when, Subject: f[2]}, true, nil
}

// renamesOf is the renames commit made. Many ids are asked of one commit in a row (a search
// of the deleted tickets, after shortening ids), so the last answers are kept.
func (s *Store) renamesOf(commit string) (map[string]string, error) {
	commitRenames.Lock()
	defer commitRenames.Unlock()
	if r, ok := commitRenames.of[commit]; ok {
		return r, nil
	}
	r, err := s.renamesIn(commit+"^", commit)
	if err != nil {
		return nil, err
	}
	if commitRenames.of == nil || len(commitRenames.of) > 1000 {
		commitRenames.of = map[string]map[string]string{}
	}
	commitRenames.of[commit] = r
	return r, nil
}

var commitRenames struct {
	sync.Mutex
	of map[string]map[string]string
}

// seenFile, in the worktree's git directory, keeps what idsSeen read, so that a command
// reads the commits since only. Its first line names the format and the commit it is of.
const (
	seenFile   = "gtix-ids-seen"
	seenFormat = "gtix-ids-seen-1"
)

var seenCache struct {
	sync.Mutex
	root, head string
	ids        map[string]string
}

// idsSeen is every ticket id a commit of the branch had, and for each the last commit that
// removed its file ("" when none did; a rename removes it too). What it kept of commits a
// sync replaced since (squashed, rebased) stays: an id is no less used, and lastDeletion
// checks the commit. Not to be changed by the caller.
func (s *Store) idsSeen() (map[string]string, error) {
	seenCache.Lock()
	defer seenCache.Unlock()
	head := revParse(s.Root, "rev-parse", "--verify", "-q", "HEAD")
	if head == "" {
		return nil, nil // no commit yet
	}
	if seenCache.root == s.Root && seenCache.head == head {
		return seenCache.ids, nil
	}
	path := filepath.Join(s.adminDir(), seenFile)
	ids, rng := map[string]string{}, head
	if data, err := os.ReadFile(path); err == nil {
		first, rest, _ := strings.Cut(string(data), "\n")
		f := strings.Fields(first)
		if len(f) == 2 && f[0] == seenFormat && strings.HasSuffix(rest, "end\n") {
			if _, err := git(s.Root, "cat-file", "-e", f[1]+"^{commit}"); err == nil {
				for l := range strings.SplitSeq(strings.TrimSuffix(rest, "end\n"), "\n") {
					if id, commit, ok := strings.Cut(l, " "); ok {
						ids[id] = commit
					}
				}
				rng = f[1] + ".." + head
			}
		}
	}
	if rng != head+".."+head {
		out, err := git(s.Root, "log", "--no-renames", "--name-status", "--format=commit %H", rng, "--", "tickets/")
		if err != nil {
			return nil, err
		}
		commit, now := "", map[string]bool{} // removed in the commits read now: the newest comes first
		for l := range strings.SplitSeq(out, "\n") {
			if h, ok := strings.CutPrefix(l, "commit "); ok {
				commit = h
				continue
			}
			how, p, _ := strings.Cut(l, "\t")
			id, ok := strings.CutSuffix(strings.TrimPrefix(p, "tickets/"), ".md")
			if !ok || ticket.ValidateID(id) != nil {
				continue
			}
			if how == "D" && !now[id] {
				ids[id], now[id] = commit, true
			} else if _, ok := ids[id]; !ok {
				ids[id] = ""
			}
		}
		if sh, _ := git(s.Root, "rev-parse", "--is-shallow-repository"); strings.TrimSpace(sh) == "false" { // a shallow history may grow at its other end
			s.keepSeen(path, head, ids)
		}
	}
	seenCache.root, seenCache.head, seenCache.ids = s.Root, head, ids
	return ids, nil
}

// keepSeen writes seenFile, whole or not at all; without it the next command reads more.
func (s *Store) keepSeen(path, head string, ids map[string]string) {
	var b strings.Builder
	b.WriteString(seenFormat + " " + head + "\n")
	for _, id := range sortedKeys(ids) {
		b.WriteString(id + " " + ids[id] + "\n")
	}
	b.WriteString("end\n")
	f, err := os.CreateTemp(filepath.Dir(path), seenFile+"-*")
	if err != nil {
		return
	}
	_, werr := f.WriteString(b.String())
	if err := errors.Join(werr, f.Close()); err != nil || os.Rename(f.Name(), path) != nil {
		_ = os.Remove(f.Name())
	}
}

// oldIDs is every id the logs here say a ticket was renamed from. A rename squashed with the
// one before leaves no commit that had the id between.
func (s *Store) oldIDs() (map[string]bool, error) {
	entries, err := os.ReadDir(s.ticketsDir())
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		data, err := readRegular(filepath.Join(s.ticketsDir(), e.Name()), maxLogSize)
		if err != nil || !bytes.Contains(data, []byte(`"renamed from `)) {
			continue
		}
		for l := range bytes.Lines(data) {
			if old, ok := renamedFrom(l); ok {
				out[old] = true
			}
		}
	}
	return out, nil
}
