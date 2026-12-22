package monitor

import (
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
