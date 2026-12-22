package monitor

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// fakeBackend is a store in memory: what the monitor reads, and what it asked of it.
type fakeBackend struct {
	sn             *store.Snapshot
	status         store.SyncStatus
	at             storePlace
	commits, syncs int
}

func (f *fakeBackend) Load() (*store.Snapshot, error) { return f.sn, nil }
func (f *fakeBackend) Status() store.SyncStatus       { return f.status }
func (f *fakeBackend) Commit() (int, error)           { f.commits++; return 2, nil }
func (f *fakeBackend) Sync() (store.SyncResult, error) {
	f.syncs++
	return store.SyncResult{Pulled: 1}, nil
}
func (f *fakeBackend) Place() storePlace { return f.at }

// The monitor runs on any backend: it loads, draws where the store is, and s commits (no
// remote) or syncs (a remote) through it; a store without git is never synced.
func TestMonitorOnABackend(t *testing.T) {
	now := time.Now()
	f := &fakeBackend{sn: &store.Snapshot{Tickets: []*ticket.Ticket{{ID: "a", Title: "Only task", Status: ticket.Open, Type: ticket.TypeTask, Priority: 2, Created: now, Updated: now}}},
		at: storePlace{Git: true, Repo: "/src/proj", Branch: "gtix"}}
	m := newModel(nil, Options{Interval: time.Hour})
	m.b = f
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.w, m.h = 140, 40
	if v := ansi.Strip(m.View()); !strings.Contains(v, "proj · branch gtix") || !strings.Contains(v, "Only task") {
		t.Fatalf("the board does not show the backend:\n%s", v)
	}
	if cmd := m.syncNow(true); cmd == nil {
		t.Fatal("no commit without a remote")
	} else if msg, ok := cmd().(syncDoneMsg); !ok || !msg.local || msg.committed != 2 || f.commits != 1 || f.syncs != 0 {
		t.Fatalf("commit: %+v, %d commits, %d syncs", msg, f.commits, f.syncs)
	}
	m.sync.running = false
	f.status.Remote = true
	m.reload()
	if cmd := m.syncNow(true); cmd == nil {
		t.Fatal("no sync with a remote")
	} else if msg, ok := cmd().(syncDoneMsg); !ok || msg.res.Pulled != 1 || f.syncs != 1 {
		t.Fatalf("sync: %+v, %d syncs", msg, f.syncs)
	}
	m.sync.running = false
	f.at.Git = false
	if m.syncNow(true) != nil {
		t.Fatal("a store without git was synced")
	}
}
