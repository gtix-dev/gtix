package monitor

import (
	"fmt"
	"math/rand"
	"testing"
	"time"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// benchStore is a plain store of n generated tickets with logs (fixed seed): epics of 40,
// dependency chains inside them, scopes, milestones, a third closed, some in progress and
// in review, with recent activity so the activity and insights panels have content.
func benchStore(b *testing.B, n int) *store.Store {
	b.Helper()
	s, _, err := store.InitWith(store.InitOptions{Dir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	r := rand.New(rand.NewSource(1))
	now := time.Now().UTC().Truncate(time.Millisecond)
	err = s.Mutate("bench", func() error {
		for i := range n {
			created := now.Add(-time.Duration(n-i) * time.Minute)
			t := &ticket.Ticket{ID: fmt.Sprintf("gt-%06x", i), Title: fmt.Sprintf("Ticket %d: do the thing", i), Status: ticket.Open,
				Type: "task", Priority: r.Intn(5), Created: created, Updated: created, Scope: fmt.Sprintf("feature-%d", i%12),
				Labels: []string{fmt.Sprintf("m%d", 1+r.Intn(5))}}
			if i%40 == 0 {
				t.Type = "epic"
			} else {
				t.Parent = fmt.Sprintf("gt-%06x", i/40*40)
				if i%40 > 1 && r.Intn(3) > 0 {
					t.Deps = []string{fmt.Sprintf("gt-%06x", i-1)}
				}
			}
			var log []ticket.Entry
			switch x := r.Intn(100); {
			case x < 33:
				t.Status, t.Assignee, t.Reviewer = ticket.Closed, "bob", "carol"
				t.ClosedAt = created.Add(time.Duration(1+r.Intn(72)) * time.Hour)
				if t.ClosedAt.After(now) {
					t.ClosedAt = now
				}
				t.Updated = t.ClosedAt
				log = append(log,
					ticket.Entry{TS: created.Add(time.Minute), Ticket: t.ID, Actor: "bob", Kind: ticket.KindStatus, From: ticket.Open, To: ticket.InProgress},
					ticket.Entry{TS: t.ClosedAt, Ticket: t.ID, Actor: "carol", Kind: ticket.KindReview, From: ticket.InReview, To: ticket.Closed})
			case x < 38:
				t.Status, t.Assignee = ticket.InProgress, fmt.Sprintf("agent-%d", r.Intn(8))
				log = append(log, ticket.Entry{TS: created.Add(time.Minute), Ticket: t.ID, Actor: t.Assignee, Kind: ticket.KindStatus, From: ticket.Open, To: ticket.InProgress},
					ticket.Entry{TS: created.Add(2 * time.Minute), Ticket: t.ID, Actor: t.Assignee, Kind: "progress", Msg: "halfway there"})
			case x < 41:
				t.Status, t.Assignee = ticket.InReview, "alice"
				log = append(log, ticket.Entry{TS: created.Add(time.Minute), Ticket: t.ID, Actor: "alice", Kind: ticket.KindStatus, From: ticket.InProgress, To: ticket.InReview})
			}
			if err := s.Put(t); err != nil {
				return err
			}
			if err := s.Append(ticket.Entry{TS: created, Ticket: t.ID, Actor: "alice", Kind: ticket.KindCreate, Msg: t.Title}); err != nil {
				return err
			}
			for _, e := range log {
				if err := s.Append(e); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	return s
}

// BenchmarkFrame builds one dashboard frame of a 10k-ticket store: the first frame (store
// read from scratch, analysis, render), a refresh with nothing changed (what the monitor
// does every interval: cached reload, analysis, render), and the render alone.
func BenchmarkFrame(b *testing.B) {
	const n, w, h = 10_000, 200, 60
	s := benchStore(b, n)
	b.Run("first", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if _, err := Frame(s, Options{}, w, h, ""); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("refresh", func(b *testing.B) {
		m := newModel(s, Options{})
		m.w, m.h = w, h
		var err error
		if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
				b.Fatal(err)
			}
			_ = m.View()
		}
	})
	b.Run("key-tabbed", func(b *testing.B) { // j on the small board, and the frame after it
		m := newModel(s, Options{})
		m.w, m.h = 60, 20
		var err error
		if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
			b.Fatal(err)
		}
		_ = m.View()
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			m.Update(runeKey('j'))
			_ = m.View()
		}
	})
	b.Run("view", func(b *testing.B) {
		m := newModel(s, Options{})
		m.w, m.h = w, h
		var err error
		if m.d, err = load(s, m.l, m.o, m.prefs); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			_ = m.View()
		}
	})
}
