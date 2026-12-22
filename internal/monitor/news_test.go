package monitor

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/digest"
	"gtix.dev/internal/store"
)

// A periodic sync that brings something for the user only says so in the header; the next s
// opens a popup with it. An s that brings nothing for the user opens no popup.
func TestSyncNewsForMeWaitsForS(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 200, 50)
	mine := digest.Change{Ticket: "gt-9", Title: "login", Kind: digest.ChangeRejected, Text: "rejected by ann: tests", ForMe: true}
	other := digest.Change{Ticket: "gt-8", Title: "docs", Kind: digest.ChangeNew, Text: "new task P2 by ann"}

	m.Update(syncDoneMsg{res: store.SyncResult{Pulled: 2, Changes: []digest.Change{mine, other}}})
	if m.chrome.pop != nil {
		t.Fatal("a periodic sync opened a popup")
	}
	if h := ansi.Strip(m.sync.shown.msg); !strings.Contains(h, "pulled 2, pushed 0 commit(s) · 1 for you, s lists them") {
		t.Fatalf("header %q", h)
	}
	m.Update(syncDoneMsg{res: store.SyncResult{}}) // a quiet periodic sync keeps the hint
	if h := ansi.Strip(m.sync.shown.msg); !strings.Contains(h, "1 for you") {
		t.Fatalf("the hint went away: %q", h)
	}

	m.Update(syncDoneMsg{res: store.SyncResult{}, asked: true})
	if m.chrome.pop == nil {
		t.Fatal("s did not list what came in for the user")
	}
	v := ansi.Strip(m.View())
	for _, want := range []string{"for you, from the sync (1)", "gt-9  rejected by ann: tests  · login", "and 1 other change(s), not for you"} {
		if !strings.Contains(v, want) {
			t.Errorf("popup lacks %q:\n%s", want, v)
		}
	}

	m.chrome.pop = nil
	m.Update(syncDoneMsg{res: store.SyncResult{Pulled: 1, Changes: []digest.Change{other}}, asked: true})
	if m.chrome.pop != nil {
		t.Fatal("an s with nothing for the user opened a popup")
	}
	if h := ansi.Strip(m.sync.shown.msg); h != "pulled 1, pushed 0 commit(s)" {
		t.Fatalf("header %q", h)
	}
}

// On a small screen the popup still shows the first thing for the user: long lines are cut
// to one line each and the rest is only counted.
func TestSyncNewsPopupFitsASmallScreen(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 80, 24)
	long := strings.Repeat("very long reason ", 8)
	var cs []digest.Change
	for i := range 8 {
		cs = append(cs, digest.Change{Ticket: fmt.Sprintf("gt-%d", i), Title: long, Text: "rejected by ann: " + long, ForMe: true},
			digest.Change{Ticket: fmt.Sprintf("gt-o%d", i), Title: long, Text: "new " + long})
	}
	m.Update(syncDoneMsg{res: store.SyncResult{Pulled: 9, Changes: cs}, asked: true})
	v := ansi.Strip(m.View())
	for _, want := range []string{"for you, from the sync (8)", "gt-0  rejected by ann", "gt-7  rejected", "and 8 other change(s), not for you", "any key or tap closes this"} {
		if !strings.Contains(v, want) {
			t.Errorf("popup lacks %q:\n%s", want, v)
		}
	}
}

// Syncs started with s do not add periodic timers: a timer from before the latest sync
// does nothing, so there is one periodic sync however often s is pressed.
func TestOnePeriodicSyncTimer(t *testing.T) {
	m := &model{o: Options{SyncEvery: time.Minute}}
	m.sync.gen = 3
	if _, cmd := m.Update(syncTickMsg(2)); cmd != nil {
		t.Fatal("an old timer started a sync")
	}
}
