package monitor

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// A newer release the update check knows of: a footer button first, which, as U, says how to
// get it; the cache is asked at most once a minute; without a check nothing changes.
func TestNewerReleaseInTheFooter(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	newer, asked := "", 0
	o := Options{clock: func() time.Time { return now }, Newer: func() string { asked++; return newer }}
	m := loaded(t, fixture(t), o, 140, 40)
	footer := func() string { v := strings.Split(ansi.Strip(m.View()), "\n"); return v[len(v)-1] }
	m.reload() // the first read, as Run makes it
	if strings.Contains(footer(), "⬆") || asked != 1 {
		t.Fatalf("no newer release, yet: %q", footer())
	}
	newer = "v0.3.0"
	m.reload() // within the minute: not asked again
	if strings.Contains(footer(), "⬆") {
		t.Fatalf("asked again within a minute (%d): %q", asked, footer())
	}
	now = now.Add(time.Minute)
	m.reload()
	if !strings.HasPrefix(footer(), "[⬆ v0.3.0]") {
		t.Fatalf("the footer does not start with the newer release: %q", footer())
	}
	m.Update(runeKey('U'))
	if !strings.Contains(footer(), "gtix v0.3.0 is available") || !strings.Contains(footer(), "gtix upgrade") {
		t.Fatalf("U does not say how to update: %q", footer())
	}
	m.Update(tea.MouseMsg{X: 2, Y: 39, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}) // the button: as U
	if !strings.Contains(footer(), "gtix v0.3.0 is available") {
		t.Fatalf("the button does not say how to update: %q", footer())
	}

	m.Update(runeKey('i')) // Insights: the same button, the same key
	if !strings.HasPrefix(footer(), "[⬆ v0.3.0]") {
		t.Fatalf("Insights has no newer-release button: %q", footer())
	}
	m.chrome.note = ""
	m.Update(runeKey('U'))
	if !strings.Contains(footer(), "gtix v0.3.0 is available") {
		t.Fatalf("U on Insights does nothing: %q", footer())
	}
	m.Update(runeKey('i'))
	for _, w := range []int{40, 48} { // a phone keeps back and quit; the button gives way
		m.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		m.chrome.note = ""
		if f := footer(); strings.Contains(f, "⬆") || !strings.Contains(f, "[q]") {
			t.Fatalf("at %d columns: %q", w, f)
		}
	}

	m = loaded(t, fixture(t), Options{}, 140, 40) // no check: no button, U does nothing
	m.Update(runeKey('U'))
	if strings.Contains(footer(), "⬆") || strings.Contains(footer(), "available") {
		t.Fatalf("without an update check: %q", footer())
	}
}

// U, then U again, upgrades in the background; any other key between them cancels; a failure
// says why and U can try again; once done, the button goes, also when the cache is read again.
func TestUpgradeFromTheMonitor(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	ran := 0
	var fail error
	o := Options{clock: func() time.Time { return now }, Newer: func() string { return "v0.3.0" },
		Upgrade: func(context.Context) (string, error) {
			ran++
			return "gtix upgraded from v0.2.0 to v0.3.0 (signature and checksum verified): /x/gtix", fail
		}}
	m := loaded(t, fixture(t), o, 140, 40)
	m.reload()
	footer := func() string { v := strings.Split(ansi.Strip(m.View()), "\n"); return v[len(v)-1] }
	press := func(r rune) {
		t.Helper()
		now = now.Add(time.Second) // a person's pace
		_, cmd := m.Update(runeKey(r))
		for cmd != nil { // run what the key started, as Bubble Tea would
			msg := cmd()
			if _, ok := msg.(upgradeDoneMsg); !ok {
				break
			}
			_, cmd = m.Update(msg)
		}
	}
	press('U')
	if ran != 0 || !strings.Contains(footer(), "U again: upgrade gtix to v0.3.0") {
		t.Fatalf("a first U: ran %d, %q", ran, footer())
	}
	press('j') // another key: not now
	press('U')
	if ran != 0 {
		t.Fatal("U, another key, U upgraded")
	}
	now = now.Add(time.Hour) // too late for the second
	press('U')
	if ran != 0 {
		t.Fatal("a U long after the first upgraded")
	}
	press('j') // (that U asked again)
	fail = errors.New("signature: does not verify")
	press('U')
	press('U')
	if ran != 1 || m.chrome.pop == nil || !strings.Contains(strings.Join(m.chrome.pop.lines, " "), "does not verify") {
		t.Fatalf("a failed upgrade: ran %d, popup %v", ran, m.chrome.pop)
	}
	press('x') // closes the popup
	fail = nil
	m.Update(runeKey('U')) // a double click on the button: too quick to be meant
	if _, cmd := m.Update(runeKey('U')); cmd != nil || ran != 1 || !strings.Contains(footer(), "U again") {
		t.Fatalf("a double click upgraded, or stopped asking: ran %d, %q", ran, footer())
	}
	now = now.Add(time.Second)
	m.Update(tea.MouseMsg{X: 70, Y: 10, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown}) // a scroll: not now
	press('U')
	if ran != 1 || !strings.Contains(footer(), "U again") {
		t.Fatalf("U after a scroll did not ask again: ran %d, %q", ran, footer())
	}
	// while it runs: q does not quit (ctrl+c would)
	now = now.Add(time.Second)
	_, run := m.Update(runeKey('U'))
	if run == nil {
		t.Fatal("U U did not start the upgrade")
	}
	for _, r := range "qq" {
		if _, cmd := m.Update(runeKey(r)); cmd != nil {
			t.Fatal("q quit during the upgrade")
		}
	}
	if !strings.Contains(footer(), "quit when it is done") {
		t.Fatalf("q during the upgrade: %q", footer())
	}
	m.Update(run())
	if ran != 2 || !strings.Contains(footer(), "quit and start gtix monitor again") || strings.Contains(footer(), "⬆") {
		t.Fatalf("after the upgrade: ran %d, %q", ran, footer())
	}
	now = now.Add(time.Hour)
	m.reload()
	press('U')
	if strings.Contains(footer(), "⬆") || ran != 2 {
		t.Fatalf("the button came back, or U upgraded again: %q", footer())
	}
}

// U with no newer release known: it says so; U again asks now, and says the release is the
// latest, or shows the newer one's button; a development build says it has no check.
func TestCheckFromTheMonitor(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	asked, answer := 0, ""
	var fail error
	o := Options{Version: "v0.3.0", clock: func() time.Time { return now }, Newer: func() string { return "" },
		Check: func(context.Context) (string, error) { asked++; return answer, fail }}
	m := loaded(t, fixture(t), o, 140, 40)
	m.reload()
	footer := func() string { v := strings.Split(ansi.Strip(m.View()), "\n"); return v[len(v)-1] }
	press := func(r rune) {
		t.Helper()
		now = now.Add(time.Second)
		_, cmd := m.Update(runeKey(r))
		if cmd != nil {
			m.Update(cmd())
		}
	}
	press('U')
	if asked != 0 || !strings.Contains(footer(), "gtix v0.3.0: no newer release known") || !strings.Contains(footer(), "U again checks now") {
		t.Fatalf("a first U: asked %d, %q", asked, footer())
	}
	press('U')
	if asked != 1 || !strings.Contains(footer(), "gtix v0.3.0 is the latest release") {
		t.Fatalf("U U: asked %d, %q", asked, footer())
	}
	// while it asks, q still quits (nothing is being replaced); another key cancels a first U
	now = now.Add(time.Second)
	m.Update(runeKey('U'))
	now = now.Add(time.Second)
	_, ask := m.Update(runeKey('U'))
	if ask == nil || !strings.Contains(footer(), "asking for the latest release") {
		t.Fatalf("U U did not ask: %q", footer())
	}
	m.Update(runeKey('q'))
	if _, cmd := m.Update(runeKey('q')); cmd == nil {
		t.Fatalf("q q did not quit during a check: %q", footer())
	}
	m.Update(ask())
	press('U')
	press('j')
	press('U')
	if asked != 2 || !strings.Contains(footer(), "U again checks now") {
		t.Fatalf("U, another key, U asked: %d, %q", asked, footer())
	}
	press('j')
	fail = errors.New("dial tcp: no route")
	press('U')
	press('U')
	if asked != 3 || !strings.Contains(footer(), "no answer about the latest release: dial tcp") {
		t.Fatalf("a failed check: %q", footer())
	}
	fail, answer = nil, "v0.4.0"
	press('U')
	press('U')
	if !strings.HasPrefix(footer(), "[⬆ v0.4.0]") || !strings.Contains(footer(), "gtix v0.4.0 is available") {
		t.Fatalf("a newer release found: %q", footer())
	}
	now = now.Add(time.Hour)
	m.reload() // the cache knows nothing of it (the daily check is off): the button stays
	if !strings.HasPrefix(footer(), "[⬆ v0.4.0]") {
		t.Fatalf("the button went with a reload: %q", footer())
	}

	m = loaded(t, fixture(t), Options{Version: "v0.3.1-0.2026-abc"}, 140, 40) // no check
	press('U')
	if !strings.Contains(footer(), "not a release build, so no update check") {
		t.Fatalf("a development build: %q", footer())
	}
}
