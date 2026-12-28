package monitor

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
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
	if v := ansi.Strip(m.View()); !strings.Contains(v, "gtix proj  ") || !strings.Contains(v, "Only task") {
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

// Short ids on the Settings screen are the store's: switching on asks first (esc cancels,
// enter runs gtix ids short --yes), switching off runs gtix ids long at once; neither is saved
// in git config.
func TestMonitorShortIDsSetting(t *testing.T) {
	now := time.Now()
	f := &fakeBackend{sn: &store.Snapshot{Tickets: []*ticket.Ticket{{ID: "a", Title: "Only task", Status: ticket.Open, Type: ticket.TypeTask, Priority: 2, Created: now, Updated: now}}},
		at: storePlace{Git: true, Repo: "/src/proj", Branch: "gtix"}}
	var ran []string
	var saved []string
	m := newModel(nil, Options{Interval: time.Hour, Act: func(args ...string) (ActResult, error) {
		ran = append(ran, strings.Join(args, " "))
		if args[1] == "short" {
			f.at.Short = true
			return ActResult{Out: "1 of 1 ticket get ids of 4 hex digits\nshort ids: on, 1 ticket renamed\n"}, nil
		}
		f.at.Short = false
		return ActResult{}, nil
	}, Save: func(k, v string) error { saved = append(saved, k); return nil }})
	m.b = f
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 40})
	m.openSettings()
	i := slices.IndexFunc(settings, func(s setting) bool { return s.key == "shortIDs" })
	for range i {
		m.Update(keyNamed("j"))
	}
	if v := ansi.Strip(m.View()); !strings.Contains(v, "Short ids (this store)") {
		t.Fatalf("no row:\n%s", v)
	}
	run := func(k tea.KeyMsg) {
		if _, cmd := m.Update(k); cmd != nil {
			m.Update(cmd())
		}
	}
	run(keyNamed("enter"))
	if v := ansi.Strip(m.View()); m.act.ask == nil || !strings.Contains(v, "enter confirms") || len(ran) != 0 {
		t.Fatalf("not asked: ran %v\n%s", ran, v)
	}
	for _, w := range []int{40, 80, 100, 150} { // how to answer is never what is cut off
		m.Update(tea.WindowSizeMsg{Width: w, Height: 40})
		if v := ansi.Strip(m.View()); !strings.Contains(v, "enter confirms · esc cancels") {
			t.Fatalf("no telling how to answer at width %d:\n%s", w, v)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 40})
	for _, k := range []string{"n", "q"} {
		run(keyNamed(k))
		if m.act.ask != nil || len(ran) != 0 || !m.set.on {
			t.Fatalf("%s: ran %v, settings %v", k, ran, m.set.on)
		}
		run(keyNamed("enter"))
	}
	run(keyNamed("x")) // typing does nothing here
	if m.act.ask.input != "" {
		t.Fatalf("typed into a confirmation: %q", m.act.ask.input)
	}
	run(tea.KeyMsg{Type: tea.KeyEsc})
	if m.act.ask != nil || len(ran) != 0 || !m.set.on {
		t.Fatalf("esc: ran %v, settings %v", ran, m.set.on)
	}
	run(keyNamed("enter"))
	run(tea.KeyMsg{Type: tea.KeyEnter})
	if len(ran) != 1 || ran[0] != "ids short --yes" || !strings.Contains(ansi.Strip(m.View()), "short ids: on, 1 ticket renamed") {
		t.Fatalf("enter: ran %v\n%s", ran, ansi.Strip(m.View()))
	}
	if m.current(settings[i]) != "on" {
		t.Fatal("the row does not show on")
	}
	run(keyNamed("enter"))
	if len(ran) != 2 || ran[1] != "ids long" || m.act.ask != nil || m.current(settings[i]) != "off" {
		t.Fatalf("off: ran %v", ran)
	}
	if len(saved) != 0 || slices.Contains(SettingKeys(), "shortIDs") {
		t.Fatalf("saved in git config: %v", saved)
	}
	var o Options // git config cannot set it
	if err := ApplySettings(&o, func(k string) (string, bool) { return "on", k == "shortIDs" }, func(string) bool { return false }); err != nil {
		t.Fatalf("read from git config: %v", err)
	}
}
