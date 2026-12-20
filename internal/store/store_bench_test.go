package store

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

const benchTickets = 10_000

// writeBenchStore fills root/tickets with n generated tickets and their logs (fixed seed),
// writing the files directly: what a store looks like after months of work, without paying
// for n commits.
func writeBenchStore(b *testing.B, root string, n int) {
	b.Helper()
	r := rand.New(rand.NewSource(1))
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	dir := filepath.Join(root, "tickets")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		b.Fatal(err)
	}
	for i := range n {
		created := now.Add(-time.Duration(n-i) * 7 * time.Minute)
		t := &ticket.Ticket{ID: fmt.Sprintf("gt-%06x", i), Title: fmt.Sprintf("Ticket %d: do the thing", i), Status: ticket.Open,
			Type: "task", Priority: r.Intn(5), Created: created, Updated: created, Scope: fmt.Sprintf("feature-%d", i%12),
			Labels: []string{fmt.Sprintf("m%d", 1+r.Intn(5))}, Description: "Some description\n\nwith two paragraphs."}
		if i%40 == 0 {
			t.Type = "epic"
		} else {
			t.Parent = fmt.Sprintf("gt-%06x", i/40*40)
			if i%40 > 1 && r.Intn(3) > 0 {
				t.Deps = []string{fmt.Sprintf("gt-%06x", i-1)}
			}
		}
		log := []ticket.Entry{{TS: created, Ticket: t.ID, Actor: "alice", Branch: "main", Kind: ticket.KindCreate, Msg: t.Title}}
		if r.Intn(3) == 0 {
			t.Status, t.Assignee = ticket.Closed, "bob"
			t.ClosedAt = created.Add(time.Duration(1+r.Intn(72)) * time.Hour)
			t.Updated = t.ClosedAt
			log = append(log,
				ticket.Entry{TS: created.Add(time.Hour), Ticket: t.ID, Actor: "bob", Kind: ticket.KindStatus, From: ticket.Open, To: ticket.InProgress, Commit: "0123456789abcdef0123456789abcdef01234567"},
				ticket.Entry{TS: created.Add(2 * time.Hour), Ticket: t.ID, Actor: "bob", Kind: "progress", Msg: "halfway there"},
				ticket.Entry{TS: t.ClosedAt, Ticket: t.ID, Actor: "carol", Kind: ticket.KindReview, From: ticket.InReview, To: ticket.Closed})
		}
		md, err := t.Render()
		if err != nil {
			b.Fatal(err)
		}
		var jl []byte
		for _, e := range log {
			line, _ := json.Marshal(e)
			jl = append(append(jl, line...), '\n')
		}
		if err := os.WriteFile(filepath.Join(dir, t.ID+".md"), md, 0o644); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, t.ID+".jsonl"), jl, 0o644); err != nil {
			b.Fatal(err)
		}
	}
}

// benchPlainStore is a plain store (no git) of n tickets.
func benchPlainStore(b *testing.B, n int) *Store {
	b.Helper()
	s, _, err := InitWith(InitOptions{Dir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	writeBenchStore(b, s.Root, n)
	return s
}

// benchGitStore is a git store of n tickets: a checkout of the ticket branch with all of
// them committed, as GTIX_DIR opens it (no code repository around it). Automatic gc and
// maintenance are off: they run in the background and would race the TempDir cleanup.
func benchGitStore(b *testing.B, n int) *Store {
	b.Helper()
	cfg := filepath.Join(b.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, []byte("[user]\n\tname = bench\n\temail = bench@example.invalid\n[commit]\n\tgpgsign = false\n[gc]\n\tauto = 0\n[maintenance]\n\tauto = false\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	b.Setenv("GIT_CONFIG_GLOBAL", cfg)
	b.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	b.Setenv("GTIX_DIR", "")
	b.Setenv(DeferEnv, "")
	root := b.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", DefaultBranch}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			b.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	s := &Store{Root: root, Git: true, Branch: DefaultBranch}
	writeBenchStore(b, root, n)
	if err := s.setUp(); err != nil { // writes the branch files and commits everything
		b.Fatal(err)
	}
	return s
}

// BenchmarkLoad reads a snapshot of a 10k-ticket store, as every command and every monitor
// refresh does: from scratch, again with nothing changed (the Loader's cache), and again
// after one ticket changed.
func BenchmarkLoad(b *testing.B) {
	s := benchPlainStore(b, benchTickets)
	b.Run("cold", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			sn, err := (&Loader{S: s}).Load()
			if err != nil || len(sn.Tickets) != benchTickets {
				b.Fatal(err, len(sn.Tickets))
			}
		}
	})
	b.Run("unchanged", func(b *testing.B) {
		l := &Loader{S: s}
		if _, err := l.Load(); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := l.Load(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("one-changed", func(b *testing.B) {
		l := &Loader{S: s}
		if _, err := l.Load(); err != nil {
			b.Fatal(err)
		}
		md := s.path("gt-000100", ".md")
		at := time.Now()
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			b.StopTimer()
			at = at.Add(time.Second) // a new mtime: the cache must read the file again
			if err := os.Chtimes(md, at, at); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
			if _, err := l.Load(); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// mutateOne changes one ticket and appends to its log, as gtix update does.
func mutateOne(b *testing.B, s *Store, i int) {
	id := fmt.Sprintf("gt-%06x", (i*7919)%benchTickets)
	err := s.Mutate("gtix: update "+id+" by bench", func() error {
		t, err := s.Get(id)
		if err != nil {
			return err
		}
		t.Priority = (t.Priority + 1) % 5
		t.Updated = t.Updated.Add(time.Second)
		if err := s.Put(t); err != nil {
			return err
		}
		return s.Append(ticket.Entry{TS: t.Updated, Ticket: id, Actor: "bench", Kind: ticket.KindUpdate, Msg: "changed priority"})
	})
	if err != nil {
		b.Fatal(err)
	}
}

// BenchmarkMutate changes one ticket of a 10k-ticket store: files only (plain store), and
// with the commit a git store makes for every change.
func BenchmarkMutate(b *testing.B) {
	b.Run("plain", func(b *testing.B) {
		s := benchPlainStore(b, benchTickets)
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			mutateOne(b, s, i)
		}
	})
	b.Run("git", func(b *testing.B) {
		s := benchGitStore(b, benchTickets)
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			mutateOne(b, s, i)
		}
	})
}
