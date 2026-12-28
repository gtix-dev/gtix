package store

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/digest"
	"gtix.dev/internal/ticket"
)

// SyncStatus describes the store relative to the last fetched remote state.
type SyncStatus struct {
	Remote        bool // origin exists
	Tracking      bool // origin/<ticket branch> is known locally
	Ahead, Behind int
	Dirty         bool // changes written but not committed
	Pending       int  // of them, the changes the monitor left for s to commit
}

// Status reports ahead/behind against the last fetch, without contacting the remote.
func (s *Store) Status() SyncStatus {
	var st SyncStatus
	if !s.Git {
		return st
	}
	// --no-optional-locks: the monitor polls this while other processes commit, and the
	// optional index refresh of a plain status would take index.lock and make them fail.
	if out, err := git(s.Root, "--no-optional-locks", "status", "--porcelain"); err == nil {
		st.Dirty = strings.TrimSpace(out) != ""
	}
	st.Pending = len(s.Pending())
	st.Remote = hasRemote(s.Root)
	if !st.Remote || !refExists(s.Root, "refs/remotes/"+s.trackRef()) {
		return st
	}
	st.Tracking = true
	if out, err := git(s.Root, "rev-list", "--left-right", "--count", "refs/heads/"+s.branch()+"..."+s.trackRef()); err == nil {
		if f := strings.Fields(out); len(f) == 2 {
			st.Ahead, _ = strconv.Atoi(f[0])
			st.Behind, _ = strconv.Atoi(f[1])
		}
	}
	return st
}

// pushRejected tells a push that lost a race (somebody pushed first: fetch and try again)
// from one that failed for another reason: access, network, a missing repository.
func pushRejected(err error) bool {
	low := strings.ToLower(err.Error())
	// "[remote rejected]" is not among them: that is a hook or a branch rule saying no, which
	// says the same on every try.
	for _, s := range []string{"[rejected]", "non-fast-forward", "fetch first", "stale info"} {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
}

// SyncResult summarizes one sync. It is what `gtix sync --json` prints: pulled and pushed
// count commits, resolved lists the files whose conflicts were resolved automatically,
// renamed the local tickets that got a new id ("old → new"), kept the tickets deleted on one
// side and changed on the other, which sync keeps (nobody's change is lost), and changes what
// came in from the remote, one digest.Change per event (see digest.Ticket), whether or not it
// is for the user.
type SyncResult struct {
	Pulled   int             `json:"pulled"`
	Pushed   int             `json:"pushed"`
	Squashed int             `json:"squashed"` // the changes the commit pushed combines (gtix.squash), 0 when not squashed
	Resolved []string        `json:"resolved"`
	Renamed  []string        `json:"renamed"`
	Kept     []string        `json:"kept"`
	Changes  []digest.Change `json:"changes"`
}

func (r SyncResult) String() string {
	s := fmt.Sprintf("pulled %d, pushed %d commit(s)", r.Pulled, r.Pushed)
	if r.Squashed > 0 && r.Pushed > 0 {
		s = fmt.Sprintf("pulled %d, pushed %d changes in %d commit(s)", r.Pulled, r.Squashed, r.Pushed)
	}
	if len(r.Resolved) > 0 {
		s += "; auto-resolved " + strings.Join(r.Resolved, ", ")
	}
	if len(r.Renamed) > 0 {
		s += "; renamed " + strings.Join(r.Renamed, ", ") + " (the id was taken upstream)"
	}
	if len(r.Kept) > 0 {
		s += "; " + strings.Join(r.Kept, "; ")
	}
	return s
}

// Sync rebases the local ticket branch onto its origin counterpart and pushes it. Conflicts on a
// ticket are resolved to the side with the newer `updated` time; logs are unioned.
func (s *Store) Sync() (SyncResult, error) {
	var res SyncResult
	if !s.Git {
		return res, errors.New("sync needs a git store")
	}
	if !hasRemote(s.Root) {
		return res, fmt.Errorf("no remote %q: add one to the repository to sync", Remote)
	}
	unlock, err := s.lock()
	if err != nil {
		return res, err
	}
	defer unlock()
	if err := s.recover(); err != nil {
		return res, err
	}
	defer s.busy()()
	if err := s.writable(); err != nil {
		return res, err
	}
	if err := s.commit("gtix: pending changes"); err != nil {
		return res, err
	}
	var base, tip string // the remote side of this sync: base..tip
	for attempt := 0; ; attempt++ {
		if remoteBranchExists(s.Root, s.branch()) {
			if _, err := git(s.Root, "fetch", "-q", Remote, s.trackSpec()); err != nil {
				return res, err
			}
			if v := s.formatAt(s.trackRef()); v > FormatVersion { // a newer gtix upgraded origin: do not write over it
				return res, fmt.Errorf("%w (origin has format %d, this gtix knows %d): upgrade gtix to sync here", ErrNewerFormat, v, FormatVersion)
			}
			st := s.Status()
			res.Pulled += st.Behind
			if st.Behind > 0 { // the digest spans from the first divergence to the last fetch
				if base == "" {
					base = revParse(s.Root, "merge-base", "refs/heads/"+s.branch(), s.trackRef())
				}
				tip = revParse(s.Root, "rev-parse", "--verify", "-q", s.trackRef())
			}
			if st.Ahead > 0 {
				if err := s.noteDeleted(); err != nil {
					return res, err
				}
			}
			if st.Behind > 0 && st.Ahead > 0 { // renames on one side that meet work on the other
				if onto := revParse(s.Root, "merge-base", "HEAD", s.trackRef()); onto != "" {
					if done, err := s.mergeRenames(&res, onto); err != nil {
						return res, err
					} else if done {
						st = s.Status()
					}
				}
			}
			// one commit to replay, and to push; never in a GTIX_DIR store, whose branch is its
			// owner's (as recover leaves it alone)
			if st.Ahead > 1 && s.Repo != "" && SquashOn(s.Root) {
				n, err := s.squash()
				if err != nil { // the branch is as it was: its commits go up as they are
					Notify("pushing the commits as they are, not squashed: " + err.Error())
				}
				res.Squashed = n
				st = s.Status()
			}
			if st.Behind > 0 && st.Ahead > 0 {
				if err := s.rebaseSettling(&res); err != nil {
					return res, err
				}
			} else if st.Behind > 0 {
				if err := s.fastForward(); err != nil {
					return res, err
				}
			}
			if err := s.keepDeleted(); err != nil { // the next sync tries again
				return res, fmt.Errorf("nothing pushed, as the last changes of deleted tickets could not be put into the history: %w", err)
			}
		}
		ahead := s.Status().Ahead
		if !s.Status().Tracking {
			// the full name: a branch "tickets" is a directory here too
			out, err := git(s.Root, "rev-list", "--count", "refs/heads/"+s.branch())
			if err != nil {
				return res, err
			}
			ahead, _ = strconv.Atoi(strings.TrimSpace(out))
		}
		if ahead == 0 {
			res.Squashed = 0 // what was squashed was upstream already: nothing went up
			return s.synced(res, base, tip), nil
		}
		_, err := git(s.Root, "push", "-q", "-u", Remote, "refs/heads/"+s.branch()+":refs/heads/"+s.branch())
		if err == nil {
			res.Pushed += ahead
			return s.synced(res, base, tip), nil
		}
		// what was pulled is in the branch now and the next sync will not pull it again: a
		// failed push still says what came in
		if !pushRejected(err) { // not a race with another clone: retrying cannot help
			res.Changes = s.digest(base, tip, coderepo.Actor())
			return res, fmt.Errorf("push to %s: %w", Remote, err)
		}
		if attempt == 2 {
			res.Changes = s.digest(base, tip, coderepo.Actor())
			return res, fmt.Errorf("push kept failing, another clone is pushing concurrently: %w", err)
		}
	}
}

// fastForward moves the branch to origin's. Should it die with git halfway through the files, the
// next change puts them back (the fold marker) rather than commit them.
func (s *Store) fastForward() error {
	head := revParse(s.Root, "rev-parse", "HEAD")
	if err := os.WriteFile(s.foldPath(), []byte(head+" "+head+"\n"), 0o644); err != nil {
		return err
	}
	beforeFastForward()
	_, err := git(s.Root, "merge", "-q", "--ff-only", s.trackRef())
	if err == nil {
		_ = os.Remove(s.foldPath())
		return nil
	}
	perr := s.saveEdits(head)
	if perr == nil {
		perr = s.putBack(head)
	}
	if perr != nil { // the marker stays: the next change tries again
		return fmt.Errorf("%w; and the store could not be put back to %s: %v", err, head, perr)
	}
	_ = os.Remove(s.foldPath())
	return err
}

// beforeFastForward runs before the fast-forward: tests die there.
var beforeFastForward = func() {}

// rebaseSettling rebases; when a local ticket's id was taken upstream meanwhile, it gives the
// local ticket a new id and rebases again.
func (s *Store) rebaseSettling(res *SyncResult) error {
	for range 20 {
		var kept []keptNote // this attempt's: a collision starts the rebase over
		err := s.rebase(res, &kept)
		var c *IDCollision
		if !errors.As(err, &c) {
			if err == nil {
				s.reportKept(res, kept)
			}
			return err
		}
		id, serr := s.settleCollision(c)
		if serr != nil {
			return fmt.Errorf("%w; settling it failed: %v", err, serr)
		}
		if id == "" { // created and deleted here: nothing left to rename
			continue
		}
		res.Renamed = append(res.Renamed, c.ID+" → "+id)
		Notify(fmt.Sprintf("%s (%q) was also created in another clone: the local one is now %s", c.ID, c.Local, id))
	}
	return errors.New("too many id collisions")
}

// keptNote is a ticket deleted on one side and changed on the other, kept by a rebase.
type keptNote struct{ id, note string }

// reportKept says which tickets sync kept against a delete, once each: those no replayed
// local commit deleted afterwards (the commit that kept one did not delete it), not even to
// create it anew. Not seen: a local delete of a ticket upstream changed, whose commit the
// keeping empties and drops, then a local re-creation of the id (gtix restore) in the same
// sync; the ticket is there, the newer of the two versions, and the note says it was kept.
func (s *Store) reportKept(res *SyncResult, kept []keptNote) {
	for _, k := range kept {
		later, err := git(s.Root, "log", "--format=%H", "--no-renames", "--diff-filter=D", s.trackRef()+"..HEAD", "--", "tickets/"+k.id+".md")
		if err == nil && strings.TrimSpace(later) == "" && s.Exists(k.id) && !slices.Contains(res.Kept, k.note) {
			res.Kept = append(res.Kept, k.note)
			Notify(k.note)
		}
	}
}

// rebase replays the local commits onto upstream, resolving ticket conflicts; kept gathers
// the tickets kept against a delete. Any stop it cannot explain (a failed commit: signing, a
// lock) aborts the rebase, so a local commit is never dropped: only a replayed commit that
// became empty is skipped.
func (s *Store) rebase(res *SyncResult, kept *[]keptNote) error {
	// reapply: git otherwise drops a local commit whose change origin had once, also when it was
	// taken back there (a ticket deleted in both clones, then restored in the other). Renames are gtix's
	// to find (mergeRenames): git would take a deleted ticket and a new one like it for one
	_, err := git(s.Root, "-c", "rebase.backend=merge", "rebase", "-q", "--reapply-cherry-picks", "-X", "find-renames=100%", s.trackRef())
	abort := func(err error) error {
		_, _ = git(s.Root, "rebase", "--abort")
		return fmt.Errorf("rebase failed and was aborted, nothing was lost: %w", err)
	}
	for step := 0; err != nil; step++ {
		if step > 1000 || !s.rebasing() {
			return abort(err)
		}
		out, lerr := git(s.Root, "diff", "--name-only", "-z", "--diff-filter=U")
		if lerr != nil {
			return abort(lerr)
		}
		files := strings.FieldsFunc(out, func(r rune) bool { return r == 0 })
		if len(files) == 0 {
			if _, derr := git(s.Root, "diff", "--cached", "--quiet", "HEAD"); derr != nil {
				return abort(err) // changes are staged, so the commit itself failed
			}
			// the replayed commit became empty after taking upstream: drop it. A failed skip
			// that stopped on the next conflict goes round again; any other failure aborts.
			if _, err = git(s.Root, "rebase", "--skip"); err != nil {
				if out, _ := git(s.Root, "diff", "--name-only", "--diff-filter=U"); strings.TrimSpace(out) == "" {
					return abort(err)
				}
			}
			continue
		}
		for _, f := range files {
			deleted, rerr := s.resolve(f)
			if rerr != nil {
				_, _ = git(s.Root, "rebase", "--abort")
				return fmt.Errorf("resolving %s: %w", ticket.Clean(f, false), rerr)
			}
			if deleted != "" && s.sameTicketDeleted(f, deleted) {
				id := ticket.Clean(strings.TrimSuffix(strings.TrimSuffix(filepath.Base(f), ".md"), ".jsonl"), false)
				note := id + " was deleted in another clone but changed here: kept"
				if deleted == deletedHere {
					note = id + " was deleted here but changed in another clone: kept"
				}
				*kept = append(*kept, keptNote{id, note})
			}
			if name := ticket.Clean(filepath.Base(f), false); !slices.Contains(res.Resolved, name) { // once per sync
				res.Resolved = append(res.Resolved, name)
			}
		}
		_, err = git(s.Root, "rebase", "--continue")
	}
	return nil
}

// keepsClaim reports whether the upstream ticket holds a claim that the local side would take
// over with a competing claim: both are in progress or in review, by different people or by
// different starts (two agents under one name; every start draws a new claim token). A
// pushed claim is never overwritten by a later sync, so the clone that syncs second loses the
// race and `claim` notices it. A local release or hand-over (stop, reassignment to nobody)
// is not a competing claim and follows the newer-update rule.
func keepsClaim(upstream, local *ticket.Ticket) bool {
	active := func(t *ticket.Ticket) bool {
		return (t.Status == ticket.InProgress || t.Status == ticket.InReview) && t.Assignee != ""
	}
	return active(upstream) && active(local) && (local.Assignee != upstream.Assignee || local.Claim != upstream.Claim)
}

// NewClaim returns a token that tells one start of a ticket from any other.
func NewClaim() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ErrIDCollision means two clones created different tickets with the same id.
var ErrIDCollision = errors.New("ticket id collision")

// Which side of a sync deleted a ticket the other changed.
const (
	deletedHere  = "here"  // the local commit being replayed
	deletedThere = "there" // upstream
)

// resolve settles a conflicted file. During a rebase stage 2 is the upstream side and stage
// 3 the local commit being replayed. Logs are unioned. For a ticket, an upstream claim by
// someone else wins; otherwise the newer "updated" wins, upstream on a tie. A ticket deleted
// on one side and changed on the other is kept, file and log, and deleted says which side
// deleted it.
func (s *Store) resolve(file string) (deleted string, err error) {
	ours, okOurs := stage(s.Root, 2, file)
	theirs, okTheirs := stage(s.Root, 3, file)
	if strings.HasPrefix(file, "tickets/") && okOurs != okTheirs {
		if okOurs { // the local commit deleted it: upstream's other file
			deleted, err = deletedHere, s.keepCompanion(file, "HEAD")
		} else {
			deleted, err = deletedThere, s.keepCompanion(file, "REBASE_HEAD")
		}
		if err != nil {
			return "", err
		}
	}
	if !okOurs && !okTheirs { // renamed to two names, says git: the names have the files
		_, err := git(s.Root, "--literal-pathspecs", "rm", "-q", "-f", "--ignore-unmatch", "--", file)
		return "", err
	}
	var merged []byte
	switch {
	case !strings.HasPrefix(file, "tickets/"): // the branch's own files: upstream wins
		merged = ours
		if !okOurs {
			merged = theirs
		} else if file == FormatFile && okTheirs {
			merged = newerFormat(ours, theirs)
		}
	case strings.HasSuffix(file, ".jsonl"):
		merged = unionLines(ours, theirs)
	case !okOurs || !okTheirs: // deleted on one side: keep the surviving ticket
		merged = ours
		if !okOurs {
			merged = theirs
		}
	case strings.HasSuffix(file, ".md"):
		a, errA := ticket.Parse(ours)
		b, errB := ticket.Parse(theirs)
		switch {
		case errA != nil && errB != nil:
			return "", fmt.Errorf("neither side parses: %v / %v", errA, errB)
		case errA == nil && errB == nil && (!a.Created.Equal(b.Created) && !sameTicket(a, b) || a.Created.Equal(b.Created) && s.twoOfAnImport(a.ID)):
			return "", &IDCollision{ID: a.ID, Upstream: a.Title, Local: b.Title}
		case errA != nil:
			merged = theirs
		case errB != nil, keepsClaim(a, b), !b.Updated.After(a.Updated):
			merged = ours
		default:
			merged = theirs
		}
		if errA == nil && errB == nil && a.Origin != b.Origin && (a.Origin == "" || b.Origin == "") { // one side renamed it, and back
			t := a
			if bytes.Equal(merged, theirs) {
				t = b
			}
			t.Origin = a.Origin + b.Origin
			if merged, err = rendered(t); err != nil {
				return "", err
			}
		}
	default:
		return "", errors.New("not a ticket file")
	}
	if err := writeNew(filepath.Join(s.Root, file), merged); err != nil {
		return "", err
	}
	_, err = git(s.Root, "--literal-pathspecs", "add", "-f", "--", file)
	return deleted, err
}

// twoOfAnImport tells that the ticket with this id upstream and the one in the commit being
// replayed, which have one creation time, are two tickets nonetheless.
func (s *Store) twoOfAnImport(id string) bool {
	up, err1 := s.traitsAt("HEAD", []string{id})
	here, err2 := s.traitsAt("REBASE_HEAD", []string{id})
	return err1 == nil && err2 == nil && len(up) == 1 && len(here) == 1 && !up[0].Created.IsZero() && !here[0].Created.IsZero() && !up[0].same(here[0])
}

// sameTicketDeleted tells a ticket deleted here, while upstream changed it, from a file git
// paired with a local one moved away (an id collision settled by renaming the local ticket):
// the local commit's parent had the ticket. A deletion upstream is taken as such.
func (s *Store) sameTicketDeleted(file, deleted string) bool {
	if deleted != deletedHere {
		return true
	}
	md := strings.TrimSuffix(strings.TrimSuffix(file, ".jsonl"), ".md") + ".md"
	_, err := git(s.Root, "cat-file", "-e", "REBASE_HEAD^:"+md)
	return err == nil
}

// keepCompanion brings back the other file of a kept ticket (its log for the ticket file,
// the ticket file for its log) from rev, the side that kept it, when the delete removed it
// without a conflict: a change to the log alone keeps the ticket too.
func (s *Store) keepCompanion(file, rev string) error {
	other := strings.TrimSuffix(file, ".md") + ".jsonl"
	if strings.HasSuffix(file, ".jsonl") {
		other = strings.TrimSuffix(file, ".jsonl") + ".md"
	}
	if _, err := os.Lstat(filepath.Join(s.Root, other)); err == nil {
		return nil // there, or conflicted itself: resolved on its own
	}
	if _, err := git(s.Root, "cat-file", "-e", rev+":"+other); err != nil {
		return nil // that side has none either
	}
	_, err := git(s.Root, "checkout", rev, "--", other)
	return err
}

// sameTicket tells a ticket created twice from the same source (one import in two clones)
// from two different tickets that got the same id: the same title and description.
func sameTicket(a, b *ticket.Ticket) bool {
	return a.Title == b.Title && a.Description == b.Description && a.Type == b.Type
}

// rebasing reports whether a rebase is stopped in the store worktree, by either backend.
func (s *Store) rebasing() bool {
	for _, dir := range []string{"rebase-merge", "rebase-apply"} {
		out, err := git(s.Root, "rev-parse", "--git-path", dir)
		if err != nil {
			continue
		}
		p := strings.TrimSpace(out)
		if !filepath.IsAbs(p) {
			p = filepath.Join(s.Root, p)
		}
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func stage(dir string, n int, file string) ([]byte, bool) {
	out, err := git(dir, "show", fmt.Sprintf(":%d:%s", n, file))
	return []byte(out), err == nil
}

// unionLines keeps every distinct line of both sides, in time order of the JSON entries.
func unionLines(a, b []byte) []byte {
	seen := map[string]bool{}
	var lines []string
	for l := range strings.SplitSeq(string(a)+"\n"+string(b), "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		if k := logKey(l); !seen[k] { // a line a rename wrote anew is the same line
			seen[k] = true
			lines = append(lines, l)
		}
	}
	entries, _ := parseLog([]byte(strings.Join(lines, "\n")))
	if len(entries) != len(lines) { // unparsable lines: keep raw order rather than lose them
		return []byte(strings.Join(lines, "\n") + "\n")
	}
	var buf bytes.Buffer
	for _, l := range sortLinesByEntries(lines) {
		buf.WriteString(l + "\n")
	}
	return buf.Bytes()
}

func sortLinesByEntries(lines []string) []string {
	type pair struct {
		line string
		e    ticket.Entry
	}
	ps := make([]pair, len(lines))
	for i, l := range lines {
		e, _ := parseLog([]byte(l))
		ps[i] = pair{l, e[0]}
	}
	slices.SortStableFunc(ps, func(x, y pair) int { return x.e.TS.Compare(y.e.TS) })
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.line
	}
	return out
}

// SquashOn says git config gtix.squash, as git reads it in dir (the store's, so its own
// config and the global one count), has sync push the local commits not on origin yet as one
// (the default); false pushes each change's commit. A value git cannot read as a boolean leaves
// it on.
func SquashOn(dir string) bool {
	out, err := git(dir, "config", "--type=bool", "--get", "gtix.squash")
	return err != nil || strings.TrimSpace(out) != "false"
}

// squash makes the commits not on origin yet one, its message every change they made (a
// batch's lines rather than its "gtix: N changes"), and returns how many that is. The changes
// stay as they were; should the commit fail, so does the branch.
func (s *Store) squash() (int, error) {
	onto := revParse(s.Root, "merge-base", "HEAD", s.trackRef())
	head := revParse(s.Root, "rev-parse", "--verify", "-q", "HEAD")
	if onto == "" || head == "" {
		return 0, errors.New("no common commit with " + s.trackRef())
	}
	if merges, _ := git(s.Root, "rev-list", "--merges", onto+"..HEAD"); strings.TrimSpace(merges) != "" {
		return 0, errors.New("a merge among the commits") // squashing would drop its other parent
	}
	lines, err := s.messages(onto)
	if err != nil {
		return 0, err
	}
	if len(lines) < 2 {
		return 0, nil
	}
	// should gtix die between the reset and the commit, the next change puts the branch and
	// the files back (recover, by the fold marker); failing that, the lines wait in the
	// pending file, so the next commit takes the changes up with every line in its message
	if err := os.WriteFile(s.foldPath(), []byte(head+" "+onto+"\n"), 0o644); err != nil {
		return 0, err
	}
	stuck := false // not put back: the marker stays, and the next change tries again
	defer func() {
		if !stuck {
			_ = os.Remove(s.foldPath())
		}
	}()
	for _, l := range lines {
		if err := s.addPending(l); err != nil {
			_ = os.Remove(s.pendingPath())
			return 0, err
		}
	}
	if _, err := git(s.Root, "reset", "-q", "--soft", onto); err != nil {
		_ = os.Remove(s.pendingPath())
		return 0, err
	}
	afterSquashReset()
	if _, err := git(s.Root, "diff", "--cached", "--quiet", onto); err == nil {
		_ = os.Remove(s.pendingPath()) // tickets created and deleted again: nothing is left to push
		return 0, nil
	}
	if _, err := git(s.Root, "commit", "-q", "-m", batchMessage(lines)); err != nil {
		_, rerr := git(s.Root, "reset", "-q", "--soft", head)
		if rerr != nil { // the lines stay pending, should the marker not do
			stuck = true
			return 0, fmt.Errorf("%w; and the branch could not be put back to %s: %v", err, head, rerr)
		}
		_ = os.Remove(s.pendingPath())
		if h := signingHintFor(s.Root, err); h != "" {
			return 0, fmt.Errorf("%w (%s)", err, h)
		}
		return 0, err
	}
	_ = os.Remove(s.pendingPath())
	return len(lines), nil
}

// messages is every change the commits onto..HEAD made, a line each (a batch's lines rather than
// its "gtix: N changes"), oldest first.
func (s *Store) messages(onto string) ([]string, error) {
	out, err := git(s.Root, "log", "--reverse", "--format=%B%x00", onto+"..HEAD")
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, m := range strings.Split(out, "\x00") {
		for l := range strings.SplitSeq(strings.TrimSpace(m), "\n") {
			if l = strings.TrimSpace(l); l != "" && !batchSubject.MatchString(l) && l != keptSubject && !strings.HasPrefix(l, deletedSubject) {
				lines = append(lines, l)
			}
		}
	}
	return lines, nil
}

// batchMessage is the message of a commit of these changes.
func batchMessage(lines []string) string {
	if len(lines) == 1 {
		return lines[0]
	}
	return fmt.Sprintf("gtix: %d changes\n\n%s", len(lines), strings.Join(lines, "\n"))
}

// putBack resets the store to commit head, files written since included: the ticket files
// and the short ids switch a merge or ShortenIDs may have made (they start from a committed
// store, so nothing else is lost).
func (s *Store) putBack(head string) error {
	if _, err := git(s.Root, "reset", "-q", "--hard", head); err != nil {
		return err
	}
	_, err := git(s.Root, "clean", "-qfx", "--", ":(glob)tickets/*.md", ":(glob)tickets/*.jsonl", IDsFile, FormatFile)
	return err
}

// foldFile holds, while squash, mergeRenames, fastForward or ShortenIDs runs, the commit it started from and the one
// HEAD is at until it commits: recover puts the first back when HEAD is at either (it died
// before its commit), and leaves a commit it made.
const foldFile = "gtix-fold"

func (s *Store) foldPath() string { return filepath.Join(s.adminDir(), foldFile) }

// afterSquashReset runs between squash's reset and its commit: tests die there.
var afterSquashReset = func() {}

// batchSubject is the subject line of a commit of several changes.
var batchSubject = regexp.MustCompile(`^gtix: [0-9]+ changes$`)
