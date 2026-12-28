package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// delete refuses tickets others refer to or that are being worked on, deleting nothing;
// --force deletes them in one commit that names them and the reason, removes the references
// and logs it on the tickets that had them; the history keeps the deleted files.
func TestDeleteTickets(t *testing.T) {
	dir := repoWithStore(t)
	t.Setenv("GTIX_ACTOR", "ann")
	id := func(out, _ string) string { return strings.TrimSpace(out) }
	epic := id(gtix(t, dir, "create", "epic", "-t", "epic"))
	child := id(gtix(t, dir, "create", "child", "--parent", epic))
	waiter := id(gtix(t, dir, "create", "waits"))
	done := id(gtix(t, dir, "create", "done"))
	busy := id(gtix(t, dir, "create", "busy"))
	gtix(t, dir, "dep", "add", waiter, done)
	gtix(t, dir, "close", done, "-r", "finished")
	gtix(t, dir, "start", busy)
	tickets := filepath.Join(dir, ".git", "gtix", "tickets")
	commits := func() int {
		out, err := exec.Command("git", "-C", filepath.Join(dir, ".git", "gtix"), "rev-list", "--count", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, c := range strings.TrimSpace(string(out)) {
			n = n*10 + int(c-'0')
		}
		return n
	}
	exists := func(id string) bool { _, err := os.Stat(filepath.Join(tickets, id+".md")); return err == nil }

	if _, _, err := gtixErr(t, dir, "delete", done); err == nil || !strings.Contains(err.Error(), "needs a reason") {
		t.Fatalf("without a reason: %v", err)
	}
	before := commits()
	_, _, err := gtixErr(t, dir, "delete", epic, done, busy, "-r", "tidy")
	if err == nil {
		t.Fatal("deleted tickets others refer to")
	}
	for _, want := range []string{"nothing was deleted", child + " has " + epic + " as its parent", waiter + " waits on " + done, busy + " is in progress"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q: %v", want, err)
		}
	}
	if !exists(epic) || !exists(done) || !exists(busy) || commits() != before {
		t.Fatal("a refusal changed something")
	}

	// an epic deleted with its child: no reference is left, so no --force needed
	out, _ := gtix(t, dir, "delete", epic, child, "-r", "split up")
	if exists(epic) || exists(child) || !strings.Contains(out, "deleted "+epic) || commits() != before+1 {
		t.Fatalf("delete: %q, epic there %v, child there %v", out, exists(epic), exists(child))
	}
	if _, err := os.Stat(filepath.Join(tickets, child+".jsonl")); err == nil {
		t.Fatal("the log of a deleted ticket is left")
	}

	out, _ = gtix(t, dir, "delete", done, "-r", "done with", "--force")
	if !strings.Contains(out, waiter+": removed dependency "+done) || exists(done) || commits() != before+2 {
		t.Fatalf("delete --force: %q", out)
	}
	show, _ := gtix(t, dir, "show", waiter)
	if strings.Contains(show, done+" [") || !strings.Contains(show, "dependency "+done+" deleted: done with") {
		t.Fatalf("the waiting ticket after the delete:\n%s", show)
	}
	if out, _, err := gtixErr(t, dir, "check"); err != nil || !strings.Contains(out, "no issues") {
		t.Fatalf("check after delete: %v %q", err, out)
	}
	msg, _ := exec.Command("git", "-C", filepath.Join(dir, ".git", "gtix"), "log", "-1", "--format=%s").Output()
	if got := strings.TrimSpace(string(msg)); got != "gtix: delete "+done+" by ann: done with" {
		t.Fatalf("commit message %q", got)
	}
	old, err := exec.Command("git", "-C", filepath.Join(dir, ".git", "gtix"), "show", "HEAD~1:tickets/"+done+".md").Output()
	if err != nil || !strings.Contains(string(old), "title: done") {
		t.Fatalf("the history lost the deleted ticket: %v %q", err, old)
	}
}

// A ticket file that cannot be read may refer to the tickets, or be one being worked on:
// delete refuses unless --force, and then says it was not checked. A dependency listed twice
// is logged once.
func TestDeleteWithAnUnreadableFileAndATwiceListedDependency(t *testing.T) {
	dir := repoWithStore(t)
	id := func(out, _ string) string { return strings.TrimSpace(out) }
	old := id(gtix(t, dir, "create", "old"))
	waiter := id(gtix(t, dir, "create", "waits"))
	gtix(t, dir, "dep", "add", waiter, old)
	tickets := filepath.Join(dir, ".git", "gtix", "tickets")
	path := filepath.Join(tickets, waiter+".md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	twice := strings.Replace(string(data), "deps:\n    - "+old+"\n", "deps:\n    - "+old+"\n    - "+old+"\n", 1)
	if twice == string(data) {
		t.Fatalf("no deps list to double:\n%s", data)
	}
	if err := os.WriteFile(path, []byte(twice), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tickets, "gt-broken.md"), []byte("not a ticket\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err = gtixErr(t, dir, "delete", old, "-r", "obsolete")
	if err == nil || !strings.Contains(err.Error(), "gt-broken cannot be read: whether it refers to them is unknown") {
		t.Fatalf("with an unreadable ticket file: %v", err)
	}
	out, _ := gtix(t, dir, "delete", old, "-r", "obsolete", "--force")
	if !strings.Contains(out, "gt-broken: cannot be read, not checked for references") {
		t.Fatalf("--force with an unreadable ticket file: %q", out)
	}
	show, _ := gtix(t, dir, "show", waiter)
	if n := strings.Count(show, "dependency "+old+" deleted"); n != 1 {
		t.Fatalf("the deletion logged %d times:\n%s", n, show)
	}
	if _, _, err := gtixErr(t, dir, "delete", "gt-broken", "-r", "junk"); err == nil || !strings.Contains(err.Error(), "whether it is being worked on is unknown") {
		t.Fatalf("an unreadable ticket to delete: %v", err)
	}
	gtix(t, dir, "delete", "gt-broken", "-r", "junk", "--force")
	if _, err := os.Stat(filepath.Join(tickets, "gt-broken.md")); err == nil {
		t.Fatal("the unreadable ticket is still there")
	}
}

// restore brings a deleted ticket and its log back as they were, logging that it was
// restored; show on a deleted id says who deleted it and points to restore. A renamed id was
// not deleted; an id that exists, or never did, cannot be restored.
func TestRestoreADeletedTicket(t *testing.T) {
	dir := repoWithStore(t)
	t.Setenv("GTIX_ACTOR", "ann")
	id := func(out, _ string) string { return strings.TrimSpace(out) }
	epic := id(gtix(t, dir, "create", "epic", "-t", "epic"))
	child := id(gtix(t, dir, "create", "child", "--parent", epic))
	gtix(t, dir, "log", child, "found the cause")
	tickets := filepath.Join(dir, ".git", "gtix", "tickets")
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(tickets, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	md, log := read(child+".md"), read(child+".jsonl")
	gtix(t, dir, "delete", epic, child, "-r", "not needed")

	_, _, err := gtixErr(t, dir, "show", child)
	if err == nil || !strings.Contains(err.Error(), "was deleted by tester on") || !strings.Contains(err.Error(), "gtix restore "+child) {
		t.Fatalf("show of a deleted ticket: %v", err)
	}
	out, errOut, err := gtixErr(t, dir, "restore", child, "-r", "needed after all")
	if err != nil || !strings.Contains(out, child) || !strings.Contains(errOut, child+" refers to "+epic+", which is gone") {
		t.Fatalf("restore: %v %q %q", err, out, errOut)
	}
	if read(child+".md") != md || !strings.HasPrefix(read(child+".jsonl"), log) {
		t.Fatal("the ticket or its log is not as it was")
	}
	show, _ := gtix(t, dir, "show", child)
	if !strings.Contains(show, "found the cause") || !strings.Contains(show, "restored: deleted in ") || !strings.Contains(show, "needed after") {
		t.Fatalf("show after restore:\n%s", show)
	}
	msg, _ := exec.Command("git", "-C", filepath.Join(dir, ".git", "gtix"), "log", "-1", "--format=%s").Output()
	if got := strings.TrimSpace(string(msg)); got != "gtix: restore "+child+" by ann" {
		t.Fatalf("commit message %q", got)
	}
	if _, _, err := gtixErr(t, dir, "restore", child); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Fatalf("restoring a ticket that exists: %v", err)
	}
	if _, _, err := gtixErr(t, dir, "restore", "gt-0000000000"); err == nil || !strings.Contains(err.Error(), "never deleted") {
		t.Fatalf("restoring a ticket that never existed: %v", err)
	}
	gtix(t, dir, "rename", child, "gt-moved") // deleted, restored, then renamed: the rename is what it is now
	if out, _, err := gtixErr(t, dir, "show", child); err != nil || !strings.Contains(out, "gt-moved") {
		t.Fatalf("show of a renamed id: %v\n%s", err, out)
	}
}

// A delete not committed yet (the monitor defers its commits) is a deletion too: show says
// so and restore brings back the ticket as committed, even when an earlier delete of the
// same id is in the history. A unique part of a deleted id will do.
func TestRestoreAPendingDeleteAndAPartialID(t *testing.T) {
	dir := repoWithStore(t)
	id := func(out, _ string) string { return strings.TrimSpace(out) }
	x := id(gtix(t, dir, "create", "x"))
	gtix(t, dir, "delete", x, "-r", "first")
	gtix(t, dir, "restore", x[:len(x)-2])
	gtix(t, dir, "log", x, "after the first restore")
	t.Setenv("GTIX_DEFER_COMMIT", "1")
	gtix(t, dir, "delete", x, "-r", "second")
	if _, _, err := gtixErr(t, dir, "show", x[:7]); err == nil || !strings.Contains(err.Error(), "deleted here, not committed yet") {
		t.Fatalf("show of a pending delete: %v", err)
	}
	gtix(t, dir, "restore", x)
	show, _ := gtix(t, dir, "show", x)
	if !strings.Contains(show, "after the first restore") || !strings.Contains(show, "restored: deleted here before it was committed") {
		t.Fatalf("restored from an older version:\n%s", show)
	}
}

// Live and deleted ids are one namespace: a part matching a live ticket is never taken for a
// deleted one. A rename not committed yet is no deletion.
func TestRestoreNamesAndPendingRenames(t *testing.T) {
	dir := repoWithStore(t)
	id := func(out, _ string) string { return strings.TrimSpace(out) }
	gtix(t, dir, "rename", id(gtix(t, dir, "create", "live")), "aa-live")
	gtix(t, dir, "rename", id(gtix(t, dir, "create", "dead")), "aa-dead")
	gtix(t, dir, "delete", "aa-dead", "-r", "gone")
	if _, _, err := gtixErr(t, dir, "restore", "aa"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("restore of a part matching a live and a deleted ticket: %v", err)
	}
	if _, _, err := gtixErr(t, dir, "restore", "aa-li"); err == nil || !strings.Contains(err.Error(), "aa-live exists") {
		t.Fatalf("restore of a part matching a live ticket: %v", err)
	}
	gtix(t, dir, "rename", id(gtix(t, dir, "create", "short")), "bb")
	gtix(t, dir, "rename", id(gtix(t, dir, "create", "longer")), "bb-live")
	gtix(t, dir, "delete", "bb", "-r", "gone")
	if _, _, err := gtixErr(t, dir, "restore", "bb"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("restore of a deleted id that a live one starts with: %v", err)
	}
	gtix(t, dir, "restore", "bb", "--force") // the exact id
	gtix(t, dir, "delete", "bb", "-r", "again")
	gtix(t, dir, "rename", "bb-live", "cc-live") // bb alone again
	gtix(t, dir, "restore", "aa-d")
	t.Setenv("GTIX_DEFER_COMMIT", "1")
	gtix(t, dir, "rename", "aa-live", "aa-new")
	if out, stderr, err := gtixErr(t, dir, "show", "aa-live"); err != nil || !strings.Contains(out, "aa-new") || !strings.Contains(stderr, "aa-live was renamed to aa-new") {
		t.Fatalf("show of an id renamed, not committed: %v\n%s%s", err, out, stderr)
	}
	if _, _, err := gtixErr(t, dir, "restore", "aa-live"); err == nil || !strings.Contains(err.Error(), "--force restores") {
		t.Fatalf("restore of an id renamed, not committed: %v", err)
	}
	gtix(t, dir, "restore", "bb") // deleted in a commit, restored and renamed before the next
	gtix(t, dir, "rename", "bb", "zz-new")
	if _, _, err := gtixErr(t, dir, "restore", "bb"); err == nil {
		t.Fatal("restore of an id deleted earlier, renamed since, made a copy")
	}
}

// A rename after a deletion is seen whatever was committed when: onto an id freed by a
// pending delete, and a committed rename of a ticket restored under deferral.
func TestRestoreSeesRenamesAfterTheDelete(t *testing.T) {
	dir := repoWithStore(t)
	id := func(out, _ string) string { return strings.TrimSpace(out) }
	a, b := id(gtix(t, dir, "create", "a")), id(gtix(t, dir, "create", "b"))
	t.Setenv("GTIX_DEFER_COMMIT", "1")
	gtix(t, dir, "delete", a, "-r", "x")
	gtix(t, dir, "rename", b, a) // a.jsonl is tracked: no untracked file says so
	if _, _, err := gtixErr(t, dir, "restore", b); err == nil {
		t.Fatal("restore of an id renamed onto a deleted one made a copy")
	}
	t.Setenv("GTIX_DEFER_COMMIT", "")
	c := id(gtix(t, dir, "create", "c")) // commits what was pending too
	gtix(t, dir, "delete", c, "-r", "x")
	t.Setenv("GTIX_DEFER_COMMIT", "1")
	gtix(t, dir, "restore", c)
	t.Setenv("GTIX_DEFER_COMMIT", "")
	gtix(t, dir, "rename", c, "zz-c") // committed with the restore: c is in no commit now
	if _, _, err := gtixErr(t, dir, "restore", c); err == nil {
		t.Fatal("restore of an id restored, then renamed, made a copy")
	}
}

// An id renamed away, reused and deleted later: show names both, restore brings the deleted one
// back under a new id, as the id means the renamed one too, or with --force under its own.
func TestRestoreAReusedID(t *testing.T) {
	dir := repoWithStore(t)
	id := func(out, _ string) string { return strings.TrimSpace(out) }
	gtix(t, dir, "rename", id(gtix(t, dir, "create", "first")), "xx-1")
	gtix(t, dir, "rename", "xx-1", "yy-1")
	gtix(t, dir, "rename", id(gtix(t, dir, "create", "second")), "xx-1")
	gtix(t, dir, "delete", "xx-1", "-r", "done")
	if _, _, err := gtixErr(t, dir, "show", "xx-1"); err == nil || !strings.Contains(err.Error(), "renamed to yy-1") {
		t.Fatalf("show: %v", err)
	}
	gtix(t, dir, "restore", "xx-1", "--force")
	if show, _ := gtix(t, dir, "show", "xx-1"); !strings.Contains(show, "second") {
		t.Fatalf("restored the wrong ticket:\n%s", show)
	}
	gtix(t, dir, "delete", "xx-1", "-r", "again")
	out, _ := gtix(t, dir, "restore", "xx-1")
	as := strings.Fields(out)[1]
	if as == "xx-1" || !strings.Contains(out, "second") {
		t.Fatalf("restore without --force: %s", out)
	}
	if _, _, err := gtixErr(t, dir, "show", "xx-1"); err == nil || !strings.Contains(err.Error(), "yy-1") || !strings.Contains(err.Error(), as) {
		t.Fatalf("show of an id two live tickets had: %v", err)
	}
}

// delete --closed-before selects the closed tickets of the scope closed longer ago than the
// age, -l narrows it, --dry-run changes nothing; the commit counts them and names them in
// its body; a ticket that waits on one refuses as with ids.
func TestDeleteClosedBefore(t *testing.T) {
	dir := repoWithStore(t)
	t.Setenv("GTIX_ACTOR", "ann")
	id := func(out, _ string) string { return strings.TrimSpace(out) }
	mk := func(title, scope string, closed bool, labels ...string) string {
		args := []string{"create", title}
		for _, l := range labels {
			args = append(args, "-l", l)
		}
		x := id(gtix(t, dir, args...))
		gtix(t, dir, "update", x, "--set-scope", scope)
		if closed {
			gtix(t, dir, "close", x, "-r", "done")
		}
		return x
	}
	old1, old2, fresh, open1, other := mk("old one", "f1", true, "x"), mk("old two", "f1", true), mk("fresh", "f1", true), mk("open", "f1", false), mk("old other", "f2", true)
	t.Chdir(dir)
	s, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Mutate("age", func() error { // closed 100 days ago
		for _, x := range []string{old1, old2, other, open1} {
			tk, err := s.Get(x)
			if err != nil {
				return err
			}
			tk.Updated = time.Now().UTC().Add(-100 * 24 * time.Hour) // the open one too: only closed ones go
			if tk.Status == ticket.Closed {
				tk.ClosedAt = tk.Updated
			}
			if err := s.Put(tk); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	commits := func() string {
		out, _ := exec.Command("git", "-C", filepath.Join(dir, ".git", "gtix"), "rev-list", "--count", "HEAD").Output()
		return string(out)
	}
	exists := func(x string) bool {
		_, err := os.Stat(filepath.Join(dir, ".git", "gtix", "tickets", x+".md"))
		return err == nil
	}
	for _, bad := range [][]string{
		{"delete", old1, "--closed-before", "90d", "-r", "x"},
		{"delete", old1, "-l", "x", "-r", "x"},
		{"delete", "--closed-before", "soon", "-r", "x"},
		{"delete", "--closed-before", "90d"},
		{"delete", "--closed-before", "90d", "-l", "", "--dry-run"},
		{"delete", "--closed-before", "90d", "-l", ",", "--dry-run"},
		{"delete", "--closed-before", "90d", "-l", "x", "-l", "", "--dry-run"},
		{"delete", "--closed-before", "90d", "-l", "a b", "--dry-run"},
		{"delete", "--closed-before", "200000d", "--dry-run"},
		{"delete"},
	} {
		if _, _, err := gtixErr(t, dir, bad...); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
	before := commits()
	out, _ := gtix(t, dir, "delete", "--closed-before", "90d", "--dry-run", "--scope", "f1")
	if !strings.Contains(out, "would delete "+old1) || !strings.Contains(out, "would delete "+old2) || strings.Contains(out, fresh) || strings.Contains(out, other) ||
		!strings.Contains(out, "dry run: 2 ticket(s)") || commits() != before || !exists(old1) {
		t.Fatalf("dry run:\n%s", out)
	}
	gtix(t, dir, "delete", "--closed-before", "90d", "-l", "x", "--scope", "f1", "-r", "cleanup")
	if exists(old1) || !exists(old2) {
		t.Fatal("-l x must delete old1 only")
	}
	msg, _ := exec.Command("git", "-C", filepath.Join(dir, ".git", "gtix"), "log", "-1", "--format=%B").Output()
	if !strings.Contains(string(msg), "delete 1 ticket(s) closed before") || !strings.Contains(string(msg), "labeled x") || !strings.Contains(string(msg), "\n\n"+old1) {
		t.Fatalf("commit message:\n%s", msg)
	}
	waiter := mk("waits", "f2", false)
	gtix(t, dir, "dep", "add", waiter, other)
	if _, _, err := gtixErr(t, dir, "delete", "--closed-before", "90d", "-A", "--dry-run"); err == nil || !strings.Contains(err.Error(), waiter+" waits on "+other) {
		t.Fatalf("a dry run with a ticket waiting on one: %v", err)
	}
	gtix(t, dir, "delete", "--closed-before", "90d", "-A", "--force", "-r", "cleanup")
	if exists(old2) || exists(other) || !exists(fresh) || !exists(open1) {
		t.Fatal("-A --force: the old closed ones of every scope go, the rest stays")
	}
	if out, _ := gtix(t, dir, "delete", "--closed-before", "90d", "-A", "-r", "again"); !strings.Contains(out, "nothing to delete") {
		t.Fatalf("nothing left: %s", out)
	}
	gtix(t, dir, "restore", old1)
	if !exists(old1) {
		t.Fatal("a ticket deleted in bulk was not restored")
	}
}

// A bulk delete's commit message names as many ids as fit, then counts the rest; a closed
// ticket whose close time is not known is skipped, not taken as old.
func TestDeleteClosedBeforeNamesAndSkips(t *testing.T) {
	dir := repoWithStore(t)
	t.Chdir(dir)
	s, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-100 * 24 * time.Hour)
	if err := s.Mutate("tickets", func() error {
		for _, id := range []string{"gt-a1", "gt-a2", "gt-a3"} {
			if err := s.Put(&ticket.Ticket{ID: id, Title: id, Status: ticket.Closed, Type: "task", Priority: 2, Created: old, Updated: old, ClosedAt: old}); err != nil {
				return err
			}
		}
		return s.Put(&ticket.Ticket{ID: "gt-unknown", Title: "no time", Status: ticket.Closed, Type: "task", Priority: 2})
	}); err != nil {
		t.Fatal(err)
	}
	maxNamed = 2
	t.Cleanup(func() { maxNamed = 2000 })
	if _, stderr := gtix(t, dir, "delete", "--closed-before", "90d", "-A", "-r", "cleanup"); !strings.Contains(stderr, "skipped gt-unknown") {
		t.Fatalf("stderr: %s", stderr)
	}
	msg, _ := exec.Command("git", "-C", filepath.Join(dir, ".git", "gtix"), "log", "-1", "--format=%B").Output()
	if !strings.Contains(string(msg), "delete 3 ticket(s)") || !strings.Contains(string(msg), "gt-a1\ngt-a2\nand 1 more") {
		t.Fatalf("commit message:\n%s", msg)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "gtix", "tickets", "gt-unknown.md")); err != nil {
		t.Fatal("the ticket without a close time was deleted")
	}
}

// A closed ticket's close time: closed_at, else its last close in the log, else its update.
func TestClosedAt(t *testing.T) {
	at := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	tk := &ticket.Ticket{Status: ticket.Closed, Updated: at(9)}
	log := []ticket.Entry{{TS: at(2), To: ticket.Closed}, {TS: at(3), To: ticket.Open}, {TS: at(4), To: ticket.Closed}, {TS: at(5), Msg: "note"}}
	if got := closedAt(tk, log); !got.Equal(at(4)) {
		t.Fatal(got)
	}
	if got := closedAt(tk, nil); !got.Equal(at(9)) {
		t.Fatal(got)
	}
	tk.ClosedAt = at(1)
	if got := closedAt(tk, log); !got.Equal(at(1)) {
		t.Fatal(got)
	}
}

// An old id keeps working in every command after a rename (short ids keep the start of the
// old one), also after a second rename and without a dash, and says what it is now, once;
// one that two tickets were renamed from is named, not guessed; a part of an old id is not
// an id, and "renamed from" logged by hand is no rename.
func TestOldIDsFollowTheRename(t *testing.T) {
	dir := repoWithStore(t)
	old := strings.TrimSpace(first(gtix(t, dir, "create", "long one")))
	short := old[:7] // gt- and 4 digits
	gtix(t, dir, "rename", old, short)
	_, stderr, err := gtixErr(t, dir, "log", old, "still reachable")
	if err != nil || strings.TrimSpace(stderr) != "gtix: "+old+" was renamed to "+short {
		t.Fatalf("log by the old id: %v %q", err, stderr)
	}
	gtix(t, dir, "rename", short, "gt-other")
	if _, _, err := gtixErr(t, dir, "update", old, "-p", "P1"); err != nil {
		t.Fatalf("update by the first id after two renames: %v", err)
	}
	if out, _ := gtix(t, dir, "show", "gt-other"); !strings.Contains(out, "P1") || !strings.Contains(out, "still reachable") {
		t.Fatalf("the changes went elsewhere:\n%s", out)
	}
	if _, _, err := gtixErr(t, dir, "log", old[len(old)-4:], "x"); err == nil {
		t.Fatal("a part of an old id resolved")
	}
	gtix(t, dir, "rename", strings.TrimSpace(first(gtix(t, dir, "create", "no dash"))), "bb")
	gtix(t, dir, "rename", "bb", "cc-1")
	if _, _, err := gtixErr(t, dir, "log", "bb", "logged by the old id"); err != nil {
		t.Fatalf("an id without a dash: %v", err)
	}
	if out, _ := gtix(t, dir, "show", "cc-1"); !strings.Contains(out, "logged by the old id") {
		t.Fatalf("an id without a dash: the entry went elsewhere:\n%s", out)
	}
	hand := strings.TrimSpace(first(gtix(t, dir, "create", "says so by hand")))
	gtix(t, dir, "log", hand, "renamed from gt-nothere1")
	if _, _, err := gtixErr(t, dir, "log", "gt-nothere1", "x"); err == nil {
		t.Fatal("a log line by hand counted as a rename")
	}
	// x renamed to y; a new ticket takes x and is renamed to z: two tickets were x
	gtix(t, dir, "rename", strings.TrimSpace(first(gtix(t, dir, "create", "first x"))), "xx-1")
	gtix(t, dir, "rename", "xx-1", "yy-1")
	gtix(t, dir, "rename", strings.TrimSpace(first(gtix(t, dir, "create", "second x"))), "xx-1")
	gtix(t, dir, "rename", "xx-1", "zz-1")
	if _, _, err := gtixErr(t, dir, "log", "xx-1", "x"); err == nil || !strings.Contains(err.Error(), "yy-1") || !strings.Contains(err.Error(), "zz-1") {
		t.Fatalf("two tickets renamed from it: %v", err)
	}
}

// A dependency left on an id that was renamed since (gtix check suggests dep rm for it) is
// removed as given, not turned into the renamed ticket's id.
func TestDepRmOfAStaleDepOnARenamedID(t *testing.T) {
	dir := repoWithStore(t)
	x := strings.TrimSpace(first(gtix(t, dir, "create", "x")))
	tk := strings.TrimSpace(first(gtix(t, dir, "create", "t")))
	gtix(t, dir, "rename", x, "gt-y")
	t.Chdir(dir)
	s, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Mutate("stale", func() error {
		got, err := s.Get(tk)
		if err != nil {
			return err
		}
		got.Deps = []string{x}
		return s.Put(got)
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := gtixErr(t, dir, "dep", "rm", tk, x); err != nil {
		t.Fatalf("dep rm of the stale dep: %v", err)
	}
	if got, _ := s.Get(tk); len(got.Deps) != 0 {
		t.Fatalf("deps left: %v", got.Deps)
	}
}

// A deleted ticket whose id another ticket has now (renamed onto it) is restored under a new
// id, its log pointing there and saying so; the live ticket is left as it is.
func TestRestoreUnderANewIDWhenTaken(t *testing.T) {
	dir := repoWithStore(t)
	gone := strings.TrimSpace(first(gtix(t, dir, "create", "the deleted one")))
	gtix(t, dir, "log", gone, "its own history")
	gtix(t, dir, "delete", gone, "-r", "done")
	time.Sleep(1100 * time.Millisecond) // a creation time of its own
	other := strings.TrimSpace(first(gtix(t, dir, "create", "the live one")))
	gtix(t, dir, "rename", other, gone)
	out, stderr, err := gtixErr(t, dir, "restore", gone[:len(gone)-2]) // a part of the id will do
	if err != nil || !strings.Contains(stderr, gone+" is another ticket's id now: the deleted one is restored as ") {
		t.Fatalf("%v: %s %s", err, out, stderr)
	}
	as := strings.Fields(out)[1]
	if as == gone {
		t.Fatalf("restored over the live ticket: %s", out)
	}
	show, _ := gtix(t, dir, "show", as)
	if !strings.Contains(show, "the deleted one") || !strings.Contains(show, "its own history") || !strings.Contains(show, "restored as "+as) {
		t.Fatalf("restored:\n%s", show)
	}
	if live, _ := gtix(t, dir, "show", gone); !strings.Contains(live, "the live one") || strings.Contains(live, "its own history") {
		t.Fatalf("the live ticket changed:\n%s", live)
	}
	t.Chdir(dir)
	s, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	log, err := s.Log(as)
	if err != nil || len(log) < 3 {
		t.Fatalf("log of %s: %v %v", as, log, err)
	}
	for _, en := range log {
		if en.Ticket != as {
			t.Fatalf("an entry of %s points at %s", as, en.Ticket)
		}
	}
	if msg, _ := exec.Command("git", "-C", s.Root, "log", "-1", "--format=%s").Output(); !strings.Contains(string(msg), "restore "+gone+" as "+as) {
		t.Fatalf("commit message %q", msg)
	}
	if _, _, err := gtixErr(t, dir, "restore", gone); err == nil { // restored already
		t.Fatal("restored twice")
	}
	if ids, _ := s.IDs(); len(ids) != 2 {
		t.Fatalf("tickets %v", ids)
	}
}

// What waits for a commit (the monitor's changes) is not lost with the ticket.
func TestDeleteKeepsWhatWaitedForACommit(t *testing.T) {
	for _, deferred := range []string{"", "1"} { // the delete itself, committed or not
		dir := repoWithStore(t)
		x := strings.TrimSpace(first(gtix(t, dir, "create", "x")))
		t.Setenv("GTIX_DEFER_COMMIT", "1")
		gtix(t, dir, "log", x, "waiting work")
		gtix(t, dir, "rename", x, "moved")
		t.Setenv("GTIX_DEFER_COMMIT", deferred)
		gtix(t, dir, "delete", "moved", "-r", "gone")
		gtix(t, dir, "restore", "moved")
		if out, _ := gtix(t, dir, "show", "moved"); !strings.Contains(out, "waiting work") {
			t.Fatalf("restored\n%s", out)
		}
		t.Setenv("GTIX_DEFER_COMMIT", "")
	}
}

// A ticket deleted, restored under a new id, changed and deleted again comes back by its first
// id as it was last.
func TestRestoreByASharedIDBringsTheLastVersion(t *testing.T) {
	dir := repoWithStore(t)
	gtix(t, dir, "rename", strings.TrimSpace(first(gtix(t, dir, "create", "ticket A"))), "xx-1")
	gtix(t, dir, "delete", "xx-1", "-r", "A first")
	gtix(t, dir, "rename", strings.TrimSpace(first(gtix(t, dir, "create", "ticket B"))), "xx-1")
	as := strings.Fields(first(gtix(t, dir, "restore", "xx-1")))[1]
	gtix(t, dir, "update", as, "--title", "ticket A edited")
	gtix(t, dir, "log", as, "work after restore")
	gtix(t, dir, "delete", as, "-r", "A second")
	out, _ := gtix(t, dir, "restore", "xx-1")
	if show, _ := gtix(t, dir, "show", strings.Fields(out)[1]); !strings.Contains(show, "ticket A edited") || !strings.Contains(show, "work after restore") {
		t.Fatalf("restored an older version:\n%s", show)
	}
}

// Of two tickets deleted under one id the first is found too, once the last is back.
func TestRestoreBothTicketsDeletedUnderAnID(t *testing.T) {
	dir := repoWithStore(t)
	for _, title := range []string{"ticket A", "ticket B"} {
		gtix(t, dir, "rename", strings.TrimSpace(first(gtix(t, dir, "create", title))), "xx-1")
		gtix(t, dir, "delete", "xx-1", "-r", "gone")
	}
	if out, _ := gtix(t, dir, "restore", "xx-1"); !strings.Contains(out, "ticket B") {
		t.Fatalf("first restore: %s", out)
	}
	if out, _ := gtix(t, dir, "restore", "xx-1"); !strings.Contains(out, "ticket A") || strings.Contains(out, " xx-1 ") {
		t.Fatalf("second restore: %s", out)
	}
	if _, _, err := gtixErr(t, dir, "restore", "xx-1"); err == nil {
		t.Fatal("a third restore")
	}
}

// An id in no commit, as a sync made one commit of the create and the rename, still finds the
// ticket once it is deleted.
func TestOldIDInNoCommitFindsTheDeletedTicket(t *testing.T) {
	dir := repoWithStore(t)
	t.Setenv("GTIX_DEFER_COMMIT", "1")
	old := strings.TrimSpace(first(gtix(t, dir, "create", "ticket A")))
	gtix(t, dir, "rename", old, "bb-1")
	t.Setenv("GTIX_DEFER_COMMIT", "")
	gtix(t, dir, "log", "bb-1", "commits it all")
	gtix(t, dir, "delete", "bb-1", "-r", "gone")
	if _, _, err := gtixErr(t, dir, "show", old); err == nil || !strings.Contains(err.Error(), "bb-1 was deleted by") {
		t.Fatalf("show: %v", err)
	}
	if out, _ := gtix(t, dir, "restore", old); !strings.Contains(out, "bb-1") {
		t.Fatalf("restore: %s", out)
	}
}

// An id two tickets were renamed from, one deleted since: show names both, restore finds the
// deleted one.
func TestAnIDOfALiveAndADeletedTicket(t *testing.T) {
	dir := repoWithStore(t)
	for _, n := range []string{"yy-1", "zz-1"} {
		gtix(t, dir, "rename", strings.TrimSpace(first(gtix(t, dir, "create", "ticket "+n))), "xx-1")
		gtix(t, dir, "rename", "xx-1", n)
		if n == "yy-1" {
			gtix(t, dir, "delete", n, "-r", "gone")
		}
	}
	if _, _, err := gtixErr(t, dir, "show", "xx-1"); err == nil || !strings.Contains(err.Error(), "zz-1") || !strings.Contains(err.Error(), "yy-1") {
		t.Fatalf("show: %v", err)
	}
	if out, _ := gtix(t, dir, "restore", "xx-1"); !strings.Contains(out, "yy-1") {
		t.Fatalf("restore: %s", out)
	}
}

// Tickets of one import with the same time and title are told apart by their first id, and a
// ticket without a log is known after its title changed.
func TestRestoreTellsTicketsOfAnImportApart(t *testing.T) {
	dir := repoWithStore(t)
	file := filepath.Join(t.TempDir(), "i.json")
	one := `{"id":"%s","title":"same title","status":"open","type":"task","priority":2,"created":"2026-01-01T00:00:00Z","updated":"2026-01-01T00:00:00Z","description":"text of %[1]s","log":[]}`
	os.WriteFile(file, []byte("["+fmt.Sprintf(one, "i-1")+","+fmt.Sprintf(one, "i-2")+"]"), 0o644)
	gtix(t, dir, "import", file)
	gtix(t, dir, "delete", "i-1", "-r", "gone")
	if _, _, err := gtixErr(t, dir, "show", "i-1"); err == nil || !strings.Contains(err.Error(), "i-1 was deleted by") {
		t.Fatalf("show: %v", err)
	}
	gtix(t, dir, "update", "i-2", "--title", "another title")
	gtix(t, dir, "delete", "i-2", "-r", "gone")
	for _, id := range []string{"i-1", "i-2"} {
		gtix(t, dir, "restore", id)
		if out, _ := gtix(t, dir, "show", id); !strings.Contains(out, "text of "+id) || id == "i-2" && !strings.Contains(out, "another title") {
			t.Fatalf("restored as %s:\n%s", id, out)
		}
	}
	gtix(t, dir, "delete", "i-1", "-r", "gone") // the other one gets its id
	gtix(t, dir, "rename", "i-2", "i-1")
	if out, _ := gtix(t, dir, "restore", "i-1"); !strings.Contains(out, "same title") {
		t.Fatalf("restored %s", out)
	}
}

// --force restores a copy of a ticket that is back, by an id it had before too, or though
// another ticket has the id; never of one onto itself.
func TestRestoreForceCopiesATicketThatIsBack(t *testing.T) {
	dir := repoWithStore(t)
	a := strings.TrimSpace(first(gtix(t, dir, "create", "ticket A")))
	gtix(t, dir, "rename", a, "xx-1")
	gtix(t, dir, "delete", "xx-1", "-r", "gone")
	gtix(t, dir, "restore", "xx-1")
	if out, _ := gtix(t, dir, "restore", a, "--force"); !strings.Contains(out, "ticket A") {
		t.Fatalf("by an old id: %s", out)
	}
	if _, _, err := gtixErr(t, dir, "restore", "xx-1", "--force"); err == nil {
		t.Fatal("copied a ticket that has its id")
	}
	b := strings.TrimSpace(first(gtix(t, dir, "create", "ticket B")))
	gtix(t, dir, "delete", b, "-r", "gone")
	gtix(t, dir, "rename", strings.TrimSpace(first(gtix(t, dir, "create", "ticket C"))), b)
	gtix(t, dir, "restore", b)
	if out, _ := gtix(t, dir, "restore", b, "--force"); !strings.Contains(out, "ticket B") {
		t.Fatalf("with the id taken: %s", out)
	}
}

// A ticket renamed back to an id it had is still the one deleted earlier under another.
func TestRestoreATicketRenamedBack(t *testing.T) {
	dir := repoWithStore(t)
	a := strings.TrimSpace(first(gtix(t, dir, "create", "ticket A")))
	gtix(t, dir, "rename", a, "bb-1")
	gtix(t, dir, "delete", "bb-1", "-r", "first")
	gtix(t, dir, "restore", "bb-1")
	gtix(t, dir, "rename", "bb-1", a)
	gtix(t, dir, "delete", a, "-r", "second")
	if _, stderr := gtix(t, dir, "restore", a); strings.Contains(stderr, "other deleted tickets") {
		t.Fatalf("names itself: %s", stderr)
	}
	for _, id := range []string{a, "bb-1"} {
		if out, _, err := gtixErr(t, dir, "restore", id); err == nil {
			t.Fatalf("restored twice by %s: %s", id, out)
		}
	}
}

// A ticket deleted in the commit that restores another of its import, which had the id once,
// was deleted: not renamed to that.
func TestDeletedInTheCommitThatRestoresAnother(t *testing.T) {
	dir := repoWithStore(t)
	file := filepath.Join(t.TempDir(), "i.json")
	one := `{"id":"%s","title":"title of %[1]s","status":"open","type":"task","priority":2,"created":"2026-01-01T00:00:00Z","updated":"2026-01-01T00:00:00Z","log":[]}`
	os.WriteFile(file, []byte("["+fmt.Sprintf(one, "i-1")+","+fmt.Sprintf(one, "i-2")+"]"), 0o644)
	gtix(t, dir, "import", file)
	gtix(t, dir, "rename", "i-1", "xx-1")
	gtix(t, dir, "rename", "xx-1", "i-1")
	gtix(t, dir, "delete", "i-1", "-r", "gone")
	gtix(t, dir, "rename", "i-2", "xx-1")
	t.Setenv("GTIX_DEFER_COMMIT", "1")
	gtix(t, dir, "delete", "xx-1", "-r", "gone")
	t.Setenv("GTIX_DEFER_COMMIT", "")
	gtix(t, dir, "restore", "i-1")
	if out, _ := gtix(t, dir, "restore", "i-2"); !strings.Contains(out, "title of i-2") {
		t.Fatalf("restored %s", out)
	}
}
