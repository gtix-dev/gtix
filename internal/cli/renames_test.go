package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// restore of an old id of a live ticket says it was renamed; it does not bring back another
// ticket, deleted earlier, that had the id the live one has now, nor copy the live one.
func TestRestoreOfAnOldIDRestoresNothing(t *testing.T) {
	dir := repoWithStore(t)
	gone := strings.TrimSpace(first(gtix(t, dir, "create", "deleted")))
	live := strings.TrimSpace(first(gtix(t, dir, "create", "live")))
	gtix(t, dir, "delete", gone, "-r", "x")
	gtix(t, dir, "rename", live, gone)
	for _, args := range [][]string{{"restore", live}, {"restore", live, "--force"}} {
		if _, _, err := gtixErr(t, dir, args...); err == nil || !strings.Contains(err.Error(), "renamed to "+gone) {
			t.Fatalf("%v: %v", args, err)
		}
	}
	t.Chdir(dir)
	s, _ := store.Open()
	if ids, _ := s.IDs(); len(ids) != 1 {
		t.Fatalf("tickets %v", ids)
	}
	gtix(t, dir, "restore", gone) // by the id both had: the deleted one, under a new id
	if ids, _ := s.IDs(); len(ids) != 2 {
		t.Fatalf("tickets %v", ids)
	}
}

// Commands that wait for the store while another gtix renames the tickets they name act on
// the renamed ones.
func TestTicketsRenamedWhileACommandWaits(t *testing.T) {
	dir := repoWithStore(t)
	a := strings.TrimSpace(first(gtix(t, dir, "create", "a")))
	b := strings.TrimSpace(first(gtix(t, dir, "create", "b")))
	t.Chdir(dir)
	s, _ := store.Open()
	for i, args := range [][]string{
		{"create", "child", "--parent", a, "--dep", a}, {"update", b, "--parent", a}, {"dep", "add", b, a}, {"log", a, "note"}, {"handoff", a, "--done", "x"},
	} {
		locked, done := make(chan bool), make(chan error)
		now := fmt.Sprintf("a-%d", i)
		go func() {
			done <- s.Mutate("rename", func() error {
				close(locked)
				time.Sleep(300 * time.Millisecond) // the command finds the ticket and waits
				if err := s.RenameTicket(a, now); err != nil {
					return err
				}
				return s.Append(entry(now, ticket.KindUpdate, "renamed from "+a))
			})
		}()
		<-locked
		_, _, err := gtixErr(t, dir, args...)
		if rerr := <-done; err != nil || rerr != nil {
			t.Fatalf("%v: %v %v", args, err, rerr)
		}
		ids, _ := s.IDs()
		for _, id := range ids {
			if tk, _ := s.Get(id); tk.Parent == a || slices.Contains(tk.Deps, a) {
				t.Fatalf("%v: %s refers to the old id", args, id)
			}
		}
		if err := s.Mutate("back", func() error { return s.RenameTicket(now, a) }); err != nil {
			t.Fatal(err)
		}
	}
}

// Many gtix creating tickets at once make one ticket each.
func TestCreateAtOnce(t *testing.T) {
	dir := repoWithStore(t)
	t.Chdir(dir)
	gtix(t, dir, "ids", "short", "--yes")
	var wg sync.WaitGroup
	errs := make([]error, 12)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := store.Open()
			if err == nil {
				err = s.MutateAs(func() (string, error) {
					id, err := s.NewID()
					if err != nil || s.Exists(id) {
						return "", fmt.Errorf("%s taken: %v", id, err)
					}
					ts := now()
					return "create " + id, s.Put(&ticket.Ticket{ID: id, Title: fmt.Sprint(i), Status: ticket.Open, Type: ticket.TypeTask, Created: ts, Updated: ts})
				})
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	s, _ := store.Open()
	if ids, _ := s.IDs(); len(ids) != len(errs) || slices.ContainsFunc(errs, func(e error) bool { return e != nil }) {
		t.Fatalf("%d tickets, %v", len(ids), errs)
	}
}

// claim notices that another clone took the ticket also when it renamed it: here between the
// start and the push of the claim.
func TestClaimLostToARename(t *testing.T) {
	dir := repoWithStore(t)
	remote := filepath.Join(t.TempDir(), "o.git")
	sh(t, dir, "git", "init", "-q", "--bare", remote)
	sh(t, dir, "git", "remote", "add", "origin", remote)
	id := strings.TrimSpace(first(gtix(t, dir, "create", "wanted")))
	gtix(t, dir, "sync")
	other := filepath.Join(t.TempDir(), "other")
	sh(t, dir, "git", "clone", "-q", remote, other)
	t.Setenv("GTIX_ACTOR", "bob")
	gtix(t, other, "init")
	gtix(t, other, "rename", id, "theirs")
	gtix(t, other, "start", "theirs")
	// the first push of the claim finds bob's just pushed
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *\" push \"*) [ -e %[1]s/once ] || { touch %[1]s/once; %[2]s -C %[3]s/.git/gtix push -q origin gtix; } ;; esac\nexec %[2]s \"$@\"\n", bin, real, other)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GTIX_ACTOR", "alice")
	if out, _, err := gtixErr(t, dir, "claim", id); err == nil || !strings.Contains(err.Error(), "claimed concurrently by bob") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// rename and delete that wait while the ticket is renamed, and an edit it is renamed under,
// act on the renamed ticket; the old id does not come back.
func TestRenameDeleteAndEditOfATicketRenamedMeanwhile(t *testing.T) {
	for _, cmd := range []string{"rename", "delete", "edit"} {
		t.Run(cmd, func(t *testing.T) {
			dir := repoWithStore(t)
			a := strings.TrimSpace(first(gtix(t, dir, "create", "a")))
			t.Chdir(dir)
			s, _ := store.Open()
			rename := func() error {
				if err := s.RenameTicket(a, "now"); err != nil {
					return err
				}
				return s.Append(entry("now", ticket.KindUpdate, "renamed from "+a))
			}
			want := []string{"now"}
			if cmd == "edit" {
				started, saved := filepath.Join(t.TempDir(), "started"), filepath.Join(t.TempDir(), "renamed")
				t.Setenv("EDITOR", fmt.Sprintf(`f() { sed -i.bak 's/^title: a$/title: edited/' "$1" && rm -f "$1.bak"; touch %s; for i in $(seq 100); do [ -e %s ] && return 0; sleep 0.05; done; return 1; }; f`, started, saved))
				done := make(chan error)
				go func() {
					for range 100 {
						if _, err := os.Stat(started); err == nil {
							break
						}
						time.Sleep(20 * time.Millisecond)
					}
					err := s.Mutate("rename", rename)
					_ = os.WriteFile(saved, nil, 0o644)
					done <- err
				}()
				_, _, err := gtixErr(t, dir, "edit", a)
				if rerr := <-done; err != nil || rerr != nil {
					t.Fatal(err, rerr)
				}
				if x, err := s.Get("now"); err != nil || x.Title != "edited" {
					t.Fatalf("%v %v", x, err)
				}
			} else {
				args := []string{"rename", a, "mine"}
				want = []string{"mine"}
				if cmd == "delete" {
					args, want = []string{"delete", a, "-r", "x"}, nil
				}
				locked, done := make(chan bool), make(chan error)
				go func() {
					done <- s.Mutate("rename", func() error {
						close(locked)
						time.Sleep(300 * time.Millisecond)
						return rename()
					})
				}()
				<-locked
				_, _, err := gtixErr(t, dir, args...)
				if rerr := <-done; err != nil || rerr != nil {
					t.Fatal(err, rerr)
				}
			}
			if ids, _ := s.IDs(); !slices.Equal(ids, want) {
				t.Fatalf("tickets %v, want %v", ids, want)
			}
		})
	}
}

// create says once that the parent it was given has another id now.
func TestCreateUnderAnOldIDSaysSoOnce(t *testing.T) {
	dir := repoWithStore(t)
	a := strings.TrimSpace(first(gtix(t, dir, "create", "a")))
	gtix(t, dir, "rename", a, "now")
	_, stderr, err := gtixErr(t, dir, "create", "b", "--parent", a)
	if err != nil || strings.Count(stderr, "was renamed to") != 1 {
		t.Fatalf("%v %q", err, stderr)
	}
	if _, _, err := gtixErr(t, dir, "create", "c", "--parent", "none"); err == nil {
		t.Fatal("a parent that does not exist was taken")
	}
}

// A deleted ticket is found by the ids it had before it was renamed.
func TestShowAndRestoreADeletedTicketByAnOldID(t *testing.T) {
	dir := repoWithStore(t)
	a := strings.TrimSpace(first(gtix(t, dir, "create", "a")))
	gtix(t, dir, "rename", a, "mid")
	gtix(t, dir, "rename", "mid", "new")
	gtix(t, dir, "delete", "new", "-r", "gone")
	for _, id := range []string{a, "mid"} {
		if _, _, err := gtixErr(t, dir, "show", id); err == nil || !strings.Contains(err.Error(), "ticket new was deleted") {
			t.Fatalf("show %s: %v", id, err)
		}
	}
	gtix(t, dir, "restore", a)
	if out, _ := gtix(t, dir, "show", a); !strings.Contains(out, "new") {
		t.Fatal(out)
	}
}

// Of an id several tickets had, restore finds the deleted one, also when tickets renamed since
// had it after, or one of the same import has it; a restored one is not restored twice.
func TestRestoreOfAnIDManyTicketsHad(t *testing.T) {
	for _, now := range []bool{true, false} { // another ticket has the id now, or none
		t.Run(fmt.Sprint(now), func(t *testing.T) { restoreOfAnIDManyTicketsHad(t, now) })
	}
}

func restoreOfAnIDManyTicketsHad(t *testing.T, now bool) {
	dir := repoWithStore(t)
	make := func(title, id string) {
		x := strings.TrimSpace(first(gtix(t, dir, "create", title)))
		gtix(t, dir, "rename", x, id)
	}
	p := strings.TrimSpace(first(gtix(t, dir, "create", "parent")))
	make("deleted one", "x")
	gtix(t, dir, "update", "x", "--parent", p)
	gtix(t, dir, "delete", "x", p, "-r", "gone")
	make("passed through", "x")
	gtix(t, dir, "rename", "x", "z")
	if now {
		make("has it now", "x")
	}
	out, stderr := gtix(t, dir, "restore", "x")
	if !strings.Contains(out, "deleted one") || strings.Contains(stderr, "note: x refers") || !strings.Contains(stderr, "refers to "+p) {
		t.Fatalf("%q %q", out, stderr)
	}
	gtix(t, dir, "update", strings.Fields(strings.SplitAfter(stderr, "restored as ")[1])[0], "--title", "edited since")
	if _, _, err := gtixErr(t, dir, "restore", "x"); err == nil {
		t.Fatal("restored twice")
	}

	out, _, err := gtixErr(t, dir, "show", "x")
	if now && !strings.Contains(out, "has it now") {
		t.Fatalf("x is now\n%s", out)
	}
	if !now && (err == nil || !strings.Contains(err.Error(), "ticket x was renamed to") || !strings.Contains(err.Error(), "z")) {
		t.Fatalf("x is two tickets' old id: %v\n%s", err, out)
	}
	file := filepath.Join(t.TempDir(), "i.json")
	os.WriteFile(file, []byte(`[{"id":"i-1","title":"one","status":"open","type":"task","priority":2,"created":"2026-01-01T00:00:00Z","updated":"2026-01-01T00:00:00Z"},
		{"id":"i-2","title":"two","status":"open","type":"task","priority":2,"created":"2026-01-01T00:00:00Z","updated":"2026-01-01T00:00:00Z"}]`), 0o644)
	gtix(t, dir, "import", file)
	gtix(t, dir, "delete", "i-1", "-r", "gone")
	gtix(t, dir, "rename", "i-2", "i-1")
	if out, _ := gtix(t, dir, "restore", "i-1"); !strings.Contains(out, "one") {
		t.Fatal(out)
	}
	if _, _, err := gtixErr(t, dir, "restore", "i-1"); err == nil {
		t.Fatal("restored twice")
	}
}

// ids short makes no id that ends with an old one, which then would be ambiguous.
func TestIDsShortKeepsOldIDsThatWouldEndANewOne(t *testing.T) {
	dir := repoWithStore(t)
	a := strings.TrimSpace(first(gtix(t, dir, "create", "a")))
	gtix(t, dir, "rename", a, "abcd")
	gtix(t, dir, "rename", "abcd", "gt-zzzz")
	b := strings.TrimSpace(first(gtix(t, dir, "create", "b")))
	gtix(t, dir, "rename", b, "gt-abcd1111")
	gtix(t, dir, "ids", "short", "--yes")
	if out, _, err := gtixErr(t, dir, "show", "abcd"); err != nil || !strings.Contains(out, "gt-zzzz") {
		t.Fatalf("%v %s", err, out)
	}
	if out, _, err := gtixErr(t, dir, "show", "gt-abcd1111"); err != nil || !strings.Contains(out, "gt-abcd1 ") {
		t.Fatalf("%v %s", err, out)
	}
}

// The old id of a deleted ticket means that ticket, also when others had its last id since.
func TestAnOldIDMeansItsTicketWhenTheLastWasReused(t *testing.T) {
	for _, then := range []string{"live", "deleted", "renamed"} {
		t.Run(then, func(t *testing.T) {
			dir := repoWithStore(t)
			a := strings.TrimSpace(first(gtix(t, dir, "create", "ticket A")))
			gtix(t, dir, "rename", a, "final")
			gtix(t, dir, "delete", "final", "-r", "gone A")
			b := strings.TrimSpace(first(gtix(t, dir, "create", "ticket B")))
			gtix(t, dir, "rename", b, "final")
			switch then {
			case "deleted":
				gtix(t, dir, "delete", "final", "-r", "gone B")
			case "renamed":
				gtix(t, dir, "rename", "final", "other")
			}
			if _, _, err := gtixErr(t, dir, "show", a); err == nil || !strings.Contains(err.Error(), "gone A") || !strings.Contains(err.Error(), "gtix restore "+a) {
				t.Fatalf("show: %v", err)
			}
			if out, _ := gtix(t, dir, "restore", a); !strings.Contains(out, "ticket A") {
				t.Fatalf("restored %s", out)
			}
			if out, _ := gtix(t, dir, "show", a); !strings.Contains(out, "ticket A") {
				t.Fatal(out)
			}
			if _, _, err := gtixErr(t, dir, "restore", a); err == nil {
				t.Fatal("restored twice")
			}
			if then == "deleted" {
				if out, _ := gtix(t, dir, "restore", b); !strings.Contains(out, "ticket B") {
					t.Fatalf("restored %s", out)
				}
			}
		})
	}
}

// Deleted, restored, edited and deleted again, a ticket comes back by an old id as it was last,
// also when the restore gave it a new id or it was renamed in between.
func TestRestoreByAnOldIDBringsTheLastVersion(t *testing.T) {
	for _, between := range []string{"same id", "new id", "renamed"} {
		t.Run(between, func(t *testing.T) {
			dir := repoWithStore(t)
			a := strings.TrimSpace(first(gtix(t, dir, "create", "ticket A")))
			gtix(t, dir, "rename", a, "final")
			gtix(t, dir, "delete", "final", "-r", "one")
			if between == "new id" {
				b := strings.TrimSpace(first(gtix(t, dir, "create", "ticket B")))
				gtix(t, dir, "rename", b, "final")
			}
			gtix(t, dir, "restore", a)
			gtix(t, dir, "update", a, "--title", "edited between")
			gtix(t, dir, "log", a, "work between")
			if between == "renamed" {
				gtix(t, dir, "rename", a, "moved")
			}
			gtix(t, dir, "delete", a, "-r", "two")
			if _, _, err := gtixErr(t, dir, "show", a); err == nil || !strings.Contains(err.Error(), ": two)") {
				t.Fatalf("show: %v", err)
			}
			gtix(t, dir, "restore", a)
			if out, _ := gtix(t, dir, "show", a); !strings.Contains(out, "edited between") || !strings.Contains(out, "work between") {
				t.Fatalf("restored\n%s", out)
			}
			gtix(t, dir, "log", a, "last work")
			t.Setenv("GTIX_DEFER_COMMIT", "1") // the delete waits for a commit
			gtix(t, dir, "delete", a, "-r", "three")
			gtix(t, dir, "restore", a)
			if out, _ := gtix(t, dir, "show", a); !strings.Contains(out, "last work") {
				t.Fatalf("restored a pending delete\n%s", out)
			}
		})
	}
}

// A sync that makes one commit of the local ones keeps the last version of a ticket changed,
// renamed and deleted in them, two of them under one id; one origin never
// had is not pushed.
func TestSyncKeepsTheLastVersionOfDeletedTickets(t *testing.T) {
	dir := repoWithStore(t)
	origin := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "--bare", origin}, {"-C", dir, "remote", "add", "origin", origin}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	gtix(t, dir, "sync")
	id := func(title string) string { return strings.TrimSpace(first(gtix(t, dir, "create", title))) }
	a, b, c := id("ticket A"), id("ticket B"), id("ticket C")
	gtix(t, dir, "sync")
	for _, x := range []string{a, b} {
		gtix(t, dir, "log", x, "last work on "+x)
		gtix(t, dir, "rename", x, "xx-1")
		gtix(t, dir, "delete", "xx-1", "-r", "gone")
	}
	secret := id("ticket secret")
	gtix(t, dir, "delete", secret, "-r", "a mistake")
	gtix(t, dir, "rename", c, "xx-1") // the id is a live ticket's at the end
	gtix(t, dir, "sync")
	if out, _ := exec.Command("git", "-C", origin, "log", "--all", "-p").Output(); strings.Contains(string(out), "ticket secret") || !strings.Contains(string(out), "last work on "+a) {
		t.Fatalf("pushed:\n%s", out)
	}
	if out, _ := gtix(t, dir, "show", "xx-1"); !strings.Contains(out, "ticket C") {
		t.Fatalf("live: %s", out)
	}
	for _, x := range []string{a, b} {
		out, _ := gtix(t, dir, "restore", x)
		if show, _ := gtix(t, dir, "show", strings.Fields(out)[1]); !strings.Contains(show, "last work on "+x) {
			t.Fatalf("restored %s:\n%s", x, show)
		}
	}
	gtix(t, dir, "sync")
	if out, _ := gtix(t, dir, "sync"); !strings.Contains(out, "pushed 0") {
		t.Fatalf("nothing new: %s", out)
	}
}

func TestIDsJSONIsForReading(t *testing.T) {
	dir := repoWithStore(t)
	for _, how := range []string{"short", "long"} {
		if out, _, err := gtixErr(t, dir, "ids", how, "--json", "--yes"); err == nil || out != "" {
			t.Fatalf("ids %s --json: %v %s", how, err, out)
		}
	}
}

// The first id of a ticket goes with it through export and import.
func TestExportAndImportKeepTheOrigin(t *testing.T) {
	dir := repoWithStore(t)
	x := strings.TrimSpace(first(gtix(t, dir, "create", "x")))
	gtix(t, dir, "rename", x, "aa-1")
	file := filepath.Join(t.TempDir(), "x.json")
	gtix(t, dir, "export", "-A", "-f", "json", "-o", file)
	to := repoWithStore(t)
	gtix(t, to, "import", file)
	if out, _ := gtix(t, to, "show", "aa-1", "--json"); !strings.Contains(out, `"origin": "`+x+`"`) {
		t.Fatal(out)
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	os.WriteFile(bad, []byte(`[{"id":"b-1","title":"b","status":"open","origin":"../x"}]`), 0o644)
	if _, _, err := gtixErr(t, to, "import", bad); err == nil || !strings.Contains(err.Error(), "origin") {
		t.Fatalf("%v", err)
	}
}
