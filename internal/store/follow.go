package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gtix.dev/internal/ticket"
)

// version is a ticket as one commit has it: its files, and the ticket when it can be read.
type version struct {
	id      string
	md, log []byte
	t       *ticket.Ticket
}

// merged is one ticket through a sync: at the last common commit, on origin and here (nil
// where it is not), whatever id it has in each; id is the one it ends with, "" when it ends
// deleted.
type merged struct {
	base, up, here *version
	id             string
}

// syncSide is what one side made of the last common commit.
type syncSide struct {
	rev     string
	renames map[string]string
	changed map[string]bool // paths
	files   map[string][]byte
	owner   map[string]*merged // by the id the ticket has on this side
}

// mergeRenames merges the local commits with origin's ticket by ticket, when one side
// renamed a ticket (gtix rename, short ids) the other worked on. A rebase replays files: a
// change to a renamed ticket would bring its old file back beside the new one, or change
// another ticket that has the old id now. Here a ticket is followed through its renames on
// both sides (renamesIn); then for each ticket
//   - the id is origin's when origin renamed it, else the local one; when another ticket has
//     that id on origin, the local ticket gets a new one;
//   - the ticket file is the side's that changed it, else settled as resolve does: a claim
//     origin has wins, then the newer; the logs are united;
//   - parent and deps mean the same tickets as on the side they come from.
//
// It does the same for a ticket without a log that one side deleted and the other logged on
// (loggedAndDeleted), which a rebase takes for two changes that do not touch; and for a
// deleted ticket that both sides restored and that has two ids now (addedTwice).
//
// The local commits become one on top of origin's. It reports false, and does nothing, when no
// rename meets work of the other side and there is no such ticket. Should gtix die before the
// commit, the next change puts the store back (the fold marker); should a step fail, so does
// this.
func (s *Store) mergeRenames(res *SyncResult, onto string) (bool, error) {
	up, here := &syncSide{rev: s.trackRef()}, &syncSide{rev: "HEAD"}
	for _, side := range []*syncSide{up, here} {
		var err error
		if side.renames, err = s.renamesIn(onto, side.rev); err != nil {
			return false, err
		}
	}
	for _, side := range []*syncSide{up, here} {
		out, err := git(s.Root, "diff", "--no-renames", "--name-only", "-z", onto, side.rev)
		if err != nil {
			return false, err
		}
		side.changed = map[string]bool{}
		for p := range strings.SplitSeq(out, "\x00") {
			if p != "" {
				side.changed[p] = true
			}
		}
	}
	theirs, err := s.meets(up.renames, here, onto)
	if err != nil {
		return false, err
	}
	ours, err := s.meets(here.renames, up, onto)
	if err != nil {
		return false, err
	}
	twice, err := s.addedTwice(onto, up, here)
	if err != nil {
		return false, err
	}
	bare := append(s.loggedAndDeleted(onto, up, here), s.loggedAndDeleted(onto, here, up)...)
	if len(theirs)+len(ours)+len(bare)+len(twice) == 0 {
		return false, nil
	}
	head, track := revParse(s.Root, "rev-parse", "HEAD"), revParse(s.Root, "rev-parse", up.rev)
	want, notes, err := s.mergeTickets(res, onto, up, here)
	if err != nil {
		return false, err
	}
	files, more, err := s.mergeFiles(onto, up, here)
	if err != nil {
		return false, err
	}
	notes = append(notes, more...)
	lines, err := s.messages(onto)
	if err != nil {
		return false, err
	}
	n := len(lines)
	if len(theirs) > 0 {
		lines = append(lines, "gtix: followed the renames of another clone: "+arrows(theirs, up.renames))
	}
	if len(ours) > 0 {
		lines = append(lines, "gtix: followed the renames made here in what came from another clone: "+arrows(ours, here.renames))
	}
	if len(bare) > 0 {
		lines = append(lines, "gtix: kept, deleted in one clone and logged on in another: "+strings.Join(bare, ", "))
	}
	if len(twice) > 0 {
		lines = append(lines, "gtix: one ticket each, restored in two clones under different ids: "+strings.Join(twice, ", "))
	}
	if err := s.writeMerged(head, track, want, files, up, batchMessage(lines)); err != nil {
		return false, err
	}
	for _, note := range notes {
		Notify(note)
	}
	if n > 1 {
		res.Squashed = n
	}
	if n > 1 && (s.Repo == "" || !SquashOn(s.Root)) { // where commits else go up as they are
		Notify(fmt.Sprintf("the %d local changes became one commit, to merge them with those of another clone", n))
	}
	return true, nil
}

// meets is the renames that touch work of the other side: a ticket changed there has the old
// or the new id, or refers to it, or did at the last common commit (onto): the rename wrote
// the reference anew that the other side took away.
func (s *Store) meets(renames map[string]string, other *syncSide, onto string) ([]string, error) {
	if len(renames) == 0 {
		return nil, nil
	}
	used := map[string]bool{}
	var names []string
	for p := range other.changed {
		if id, ok := ticketPath(p); ok {
			used[id] = true
			names = append(names, id+".md")
		}
	}
	for _, rev := range []string{onto, other.rev} {
		ts, err := s.ticketsAt(rev, names)
		if err != nil {
			return nil, err
		}
		for _, t := range ts {
			for _, ref := range append([]string{t.Parent}, t.Deps...) {
				used[ref] = true
			}
		}
	}
	var out []string
	for _, old := range sortedKeys(renames) {
		if used[old] || used[renames[old]] {
			out = append(out, old)
		}
	}
	return out, nil
}

// loggedAndDeleted is the tickets that had no log at the last common commit (imported, or made
// by hand), deleted by one side while the other wrote their first log entry. To git these are
// a file deleted and another one added: a rebase would drop the ticket and leave its log.
func (s *Store) loggedAndDeleted(onto string, deleter, logger *syncSide) []string {
	has := func(rev, name string) bool {
		_, err := git(s.Root, "cat-file", "-e", rev+":tickets/"+name)
		return err == nil
	}
	var out []string
	for _, p := range sortedKeys(deleter.changed) {
		id, ok := ticketPath(p)
		log := "tickets/" + id + ".jsonl"
		if !ok || p == log || deleter.renames[id] != "" || deleter.changed[log] || !logger.changed[log] {
			continue
		}
		if has(onto, id+".md") && !has(onto, id+".jsonl") && !has(deleter.rev, id+".md") && has(logger.rev, id+".md") {
			out = append(out, id)
		}
	}
	return out
}

// addedTwice is the tickets both sides have and the last common commit has not, under two ids:
// "<local> and <origin's>".
func (s *Store) addedTwice(onto string, up, here *syncSide) ([]string, error) {
	var ids [2][]string
	var of [2]map[string]trait
	for i, side := range []*syncSide{up, here} {
		var changed []string
		for _, p := range sortedKeys(side.changed) {
			if id, ok := ticketPath(p); ok && strings.HasSuffix(p, ".md") {
				changed = append(changed, id)
			}
		}
		if len(changed) == 0 {
			return nil, nil
		}
		old, err := s.traitsOf(onto, changed)
		if err != nil {
			return nil, err
		}
		if of[i], err = s.traitsOf(side.rev, changed); err != nil {
			return nil, err
		}
		renamed := map[string]bool{}
		for _, id := range side.renames {
			renamed[id] = true
		}
		for _, id := range changed { // not those that were there, under whatever id
			t, ok := of[i][id]
			if ok && !t.same(old[id]) && !renamed[id] {
				ids[i] = append(ids[i], id)
			}
		}
	}
	theirs := map[string][]string{} // by first id
	for _, id := range ids[0] {
		o := of[0][id].Origin
		theirs[o] = append(theirs[o], id)
	}
	var out []string
	for _, id := range ids[1] {
		t := of[1][id]
		for _, other := range theirs[t.Origin] {
			if other != id && t.same(of[0][other]) {
				out = append(out, id+" and "+other)
			}
		}
	}
	return out, nil
}

// ticketPath is the id in the path of a ticket's file or log.
func ticketPath(p string) (string, bool) {
	name, ok := strings.CutPrefix(p, "tickets/")
	id, md := strings.CutSuffix(name, ".md")
	if !md {
		id, md = strings.CutSuffix(name, ".jsonl")
	}
	return id, ok && md && ticket.ValidateID(id) == nil
}

func arrows(olds []string, renames map[string]string) string {
	var out []string
	for i, old := range olds {
		if i == 20 {
			out = append(out, fmt.Sprintf("and %d more", len(olds)-i))
			break
		}
		out = append(out, old+" → "+renames[old])
	}
	return strings.Join(out, ", ")
}

// mergeTickets is the ticket files (<id>.md, <id>.jsonl) as they are after the merge, of every
// ticket a side changed, and what to tell the user about them.
func (s *Store) mergeTickets(res *SyncResult, onto string, up, here *syncSide) (map[string][]byte, []string, error) {
	var names []string
	for _, side := range []*syncSide{up, here} {
		for p := range side.changed {
			if id, ok := ticketPath(p); ok {
				names = append(names, id+".md", id+".jsonl")
			}
		}
	}
	base := &syncSide{rev: onto}
	for _, side := range []*syncSide{base, up, here} {
		var err error
		if side.files, err = s.filesAt(side.rev, names); err != nil {
			return nil, nil, err
		}
		side.owner = map[string]*merged{}
	}

	// which file is which ticket
	var all []*merged
	for _, id := range base.ids() {
		m := &merged{base: base.version(id)}
		m.up, m.here = up.find(m.base), here.find(m.base)
		base.owner[id] = m
		all = append(all, m)
		if m.up != nil {
			up.owner[m.up.id] = m
		}
		if m.here != nil {
			here.owner[m.here.id] = m
		}
	}
	for _, id := range up.ids() {
		if up.owner[id] == nil {
			m := &merged{up: up.version(id)}
			up.owner[id] = m
			all = append(all, m)
		}
	}
	for _, id := range here.ids() {
		if here.owner[id] != nil {
			continue
		}
		v := here.version(id)
		if m := up.owner[id]; m != nil && m.base == nil && sameVersion(m.up, v) { // one import in both clones
			m.here, here.owner[id] = v, m
			continue
		}
		if m := restored(up, here, v); m != nil { // in both clones, under two ids
			m.here, here.owner[id] = v, m
			continue
		}
		m := &merged{here: v}
		here.owner[id] = m
		all = append(all, m)
	}

	// deleted on one side: gone, unless the other changed it
	var notes []string
	taken, local := map[string]bool{}, []*merged{}
	for id := range up.owner {
		taken[id] = false
	}
	for _, m := range all {
		switch {
		case m.up == nil && m.here == nil:
			continue
		case m.base == nil || m.up != nil && m.here != nil:
		case m.here == nil:
			if m.up.id != m.base.id {
				note := fmt.Sprintf("%s was renamed to %s in another clone, and deleted here: %s kept", m.base.id, m.up.id, m.up.id)
				res.Kept, notes = append(res.Kept, note), append(notes, note)
			} else if up.differs(m.up, base, m.base) {
				note := m.up.id + " was deleted here but changed in another clone: kept"
				res.Kept, notes = append(res.Kept, note), append(notes, note)
			} else {
				continue
			}
		default:
			if m.here.id == m.base.id && !here.differs(m.here, base, m.base) {
				continue
			}
			note := m.here.id + " was deleted in another clone but changed here: kept"
			res.Kept, notes = append(res.Kept, note), append(notes, note)
		}
		if m.up != nil && !m.renamedHere() {
			m.id, taken[m.up.id] = m.up.id, true // origin's id, unless only this side renamed it
			if m.base == nil && m.here != nil && m.here.id != m.up.id {
				notes = append(notes, fmt.Sprintf("%s was restored in another clone too, as %s: it has that id now", m.here.id, m.up.id))
			}
		} else {
			local = append(local, m)
		}
	}
	for _, m := range local {
		id := m.here.id
		if taken[id] {
			var err error
			for taken[id] || up.has(id) || here.has(id) {
				if id, err = s.NewID(); err != nil {
					return nil, nil, err
				}
			}
			res.Renamed = append(res.Renamed, m.here.id+" → "+id)
			how := "also created in another clone"
			if m.base != nil {
				how = "taken by another ticket in another clone"
			}
			notes = append(notes, fmt.Sprintf("%s (%q) was %s: the local one is now %s", m.here.id, m.here.title(), how, id))
		}
		m.id, taken[id] = id, true
	}

	want := map[string][]byte{}
	for _, m := range all {
		if m.id == "" {
			continue
		}
		md, log, both, err := m.merge(base, up, here)
		if err != nil {
			return nil, nil, fmt.Errorf("resolving %s.md: %w", m.id, err)
		}
		if md != nil {
			want[m.id+".md"] = md
		}
		if len(log) > 0 {
			want[m.id+".jsonl"] = log
		}
		if both && !slices.Contains(res.Resolved, m.id+".md") {
			res.Resolved = append(res.Resolved, m.id+".md")
		}
	}
	return want, notes, nil
}

// restored is the ticket v of this side that only origin has too, under another id: one the
// last common commit does not have, or has as deleted.
func restored(up, here *syncSide, v *version) *merged {
	if v.t == nil {
		return nil
	}
	mine, _ := traitOf(v.id, v.md, v.log)
	for _, id := range sortedKeys(up.owner) {
		m := up.owner[id]
		if m.base != nil || m.here != nil || m.up.t == nil || !m.up.t.Created.Equal(v.t.Created) {
			continue
		}
		if t, _ := traitOf(id, m.up.md, m.up.log); !t.same(mine) {
			continue
		}
		if o := here.version(id); o == nil || !sameVersion(m.up, o) { // else that one is it
			return m
		}
	}
	return nil
}

// renamedHere tells that this side renamed the ticket and origin did not.
func (m *merged) renamedHere() bool {
	switch {
	case m.here == nil || m.up == nil || m.here.id == m.up.id:
		return false
	case m.base != nil:
		return m.up.id == m.base.id
	}
	_, mine := traitOf(m.here.id, m.here.md, m.here.log)
	_, theirs := traitOf(m.up.id, m.up.md, m.up.log)
	return slices.Contains(mine, m.up.id) && !slices.Contains(theirs, m.here.id)
}

func (x *syncSide) has(id string) bool {
	return x.files[id+".md"] != nil || x.files[id+".jsonl"] != nil
}

func (x *syncSide) ids() []string {
	seen := map[string]bool{}
	for name := range x.files {
		id, _ := ticketPath("tickets/" + name)
		seen[id] = true
	}
	return sortedKeys(seen)
}

func (x *syncSide) version(id string) *version {
	if !x.has(id) {
		return nil
	}
	v := &version{id: id, md: x.files[id+".md"], log: x.files[id+".jsonl"]}
	if t, err := ticket.Parse(v.md); err == nil {
		v.t = t
	}
	return v
}

func (v *version) title() string {
	if v.t == nil {
		return ""
	}
	return v.t.Title
}

// find is the ticket of the last common commit as this side has it: under its new id when it
// renamed it, else under its own, unless another ticket has that now.
func (x *syncSide) find(b *version) *version {
	if to := x.renames[b.id]; to != "" {
		return x.version(to)
	}
	for _, to := range x.renames {
		if to == b.id {
			return nil
		}
	}
	if v := x.version(b.id); v != nil && sameVersion(b, v) {
		return v
	}
	return nil
}

// sameVersion tells two versions under one id from two tickets that got the same id. A file
// that cannot be read is taken for the ticket its name says.
func sameVersion(a, b *version) bool {
	if a.t == nil || b.t == nil {
		return true
	}
	x, _ := traitOf(a.id, a.md, a.log)
	y, _ := traitOf(b.id, b.md, b.log)
	return x.same(y) || !x.Created.Equal(y.Created) && sameTicket(a.t, b.t)
}

// plain is the ticket file with the ids it refers to given by name, and none of its own: two
// versions that differ by renames only are equal.
func (x *syncSide) plain(v *version, name func(*merged) string) ([]byte, error) {
	if v.t == nil {
		return v.md, nil
	}
	t := *v.t
	t.ID, t.Origin = "x", ""
	t.Parent, t.Deps = x.refs(v.t, name)
	return t.Render()
}

func (x *syncSide) refs(t *ticket.Ticket, name func(*merged) string) (string, []string) {
	to := func(ref string) string {
		if m := x.owner[ref]; ref != "" && m != nil {
			if n := name(m); n != "" {
				return n
			}
		}
		return ref
	}
	var deps []string
	for _, d := range t.Deps {
		if d = to(d); !slices.Contains(deps, d) {
			deps = append(deps, d)
		}
	}
	return to(t.Parent), deps
}

// differs tells whether side x changed the ticket since the last common commit, but for ids.
func (x *syncSide) differs(v *version, base *syncSide, b *version) bool {
	return x.mdDiffers(v, base, b) || !slices.Equal(logKeys(v.log), logKeys(b.log))
}

func (x *syncSide) mdDiffers(v *version, base *syncSide, b *version) bool {
	name := func(m *merged) string { return fmt.Sprintf("%p", m) } // the ticket itself, whatever its id
	p, err1 := x.plain(v, name)
	q, err2 := base.plain(b, name)
	return err1 != nil || err2 != nil || !bytes.Equal(p, q)
}

// merge is the ticket's files after the merge; both says that the two sides changed the
// ticket file.
func (m *merged) merge(base, up, here *syncSide) (md, log []byte, both bool, err error) {
	from, v := up, m.up
	switch {
	case m.up == nil:
		from, v = here, m.here
	case m.here == nil:
	case m.base != nil && !here.mdDiffers(m.here, base, m.base):
	case m.base != nil && !up.mdDiffers(m.up, base, m.base):
		from, v = here, m.here
	case !here.mdDiffers(m.here, up, m.up):
	default:
		both = true
		switch {
		case m.up.t == nil && m.here.t == nil && !bytes.Equal(m.up.md, m.here.md):
			return nil, nil, true, errors.New("neither side can be read")
		case m.here.t == nil: // origin's
		case m.up.t == nil || !keepsClaim(m.up.t, m.here.t) && m.here.t.Updated.After(m.up.t.Updated):
			from, v = here, m.here
		}
	}
	if md = v.md; v.t != nil {
		parent, deps := from.refs(v.t, func(o *merged) string { return o.id })
		origin := v.t.Origin
		for _, o := range []*version{m.up, m.here, m.base} { // a side that did not rename it has none
			if origin == "" && o != nil && o.t != nil {
				origin = o.t.Origin
			}
		}
		if v.t.ID != m.id || parent != v.t.Parent || !slices.Equal(deps, v.t.Deps) || origin != v.t.Origin {
			t := *v.t
			if t.Origin = origin; t.ID != m.id {
				withOrigin(&t, v.log)
			}
			t.ID, t.Parent, t.Deps = m.id, parent, deps
			if md, err = rendered(&t); err != nil {
				return nil, nil, both, err
			}
		}
	}
	switch {
	case m.up == nil || m.here == nil:
		log = v.log
	case m.base != nil && slices.Equal(logKeys(m.here.log), logKeys(m.base.log)):
		log = m.up.log
	case m.base != nil && slices.Equal(logKeys(m.up.log), logKeys(m.base.log)):
		log = m.here.log
	default:
		log = unionLines(m.up.log, m.here.log)
	}
	if len(log) > 0 {
		log = renameInLog(log, m.id)
	}
	return md, log, both, nil
}

// logKeys is the lines of a log as unionLines tells them apart.
func logKeys(log []byte) []string {
	var out []string
	for l := range strings.SplitSeq(string(log), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, logKey(l))
		}
	}
	return out
}

// logKey is a log line without its form (the order of its keys) and the ticket's id, which a
// rename changes.
func logKey(line string) string {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(line), &m) != nil {
		return line
	}
	delete(m, "ticket")
	b, err := json.Marshal(m)
	if err != nil {
		return line
	}
	return string(b)
}

// writeMerged makes the merge the one local commit on top of origin (track): the ticket files
// want, and of the branch's other files those that differ from origin's (nil: removed). It puts
// the store back to head when it fails.
func (s *Store) writeMerged(head, track string, want map[string][]byte, files map[string]*branchFile, up *syncSide, msg string) (err error) {
	if err := os.WriteFile(s.foldPath(), []byte(head+" "+track+"\n"), 0o644); err != nil {
		return err
	}
	stuck := false // not put back: the marker stays, and the next change tries again
	defer func() {
		if !stuck {
			_ = os.Remove(s.foldPath())
		}
	}()
	defer func() {
		if err == nil {
			return
		}
		err = fmt.Errorf("following the renames of another clone: %w", err)
		if perr := s.putBack(head); perr != nil {
			stuck = true
			err = fmt.Errorf("%w; and the store could not be put back to %s: %v", err, head, perr)
		}
	}()
	if _, err := git(s.Root, "reset", "-q", "--hard", track); err != nil {
		return err
	}
	afterSquashReset()
	for _, id := range up.ids() {
		for _, name := range []string{id + ".md", id + ".jsonl"} {
			if up.files[name] != nil && want[name] == nil {
				if err := os.Remove(filepath.Join(s.ticketsDir(), name)); err != nil {
					return err
				}
			}
		}
	}
	if err := os.MkdirAll(s.ticketsDir(), 0o755); err != nil {
		return err
	}
	for _, name := range sortedKeys(want) {
		if up.files[name] != nil && bytes.Equal(up.files[name], want[name]) {
			continue
		}
		if err := writeNew(filepath.Join(s.ticketsDir(), name), want[name]); err != nil {
			return err
		}
	}
	if err := s.writeFiles(files); err != nil {
		return err
	}
	if err := beforeMergeCommit(); err != nil {
		return err
	}
	if err := s.stage(); err != nil {
		return err
	}
	if _, err := git(s.Root, "diff", "--cached", "--quiet"); err == nil {
		return nil // all of it was on origin already
	}
	if _, err := git(s.Root, "commit", "-q", "-m", msg); err != nil {
		if h := signingHintFor(s.Root, err); h != "" {
			return fmt.Errorf("%w (%s)", err, h)
		}
		return err
	}
	return nil
}

// branchFile is a file of the branch as git has it: its mode (100755 executable, 120000 a link)
// and its text.
type branchFile struct{ mode, oid, text string }

func (s *Store) branchFile(rev, p string) (*branchFile, error) {
	out, err := git(s.Root, "--literal-pathspecs", "ls-tree", "-z", "--full-tree", rev, "--", p)
	if err != nil || out == "" {
		return nil, err
	}
	head, _, _ := strings.Cut(out, "\t")
	f := strings.Fields(head)
	if len(f) != 3 || f[1] != "blob" {
		return nil, nil // a directory now
	}
	text, err := git(s.Root, "cat-file", "blob", f[2])
	return &branchFile{mode: f[0], oid: f[2], text: text}, err
}

// mergeFiles is the files of the branch other than tickets that the merge makes differ from
// origin's (nil: removed): the local one, or merged from both sides. As in a rebase, changes
// that clash leave origin's version, and a file only one side has stays; what that drops is noted.
func (s *Store) mergeFiles(onto string, up, here *syncSide) (map[string]*branchFile, []string, error) {
	out, notes := map[string]*branchFile{}, []string{}
	for _, p := range sortedKeys(here.changed) {
		if _, ok := ticketPath(p); ok {
			continue
		}
		var v [3]*branchFile
		for i, rev := range []string{"HEAD", onto, up.rev} {
			var err error
			if v[i], err = s.branchFile(rev, p); err != nil {
				return nil, nil, err
			}
		}
		l, b, u := v[0], v[1], v[2]
		switch {
		case !up.changed[p]:
			out[p] = l
		case l == nil || u != nil && *l == *u:
		case p == FormatFile && u != nil:
			if string(newerFormat([]byte(u.text), []byte(l.text))) != u.text {
				out[p] = l
			}
		case u == nil:
			out[p] = l
			notes = append(notes, p+" was deleted in another clone but changed here: kept")
		default:
			text, ok, err := s.mergeText(l, b, u)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				notes = append(notes, p+" was changed in another clone and here, in the same place: the other clone's version is kept")
				continue
			}
			mode := u.mode
			if b != nil && b.mode == u.mode {
				mode = l.mode
			}
			out[p] = &branchFile{mode: mode, text: text}
		}
	}
	return out, notes, nil
}

// newerFormat is the format marker of the two with the higher version (up's when equal): what
// needs it, shortened ids, is in the merged store too.
func newerFormat(up, here []byte) []byte {
	v := func(b []byte) int { n, _ := strconv.Atoi(strings.TrimSpace(string(b))); return n }
	if v(here) > v(up) {
		return here
	}
	return up
}

// mergeText merges two versions of a file made from base (nil: made twice); false when their
// changes clash, or it is no text.
func (s *Store) mergeText(here, base, up *branchFile) (string, bool, error) {
	if base == nil {
		base = &branchFile{}
	}
	switch {
	case here.oid == up.oid || up.oid == base.oid:
		return here.text, true, nil
	case here.oid == base.oid:
		return up.text, true, nil
	}
	dir, err := os.MkdirTemp("", "gtix-merge-")
	if err != nil {
		return "", false, err
	}
	defer os.RemoveAll(dir)
	args := []string{"merge-file", "-p"}
	for i, f := range []*branchFile{here, base, up} {
		if f.mode == "120000" {
			return "", false, nil
		}
		name := filepath.Join(dir, fmt.Sprint(i))
		if err := os.WriteFile(name, []byte(f.text), 0o600); err != nil {
			return "", false, err
		}
		args = append(args, name)
	}
	text, err := git(s.Root, args...)
	return text, err == nil, nil
}

// writeFiles writes them (nil: removes), the removals first: a file may take a directory's place.
func (s *Store) writeFiles(files map[string]*branchFile) error {
	for _, p := range sortedKeys(files) {
		at := filepath.Join(s.Root, p)
		if err := os.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) && files[p] == nil {
			return err
		}
		if files[p] == nil {
			for d := filepath.Dir(at); d != s.Root && os.Remove(d) == nil; d = filepath.Dir(d) {
			}
		}
	}
	for _, p := range sortedKeys(files) {
		f, at := files[p], filepath.Join(s.Root, p)
		if f == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			return err
		}
		perm := os.FileMode(0o644)
		if f.mode == "100755" {
			perm = 0o755
		}
		if err := os.WriteFile(at, []byte(f.text), perm); err != nil {
			return err
		}
		if f.mode == "120000" { // a file with its target here, as everywhere in the store (core.symlinks)
			if _, err := git(s.Root, "update-index", "--add", "--cacheinfo", f.mode+","+f.oid+","+p); err != nil {
				return err
			}
		}
	}
	return nil
}

// beforeMergeCommit runs just before writeMerged commits: tests fail there.
var beforeMergeCommit = func() error { return nil }

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
