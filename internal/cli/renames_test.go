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
				t.Setenv("EDITOR", fmt.Sprintf(`f() { sed -i 's/^title: a$/title: edited/' "$1"; touch %s; for i in $(seq 100); do [ -e %s ] && return 0; sleep 0.05; done; return 1; }; f`, started, saved))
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
