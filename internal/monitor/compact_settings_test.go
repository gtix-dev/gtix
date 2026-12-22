package monitor

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// One setting per line; the selected one's hint, once, under the list.
func TestSettingsOneLineEach(t *testing.T) {
	m := loaded(t, fixture(t), Options{}, 110, 24)
	m.openSettings()
	m.Update(runeKey('j'))
	view := ansi.Strip(m.View())
	lines := strings.Split(view, "\n")
	at := map[string]int{}
	for i, l := range lines {
		for _, s := range settings {
			if strings.Contains(l, s.label) {
				at[s.label] = i
			}
		}
	}
	for i := 1; i < len(settings); i++ {
		if at[settings[i].label] != at[settings[i-1].label]+1 {
			t.Fatalf("%q is not on the line after %q:\n%s", settings[i].label, settings[i-1].label, view)
		}
	}
	if strings.Count(view, settings[1].hint) != 1 || strings.Contains(view, settings[0].hint) {
		t.Fatalf("not only the selected setting's hint:\n%s", view)
	}
	if !strings.Contains(lines[at["Update check"]], "on   off") {
		t.Fatalf("no Update check setting:\n%s", view)
	}
}

// The update check's setting: kept as gtix.updateCheck; off, the ⬆ button goes.
func TestUpdateCheckSetting(t *testing.T) {
	if ConfigName("updateCheck") != "gtix.updateCheck" || ConfigName("stale") != "gtix.monitor.stale" {
		t.Fatal(ConfigName("updateCheck"), ConfigName("stale"))
	}
	o := Options{}
	if err := ApplySettings(&o, func(k string) (string, bool) { return "false", k == "updateCheck" }, func(string) bool { return false }); err != nil || !o.NoUpdateCheck {
		t.Fatalf("git config's false: %v, %v", err, o.NoUpdateCheck)
	}
	for _, bad := range []string{"maybe", "2"} { // not a switch: skipped, the check stays on
		o := Options{}
		if err := ApplySettings(&o, func(k string) (string, bool) { return bad, k == "updateCheck" }, func(string) bool { return false }); err == nil || o.NoUpdateCheck {
			t.Fatalf("%q: %v, off %v", bad, err, o.NoUpdateCheck)
		}
	}
	saved := map[string]string{}
	m := loaded(t, fixture(t), Options{Newer: func() string { return "v9.0.0" }, Save: func(k, v string) error { saved[k] = v; return nil }}, 140, 30)
	m.reload()
	footer := func() string { v := strings.Split(ansi.Strip(m.View()), "\n"); return v[len(v)-1] }
	if !strings.HasPrefix(footer(), "[⬆ v9.0.0]") {
		t.Fatalf("no button: %q", footer())
	}
	m.openSettings()
	for range 4 {
		m.Update(runeKey('j'))
	}
	m.Update(runeKey('l'))
	if saved["updateCheck"] != "off" || !m.o.NoUpdateCheck || !strings.Contains(ansi.Strip(m.chrome.note), "git config --global gtix.updateCheck") {
		t.Fatalf("switched off: saved %v, note %q", saved, ansi.Strip(m.chrome.note))
	}
	m.Update(runeKey('q'))
	if strings.Contains(footer(), "⬆") {
		t.Fatalf("switched off, the button stays: %q", footer())
	}
}

// A selected row keeps its bars' colours; the rest is reversed.
func TestCursorKeepsBars(t *testing.T) {
	defer lipgloss.SetColorProfile(lipgloss.ColorProfile())
	lipgloss.SetColorProfile(termenv.ANSI) // colours drawn, to be seen
	line := sBold.Render("ep") + " " + progressBar(40, 5) + " " + sDim.Render("Big epic")
	got := cursorTrunc(line, 40)
	if ansi.Strip(got) != ansi.Strip(line) {
		t.Fatalf("text changed: %q", ansi.Strip(got))
	}
	if !strings.Contains(got, sOK.Render("██")) || !strings.Contains(got, sDim.Render("░░░")) {
		t.Fatalf("the bar lost its colours: %q", got)
	}
	if !strings.Contains(got, sCursor.Render("ep ")) || !strings.Contains(got, sCursor.Render(" Big epic")) {
		t.Fatalf("the text is not the cursor: %q", got)
	}
}

// Wide characters and emoji with a variation selector: the cursor covers every column but the bar's.
func TestCursorKeepsBarsAfterEmoji(t *testing.T) {
	defer lipgloss.SetColorProfile(lipgloss.ColorProfile())
	lipgloss.SetColorProfile(termenv.ANSI)
	line := "go ⬆️ 日本 x " + progressBar(50, 2) + " end"
	got := cursorPad(line, 24)
	if ansi.StringWidth(got) != 24 || !strings.Contains(got, sCursor.Render("go ⬆️ 日本 x ")) || !strings.Contains(got, sOK.Render("█")+sDim.Render("░")) {
		t.Fatalf("%d columns: %q", ansi.StringWidth(got), got)
	}
}

// On a short screen the last setting stays in sight, its hint below it only when there is room.
func TestSettingsShortScreen(t *testing.T) {
	for _, w := range []int{30, 40, 60} {
		for h := 5; h <= 12; h++ {
			m := loaded(t, fixture(t), Options{}, w, h)
			m.openSettings()
			for range len(settings) - 1 {
				m.Update(runeKey('j'))
			}
			if v := ansi.Strip(m.View()); !strings.Contains(v, settings[len(settings)-1].label) {
				t.Fatalf("%dx%d: the selected setting is out of sight:\n%s", w, h, v)
			}
		}
	}
}
