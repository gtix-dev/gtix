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
