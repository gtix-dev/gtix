package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
	gtix(t, dir, "rename", child, "gt-moved")
	if _, _, err := gtixErr(t, dir, "show", child); err == nil || strings.Contains(err.Error(), "was deleted") {
		t.Fatalf("show of a renamed id: %v", err)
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
	if _, _, err := gtixErr(t, dir, "show", "aa-live"); err == nil || !strings.Contains(err.Error(), "renamed to aa-new") {
		t.Fatalf("show of an id renamed, not committed: %v", err)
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

// An id renamed away, reused and deleted later: restore asks for --force (a log line is no
// proof of when), and then brings the deleted one back; show names the rename.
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
	if _, _, err := gtixErr(t, dir, "restore", "xx-1"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("restore without --force: %v", err)
	}
	gtix(t, dir, "restore", "xx-1", "--force")
	show, _ := gtix(t, dir, "show", "xx-1")
	if !strings.Contains(show, "second") {
		t.Fatalf("restored the wrong ticket:\n%s", show)
	}
}
