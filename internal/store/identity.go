package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gtix.dev/internal/ticket"
)

// renamesIn is the renames from..to made: each id a ticket had at from and gave up for
// another, with the id it has at to (a chain x to y to z is x to z). The log at to names the
// old id ("renamed from" it, or "restored as" another), and both are versions of one ticket
// (trait.same); git's own rename detection is not asked, it goes by the similarity of the text
// and gives up on many files. The old id may be another ticket's at to (two ids swapped). A
// mapping that is not one to one is left out.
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
	ids := map[string]bool{}
	for f, olds := range said {
		ids[f] = true
		for _, old := range olds {
			ids[old] = true
		}
	}
	before, err := s.traitsOf(from, sortedKeys(ids))
	if err != nil {
		return nil, err
	}
	after, err := s.traitsOf(to, sortedKeys(ids))
	if err != nil {
		return nil, err
	}
	renames, tied := map[string]string{}, map[string]bool{}
	for _, f := range sortedKeys(said) {
		if before[f].same(after[f]) {
			continue // it has the id it had
		}
		for _, old := range said[f] {
			if !before[old].same(after[f]) || before[old].same(after[old]) || renames[old] == f {
				continue
			}
			tied[old] = renames[old] != ""
			renames[old] = f
		}
	}
	for old, two := range tied {
		if two { // a copy of it: no telling which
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
	var of []string
	for _, n := range names {
		of = append(of, oids[n])
	}
	err = s.objects(of, func(i, size int, r io.Reader) error {
		limit := maxTicketSize
		if strings.HasSuffix(names[i], ".jsonl") {
			limit = maxLogSize
		}
		if size > limit {
			return fmt.Errorf("tickets/%s at %s is larger than gtix reads (%d bytes)", names[i], rev, size)
		}
		data := make([]byte, size)
		_, err := io.ReadFull(r, data)
		out[names[i]] = data
		return err
	})
	return out, err
}

// objects reads blobs, all with one git: each gets the place in oids, the size and the content,
// which it need not read.
func (s *Store) objects(oids []string, each func(i, size int, r io.Reader) error) error {
	if len(oids) == 0 {
		return nil
	}
	cmd := gitCmd(s.Root, "cat-file", "--batch")
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stderr = strings.NewReader(strings.Join(oids, "\n")+"\n"), &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	read := func() error {
		r := bufio.NewReader(pipe)
		for i := range oids {
			head, err := r.ReadString('\n')
			if err != nil {
				return err
			}
			head = strings.TrimSuffix(head, "\n")
			f := strings.Fields(head)
			if len(f) != 3 { // "missing": a damaged repository
				return fmt.Errorf("git says %q", head)
			}
			size, err := strconv.Atoi(f[2])
			if err != nil {
				return err
			}
			content := io.LimitReader(r, int64(size))
			if err := each(i, size, content); err != nil {
				return err
			}
			if _, err := io.Copy(io.Discard, content); err != nil {
				return err
			}
			if _, err := r.Discard(1); err != nil { // the newline git adds
				return err
			}
		}
		return nil
	}
	rerr := read()
	if rerr != nil {
		_ = cmd.Process.Kill()
	}
	if err := cmd.Wait(); rerr == nil && err != nil {
		return fmt.Errorf("git cat-file: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return rerr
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
