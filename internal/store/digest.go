package store

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/digest"
	"gtix.dev/internal/ticket"
)

// ForMe and Others split the changes of a sync.
func (r SyncResult) ForMe() []digest.Change {
	return slices.DeleteFunc(slices.Clone(r.Changes), func(c digest.Change) bool { return !c.ForMe })
}

func (r SyncResult) Others() []digest.Change {
	return slices.DeleteFunc(slices.Clone(r.Changes), func(c digest.Change) bool { return c.ForMe })
}

// syncedFile holds the time of the last successful sync, next to the pending file.
const syncedFile = "gtix-synced"

func (s *Store) markSynced() {
	_ = os.WriteFile(filepath.Join(s.adminDir(), syncedFile), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644)
}

// LastSync is when this store last synced successfully, zero if never (or not a git store).
func (s *Store) LastSync() time.Time {
	if !s.Git {
		return time.Time{}
	}
	b, err := os.ReadFile(filepath.Join(s.adminDir(), syncedFile))
	if err != nil {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	return t
}

// digest lists what the commits base..tip did to the tickets, for me. It is best effort: a
// sync that worked is not failed by a digest that could not be made (a shallow clone may not
// have the merge-base), it just has no digest.
func (s *Store) digest(base, tip, me string) []digest.Change {
	if base == "" || tip == "" || base == tip {
		return nil
	}
	out, err := git(s.Root, "diff", "-U0", "--no-renames", "--no-color", "--no-ext-diff", base, tip, "--", "tickets/")
	if err != nil {
		return nil
	}
	ids, added := digest.ParseDiff(out)
	if len(ids) == 0 {
		return nil
	}
	var specs []string
	for _, id := range ids {
		specs = append(specs, base+":tickets/"+id+".md", tip+":tickets/"+id+".md")
	}
	blobs := catFiles(s.Root, specs)
	parse := func(spec string) *ticket.Ticket {
		b, ok := blobs[spec]
		if !ok {
			return nil
		}
		t, err := ticket.Parse(b)
		if err != nil {
			return nil
		}
		return t
	}
	var changes []digest.Change
	closedNow := map[string]bool{}
	for _, id := range ids {
		old, cur := parse(base+":tickets/"+id+".md"), parse(tip+":tickets/"+id+".md")
		if old == nil && cur == nil {
			continue // a log without a ticket, or a file that does not parse at either end
		}
		entries, _ := parseLog([]byte(strings.Join(added[id], "\n")))
		cs := digest.Ticket(old, cur, entries, me)
		for i := range cs {
			if cs[i].Actor == "" { // nothing in the log says who: the commit does
				cs[i].Actor = s.lastAuthor(base, tip, id)
			}
		}
		changes = append(changes, cs...)
		if cur != nil && cur.Status == ticket.Closed && (old == nil || old.Status != ticket.Closed) {
			closedNow[id] = true
		}
	}
	return append(changes, s.unblocked(closedNow, me)...)
}

// catFiles reads many blobs with one git process; a spec that does not exist is left out.
func catFiles(dir string, specs []string) map[string][]byte {
	got := map[string][]byte{}
	cmd := gitCmd(dir, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(strings.Join(specs, "\n") + "\n")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return got
	}
	r := bufio.NewReader(&stdout)
	for _, spec := range specs {
		head, err := r.ReadString('\n')
		if err != nil {
			break
		}
		f := strings.Fields(head)
		if len(f) != 3 {
			continue // "<spec> missing": no content follows
		}
		n, err := strconv.Atoi(f[2])
		if err != nil {
			break
		}
		if f[1] != "blob" || n > maxTicketSize { // skip its content, or every later file is read from the wrong place
			if _, err := io.CopyN(io.Discard, r, int64(n)+1); err != nil {
				break
			}
			continue
		}
		b := make([]byte, n+1) // the content and its newline
		if _, err := io.ReadFull(r, b); err != nil {
			break
		}
		got[spec] = b[:n]
	}
	return got
}

// lastAuthor is the author of the newest commit in base..tip that touched the ticket.
func (s *Store) lastAuthor(base, tip, id string) string {
	out, err := git(s.Root, "log", "-1", "--format=%an", base+".."+tip, "--", "tickets/"+id+".md", "tickets/"+id+".jsonl")
	if err != nil {
		return ""
	}
	return ticket.Clean(strings.TrimSpace(out), false)
}

// unblocked lists my open tickets that waited on a ticket closed by this sync and now wait
// on nothing: they can be started. It reads the integrated store, where local changes count.
func (s *Store) unblocked(closedNow map[string]bool, me string) []digest.Change {
	if len(closedNow) == 0 || me == "" {
		return nil
	}
	sn, err := (&Loader{S: s}).Load()
	if err != nil {
		return nil
	}
	byID := make(map[string]*ticket.Ticket, len(sn.Tickets))
	for _, t := range sn.Tickets {
		byID[t.ID] = t
	}
	var out []digest.Change
	for _, t := range sn.Tickets {
		if t.Assignee != me || t.Status == ticket.Closed || !slices.ContainsFunc(t.Deps, func(d string) bool { return closedNow[d] }) {
			continue
		}
		if slices.ContainsFunc(t.Deps, func(d string) bool { dt := byID[d]; return dt == nil || dt.Status != ticket.Closed }) {
			continue
		}
		out = append(out, digest.Change{Ticket: t.ID, Title: t.Title, Scope: t.Scope, Kind: digest.ChangeUnblocked,
			Text: "unblocked: its dependencies are closed", ForMe: true})
	}
	return out
}

// synced records a successful sync and adds the digest of what came in.
func (s *Store) synced(res SyncResult, base, tip string) SyncResult {
	s.markSynced()
	res.Changes = s.digest(base, tip, coderepo.Actor())
	return res
}

// revParse runs a git command that prints one revision, "" when it fails.
func revParse(dir string, args ...string) string {
	out, err := git(dir, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
