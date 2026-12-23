package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

// remoteOf is the bare remote behind the clones that twoClones made.
func remoteOf(dirA string) string { return filepath.Join(filepath.Dir(dirA), "remote.git") }

// rawLog is the log file of id exactly as it is on disk, one string per line.
func rawLog(t *testing.T, s *Store, id string) []string {
	t.Helper()
	data, err := os.ReadFile(s.path(id, ".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// entryLine is how Append writes e.
func entryLine(t *testing.T, e ticket.Entry) string {
	t.Helper()
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// inStep fails unless s has nothing uncommitted or unpushed and the remote's branch is s's.
func inStep(t *testing.T, s *Store, remote string) {
	t.Helper()
	if st := s.Status(); st.Dirty || st.Ahead != 0 || st.Behind != 0 {
		t.Fatalf("%s must end clean and in step with origin: %+v", s.Root, st)
	}
	if local, pushed := out(t, s.Root, "rev-parse", "HEAD"), out(t, remote, "rev-parse", DefaultBranch); local != pushed {
		t.Fatalf("not pushed: local %s, remote %s", local, pushed)
	}
}

// The README promise, on the path where git cannot merge the log itself (a ticket branch
// without the union attribute, e.g. made by hand or by an older gtix): both clones change
// the same ticket and append to its log, so the rebase stops on both files and resolve
// settles them. The newer ticket wins, and every log line of both sides is kept exactly
// once, in time order, even though the local lines are older than the upstream ones.
func TestConflictingTicketAndLogAreResolvedOnSync(t *testing.T) {
	a, b, dirA, dirB, tk := twoClones(t)
	noSquash(t) // the commits replayed one by one
	remote := remoteOf(dirA)
	t0 := tk.Created
	create := entryLine(t, ticket.Entry{TS: t0, Ticket: "rp-1", Actor: "a", Kind: ticket.KindCreate})

	t.Chdir(dirA)
	if err := os.WriteFile(filepath.Join(a.Root, ".gitattributes"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(b.Root, ".gitattributes")); len(data) != 0 {
		t.Fatalf("setup: the union attribute is still on the branch: %q", data)
	}

	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	entry := func(who string, m int) ticket.Entry {
		return ticket.Entry{TS: at(m), Ticket: "rp-1", Actor: who, Kind: "progress", Msg: who + " at " + at(m).Format("15:04")}
	}
	// upstream (a) writes at minutes 2 and 4 and pushes first; local (b) writes at 1 and 3
	// and changes the ticket last, at minute 5
	t.Chdir(dirA)
	ta := *tk
	ta.Title, ta.Updated = "renamed by a", at(4)
	put(t, a, &ta, entry("a", 2))
	put(t, a, &ta, entry("a", 4))
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	tb := *tk
	tb.Status, tb.Assignee, tb.Updated = ticket.InProgress, "b", at(5)
	put(t, b, &tb, entry("b", 1))
	put(t, b, &tb, entry("b", 3))
	res, err := b.Sync()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(res.Resolved, "rp-1.md") || !slices.Contains(res.Resolved, "rp-1.jsonl") || res.Pulled != 2 || res.Pushed != 2 {
		t.Fatalf("want both files auto-resolved, a's two commits pulled and b's two pushed: %+v", res)
	}
	inStep(t, b, remote)
	t.Chdir(dirA)
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	inStep(t, a, remote)

	want := []string{create, entryLine(t, entry("b", 1)), entryLine(t, entry("a", 2)), entryLine(t, entry("b", 3)), entryLine(t, entry("a", 4))}
	for name, s := range map[string]*Store{"a": a, "b": b} {
		got, err := s.Get("rp-1")
		if err != nil || got.Assignee != "b" || got.Title != "shared" || !got.Updated.Equal(at(5)) {
			t.Errorf("%s: the newer side (b) must win the ticket, got %+v %v", name, got, err)
		}
		if lines := rawLog(t, s, "rp-1"); !slices.Equal(lines, want) {
			t.Errorf("%s: log must hold every line of both sides once, in time order:\n got %q\nwant %q", name, lines, want)
		}
	}
	if pushed := out(t, remote, "show", DefaultBranch+":tickets/rp-1.jsonl"); pushed != strings.Join(want, "\n") {
		t.Errorf("the remote has another log:\n%s", pushed)
	}
}

// The default branch merges the log with git's union driver, so only the ticket conflicts:
// every line of both sides is still kept exactly once, and Log reads them in time order.
func TestUnionDriverKeepsBothLogsWhenTheTicketConflicts(t *testing.T) {
	a, b, dirA, dirB, tk := twoClones(t)
	remote := remoteOf(dirA)
	at := func(m int) time.Time { return tk.Created.Add(time.Duration(m) * time.Minute) }
	entry := func(who string, m int) ticket.Entry {
		return ticket.Entry{TS: at(m), Ticket: "rp-1", Actor: who, Kind: "progress", Msg: who}
	}
	// upstream is newer this time: it wins the ticket
	t.Chdir(dirA)
	ta := *tk
	ta.Title, ta.Updated = "newer upstream", at(3)
	put(t, a, &ta, entry("a", 2))
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	tb := *tk
	tb.Title, tb.Updated = "older local", at(1)
	put(t, b, &tb, entry("b", 1))
	res, err := b.Sync()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Resolved, []string{"rp-1.md"}) {
		t.Fatalf("only the ticket conflicts, the union driver merges the log: %+v", res)
	}
	inStep(t, b, remote)
	if got, _ := b.Get("rp-1"); got.Title != "newer upstream" {
		t.Fatalf("the newer upstream ticket must win: %q", got.Title)
	}
	lines := rawLog(t, b, "rp-1")
	for _, e := range []ticket.Entry{{TS: tk.Created, Ticket: "rp-1", Actor: "a", Kind: ticket.KindCreate}, entry("a", 2), entry("b", 1)} {
		if n := slices.Index(lines, entryLine(t, e)); n < 0 || slices.Index(lines[n+1:], lines[n]) >= 0 {
			t.Errorf("line %q not kept exactly once: %q", entryLine(t, e), lines)
		}
	}
	log, _ := b.Log("rp-1")
	if len(log) != 3 || log[1].Actor != "b" || log[2].Actor != "a" {
		t.Errorf("Log must read in time order: %+v", log)
	}
}

// conflict makes a and b change the same files differently (a pushes first), then syncs b.
func conflict(t *testing.T, change func(s *Store, side string)) (b *Store, res SyncResult, err error) {
	t.Helper()
	a, b, dirA, dirB, _ := twoClones(t)
	t.Chdir(dirA)
	change(a, "a")
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	change(b, "b")
	res, err = b.Sync()
	return b, res, err
}

func write(t *testing.T, s *Store, rel, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.Root, rel), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// rewrite gives rp-1 a new title and updated time on one side.
func rewrite(t *testing.T, s *Store, title string, updated time.Time) {
	t.Helper()
	tk, err := s.Get("rp-1")
	if err != nil {
		t.Fatal(err)
	}
	tk.Title, tk.Updated = title, updated
	if err := s.Mutate("edit", func() error { return s.Put(tk) }); err != nil {
		t.Fatal(err)
	}
}

// Each kind of conflict resolve settles, and which side it keeps.
func TestResolveKeepsTheRightSide(t *testing.T) {
	later := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	cases := []struct {
		name   string
		change func(t *testing.T, s *Store, side string)
		check  func(t *testing.T, s *Store)
	}{
		{"an updated tie goes to upstream",
			func(t *testing.T, s *Store, side string) { rewrite(t, s, "by "+side, later) },
			func(t *testing.T, s *Store) { wantTitle(t, s, "by a") }},
		{"the branch's own files go to upstream",
			func(t *testing.T, s *Store, side string) { write(t, s, "README.md", "readme of "+side+"\n") },
			func(t *testing.T, s *Store) {
				if data, _ := os.ReadFile(filepath.Join(s.Root, "README.md")); string(data) != "readme of a\n" {
					t.Fatalf("README: %q", data)
				}
			}},
		{"a ticket deleted upstream but changed locally survives",
			func(t *testing.T, s *Store, side string) {
				if side == "a" {
					os.Remove(s.path("rp-1", ".md"))
					return
				}
				rewrite(t, s, "kept by b", later)
			},
			func(t *testing.T, s *Store) { wantTitle(t, s, "kept by b") }},
		{"a ticket changed upstream but deleted locally survives",
			func(t *testing.T, s *Store, side string) {
				if side == "b" {
					os.Remove(s.path("rp-1", ".md"))
					return
				}
				rewrite(t, s, "kept by a", later)
			},
			func(t *testing.T, s *Store) { wantTitle(t, s, "kept by a") }},
		{"an unparsable upstream ticket loses",
			func(t *testing.T, s *Store, side string) {
				if side == "a" {
					write(t, s, "tickets/rp-1.md", "garbage from a\n")
					return
				}
				rewrite(t, s, "parsable b", later)
			},
			func(t *testing.T, s *Store) { wantTitle(t, s, "parsable b") }},
		{"an unparsable local ticket loses",
			func(t *testing.T, s *Store, side string) {
				if side == "b" {
					write(t, s, "tickets/rp-1.md", "garbage from b\n")
					return
				}
				rewrite(t, s, "parsable a", later)
			},
			func(t *testing.T, s *Store) { wantTitle(t, s, "parsable a") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, res, err := conflict(t, func(s *Store, side string) { c.change(t, s, side) })
			if err != nil || len(res.Resolved) == 0 {
				t.Fatalf("sync: %v %+v", err, res)
			}
			c.check(t, b)
			inStep(t, b, filepath.Join(filepath.Dir(b.Repo), "remote.git"))
		})
	}
}

func wantTitle(t *testing.T, s *Store, title string) {
	t.Helper()
	got, err := s.Get("rp-1")
	if err != nil || got.Title != title {
		t.Fatalf("want ticket %q, got %+v %v", title, got, err)
	}
}

// A conflict resolve cannot settle stops the sync with the file named, aborts the rebase
// and keeps the local commit for the next try.
func TestUnresolvableConflictAbortsTheSyncAndKeepsTheLocalCommit(t *testing.T) {
	cases := map[string]struct{ file, want string }{
		"neither side parses": {"tickets/rp-1.md", "neither side parses"},
		"not a ticket file":   {"tickets/notes.txt", "not a ticket file"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			b, _, err := conflict(t, func(s *Store, side string) { write(t, s, c.file, "garbage from "+side+"\n") })
			if err == nil || !strings.Contains(err.Error(), "resolving") || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want a resolve error with %q, got %v", c.want, err)
			}
			if b.rebasing() {
				t.Fatal("the rebase was left stopped")
			}
			if data, _ := os.ReadFile(filepath.Join(b.Root, c.file)); string(data) != "garbage from b\n" {
				t.Fatalf("local change lost: %q", data)
			}
			if st := b.Status(); st.Ahead != 1 || st.Dirty {
				t.Fatalf("the local commit must be kept, unpushed: %+v", st)
			}
		})
	}
}

// unionLines keeps every distinct line once, drops blank ones and sorts by entry time;
// lines it cannot read keep the raw order instead of being lost. Equal times keep the
// order the sides came in.
func TestUnionLines(t *testing.T) {
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	l := func(m int, msg string) string {
		return entryLine(t, ticket.Entry{TS: t0.Add(time.Duration(m) * time.Minute), Ticket: "x", Actor: "a", Kind: "progress", Msg: msg})
	}
	join := func(ls ...string) []byte { return []byte(strings.Join(ls, "\n") + "\n") }
	cases := []struct {
		name string
		a, b []byte
		want []string
	}{
		{"sorted and deduplicated", join(l(0, "c"), l(2, "a2")), join(l(0, "c"), l(1, "b1"), l(3, "b3")),
			[]string{l(0, "c"), l(1, "b1"), l(2, "a2"), l(3, "b3")}},
		{"equal times keep the side order", join(l(1, "a")), join(l(1, "b")), []string{l(1, "a"), l(1, "b")}},
		{"one side empty", nil, join(l(2, "y"), l(1, "x")), []string{l(1, "x"), l(2, "y")}},
		{"blank lines and surrounding space dropped", []byte("\n  " + l(1, "x") + "  \n\n"), join(l(1, "x")), []string{l(1, "x")}},
		{"unparsable lines keep raw order", join(l(2, "late"), "{cut off"), join(l(1, "early")),
			[]string{l(2, "late"), "{cut off", l(1, "early")}},
	}
	for _, c := range cases {
		got := strings.Split(strings.TrimSuffix(string(unionLines(c.a, c.b)), "\n"), "\n")
		if !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}
