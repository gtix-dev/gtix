package monitor

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// s in a store without a remote commits the changes the actions left pending, in one
// commit named after them, and the header stops counting them.
func TestSyncWithoutRemoteCommitsPending(t *testing.T) {
	isolatedRepo(t)
	s, _, err := store.InitWith(store.InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tk := &ticket.Ticket{ID: "gt-1", Title: "Pending work", Status: ticket.InReview, Type: "task", Priority: 2, Created: now, Updated: now}
	if err := s.Mutate("create gt-1", func() error { return s.Put(tk) }); err != nil {
		t.Fatal(err)
	}
	t.Setenv(store.DeferEnv, "1")
	if err := s.Mutate("approve gt-1", func() error {
		tk.Status = ticket.Closed
		return s.Put(tk)
	}); err != nil {
		t.Fatal(err)
	}
	if p := s.Pending(); len(p) != 1 {
		t.Fatalf("pending %v", p)
	}
	head := gitIn(t, s.Root, "rev-parse", "HEAD")

	m := loaded(t, s, Options{}, 200, 50)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "no remote") || !strings.Contains(v, "✎ 1 to commit (s)") {
		t.Fatalf("header does not count the pending change:\n%s", firstLine(v))
	}
	if _, quit := m.Update(runeKey('q')); quit != nil || !strings.Contains(m.chrome.note, "1 change(s) not committed yet") {
		t.Fatalf("q with a change pending quit at once: note %q", m.chrome.note)
	}
	_, cmd := m.Update(runeKey('s'))
	if cmd == nil || !m.sync.running || !strings.Contains(m.sync.shown.msg, "committing…") {
		t.Fatalf("s: cmd %v syncing %v msg %q", cmd, m.sync.running, m.sync.shown.msg)
	}
	if _, again := m.Update(runeKey('s')); again != nil {
		t.Fatal("a second s while the first runs started another")
	}
	msg := cmd()
	if d, ok := msg.(syncDoneMsg); !ok || !d.local || d.committed != 1 || d.err != nil || !d.asked {
		t.Fatalf("sync message %+v", msg)
	}
	m.Update(msg)
	if m.sync.running || !strings.Contains(m.chrome.note, "committed 1 change(s) · no remote to push to") {
		t.Fatalf("after s: syncing %v note %q", m.sync.running, m.chrome.note)
	}
	if v := ansi.Strip(m.View()); strings.Contains(firstLine(v), "✎") {
		t.Fatalf("header still counts uncommitted changes:\n%s", firstLine(v))
	}
	if p := s.Pending(); len(p) != 0 {
		t.Fatalf("still pending: %v", p)
	}
	if st := gitIn(t, s.Root, "status", "--porcelain"); st != "" {
		t.Fatalf("store not clean after s:\n%s", st)
	}
	if subj := gitIn(t, s.Root, "log", "-1", "--format=%s"); subj != "approve gt-1" || gitIn(t, s.Root, "rev-parse", "HEAD~1") != head {
		t.Fatalf("expected one commit named after the pending change, got %q", subj)
	}

	_, cmd = m.Update(runeKey('s')) // nothing left: says so, instead of "committed 0"
	m.Update(cmd())
	if !strings.Contains(m.chrome.note, "nothing to commit") {
		t.Fatalf("s with nothing pending: %q", m.chrome.note)
	}
	if _, quit := m.Update(runeKey('q')); quit != nil || !strings.Contains(m.chrome.note, "again to quit") {
		t.Fatalf("one q quit, or did not say how: %q", m.chrome.note)
	}
	if _, quit := m.Update(runeKey('q')); quit == nil {
		t.Fatal("q q with nothing pending did not quit")
	} else if _, ok := quit().(tea.QuitMsg); !ok {
		t.Fatal("q returned something else than quit")
	}
}

// A plain store has nothing to sync: s does nothing, and starting the monitor with a sync
// period still schedules its reloads.
func TestSyncInPlainStoreAndTicks(t *testing.T) {
	m := loaded(t, fixture(t), Options{SyncEvery: time.Minute}, 160, 40)
	if _, cmd := m.Update(runeKey('s')); cmd != nil || m.sync.running {
		t.Fatalf("s in a plain store: %v syncing %v", cmd, m.sync.running)
	}
	if m.Init() == nil {
		t.Fatal("Init scheduled nothing")
	}
	if msg := tick(time.Millisecond)(); func() bool { _, ok := msg.(tickMsg); return !ok }() {
		t.Fatalf("tick sent %T", msg)
	}
	if _, cmd := m.Update(tickMsg(time.Now())); cmd == nil {
		t.Fatal("a reload did not schedule the next one")
	}
}

// With a remote, s commits the pending changes and pushes them in the same sync, and says
// how much it exchanged.
func TestSyncWithRemotePushesPending(t *testing.T) {
	repo := isolatedRepo(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitIn(t, filepath.Dir(remote), "init", "-q", "--bare", remote)
	gitIn(t, repo, "remote", "add", "origin", remote)
	gitIn(t, repo, "push", "-q", "origin", "HEAD")
	s, _, err := store.InitWith(store.InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	t.Setenv(store.DeferEnv, "1")
	if err := s.Mutate("create gt-1", func() error {
		return s.Put(&ticket.Ticket{ID: "gt-1", Title: "Shared", Status: ticket.Open, Type: "task", Created: now, Updated: now})
	}); err != nil {
		t.Fatal(err)
	}
	m := loaded(t, s, Options{}, 200, 50)
	if v := firstLine(ansi.Strip(m.View())); !strings.Contains(v, "✎ 1 to commit (s)") || strings.Contains(v, "no remote") {
		t.Fatalf("header: %s", v)
	}
	_, cmd := m.Update(runeKey('s'))
	if cmd == nil || !strings.Contains(m.sync.shown.msg, "syncing…") {
		t.Fatalf("s: cmd %v msg %q", cmd, m.sync.shown.msg)
	}
	msg := cmd()
	if d, ok := msg.(syncDoneMsg); !ok || d.err != nil || d.local || d.res.Pushed == 0 {
		t.Fatalf("sync message %+v", msg)
	}
	m.Update(msg)
	v := firstLine(ansi.Strip(m.View()))
	if strings.Contains(v, "✎") || !strings.Contains(v, "pushed") || m.sync.shown.at.IsZero() {
		t.Fatalf("after s: %s", v)
	}
	if got := gitIn(t, remote, "log", "-1", "--format=%s", store.DefaultBranch); got != "create gt-1" {
		t.Fatalf("remote has %q", got)
	}
}
