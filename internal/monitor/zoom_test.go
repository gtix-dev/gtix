package monitor

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Zoom: a digit focuses in place, z or the digit again fills the screen with the panel, digits
// and tab go on zoomed, back unzooms before it quits; S zooms Scopes; on the small board only a
// panel of the stack zooms, and no zoom is left behind on a panel that is alone anyway.
func TestZoom(t *testing.T) {
	m := loaded(t, scoped(t), Options{}, 140, 40)
	key := func(k string) tea.Cmd { _, cmd := m.Update(runeKey([]rune(k)[0])); return cmd }
	esc := func() tea.Cmd { _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc}); return cmd }
	view := func() string { return ansi.Strip(m.View()) }
	boxes := func() int { return strings.Count(view(), "╭") }

	key("4")
	if m.board.focus != pEpics || m.zoomed() || boxes() < 5 {
		t.Fatalf("4: focus %q zoomed %v, %d boxes", m.board.focus, m.zoomed(), boxes())
	}
	key("4") // again: zoomed
	if !m.zoomed() || boxes() != 1 || !strings.Contains(view(), "Epics (") || !strings.Contains(view(), "z - back") {
		t.Fatalf("4 4 is not Epics alone:\n%s", view())
	}
	if lines := strings.Split(view(), "\n"); len(lines) != 40 || !strings.HasPrefix(lines[len(lines)-2], "╰") {
		t.Fatalf("the zoomed box does not reach the footer:\n%s", view())
	}
	key("5") // digits go on zoomed
	if m.board.focus != pBlocked || !m.zoomed() || boxes() != 1 {
		t.Fatalf("5 while zoomed: focus %q zoomed %v", m.board.focus, m.zoomed())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab}) // and tab
	if m.board.focus != pCritical || !m.zoomed() {
		t.Fatalf("tab while zoomed: focus %q zoomed %v", m.board.focus, m.zoomed())
	}
	if esc() != nil || m.zoomed() || m.board.focus != pCritical || boxes() < 5 { // back: the board, the focus kept
		t.Fatalf("back from zoom: quit, or focus %q zoomed %v", m.board.focus, m.zoomed())
	}
	if esc() != nil || !m.quitting() { // then back arms the quit, as before
		t.Fatal("back on the unzoomed board does not ask to quit")
	}
	key("z")
	if !m.zoomed() {
		t.Fatal("z does not zoom")
	}
	key("z")
	if m.zoomed() {
		t.Fatal("z again does not unzoom")
	}
	key("S")
	if m.board.focus != pScopes || !m.zoomed() {
		t.Fatalf("S: focus %q zoomed %v", m.board.focus, m.zoomed())
	}
	key("E")
	if m.board.focus != pEpics || !m.zoomed() {
		t.Fatalf("E: focus %q zoomed %v", m.board.focus, m.zoomed())
	}
	key("v") // the other layout: no zoom
	if m.board.zoom != "" {
		t.Fatal("v kept the zoom")
	}

	// the small board: Ready is stacked with Now and Review; zoomed it is alone
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 40})
	key("3")
	key("3")
	if !m.zoomed() || boxes() != 1 || !strings.Contains(view(), "Ready (") {
		t.Fatalf("3 3 on the small board is not Ready alone:\n%s", view())
	}
	esc()
	if m.zoomed() || boxes() < 3 {
		t.Fatalf("back did not bring the stack back:\n%s", view())
	}
	key("m") // More: nothing to zoom, and no zoom left for later
	key("z")
	if m.board.zoom != "" {
		t.Fatal("z zoomed the More menu")
	}
	for _, k := range []string{"S", "5", "5"} { // Scopes and Blocked are alone on the small board anyway
		key(k)
		if m.board.zoom != "" {
			t.Fatalf("%s left a zoom behind on %s, a panel that is alone", k, m.board.focus)
		}
	}

	// the review's cases: the zoom belongs to its panel; whatever else moves the focus ends it
	m = loaded(t, scoped(t), Options{}, 140, 40)
	key("4")
	key("4")
	if !strings.Contains(view(), "[◀ back]") || strings.Contains(view(), "q quit") {
		t.Fatalf("zoomed, the footer does not offer back:\n%s", view())
	}
	m.focusPanel(pBlocked) // a tap elsewhere, a search, a reload that moved the focus
	view()
	if m.board.zoom != "" {
		t.Fatal("a focus moved without a key kept the zoom")
	}
	key("4") // back on Epics: not zoomed again by a zoom left behind
	if m.zoomed() {
		t.Fatal("the old zoom came back on Epics")
	}
	key("4")
	key("/")
	m.Update(runeKey('e'))
	m.Update(tea.KeyMsg{Type: tea.KeyEsc}) // the search cleared: focus on Now, not zoomed
	view()
	if m.zoomed() {
		t.Fatalf("a cleared search zoomed %s", m.board.focus)
	}
	key("S")
	key("/")
	m.Update(runeKey('f'))
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})           // a scope search kept
	if esc(); !m.zoomed() || m.prefs.scopeFind != "" { // the last step first: the search
		t.Fatalf("back on a zoomed Scopes with a search: zoomed %v find %q, want the search cleared", m.zoomed(), m.prefs.scopeFind)
	}
	if esc(); m.zoomed() { // then the zoom
		t.Fatal("the second back did not unzoom Scopes")
	}
	key("4")
	key("4")
	m.o.Layout = "tabs"
	m.applied("layout") // Settings: as v
	if m.board.zoom != "" {
		t.Fatal("a layout chosen in Settings kept the zoom")
	}

	// a board without scopes has no Scopes panel: S does nothing
	m = loaded(t, fixture(t), Options{}, 140, 40)
	key("4")
	key("S")
	if m.board.focus != pEpics || m.zoomed() {
		t.Fatalf("S without a Scopes panel: focus %q zoomed %v", m.board.focus, m.zoomed())
	}
}
