package monitor

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"gtix.dev/internal/store"
)

// The golden frames pin what the monitor draws, so that a change meant to leave the screen as
// it is (a refactoring) proves it did: every panel, the More menu, Insights and a ticket, on
// both fixtures, at the sizes of the dashboard, the tabbed layout and a phone. go test -run
// Golden -update writes them anew; review the diff before committing it.
var update = flag.Bool("update", false, "write the golden frames anew")

var (
	goldenAt  = time.Date(2026, 3, 14, 9, 26, 53, 0, time.UTC) // the fixtures' tickets
	goldenNow = goldenAt.Add(3*time.Hour + 7*time.Minute)      // the monitor's clock
)

// goldenDir is where the frames are kept, made absolute before a test changes directory.
var goldenDir = func() string {
	d, err := filepath.Abs(filepath.Join("testdata", "golden"))
	if err != nil {
		panic(err)
	}
	return d
}()

var goldenSizes = [][2]int{{140, 40}, {110, 30}, {100, 28}, {60, 20}, {40, 14}}

func goldenOptions() Options {
	return Options{Interval: time.Hour, clock: func() time.Time { return goldenNow }}
}

// golden compares got with the file testdata/golden/name, or writes it with -update.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join(goldenDir, name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (go test -run 'Golden|KeyScripts' -update writes it)", err)
	}
	if string(want) != got {
		wl, gl := strings.Split(string(want), "\n"), strings.Split(got, "\n")
		at := "" // the frame or event the line belongs to
		for i := range max(len(wl), len(gl)) {
			w, g := "", ""
			if i < len(wl) {
				w = wl[i]
			}
			if i < len(gl) {
				g = gl[i]
			}
			if strings.HasPrefix(w, "=== ") || strings.HasPrefix(w, "### ") {
				at = w[4:]
			}
			if w != g {
				t.Fatalf("%s differs from line %d, in %q (go test -run 'Golden|KeyScripts' -update writes it anew):\nwant %q\ngot  %q", name, i+1, at, w, g)
			}
		}
	}
}

// goldenFrames draws every screen of a store at one size, each under a heading.
func goldenFrames(t *testing.T, s *store.Store, o Options, p prefs, w, h int) string {
	t.Helper()
	d, err := load(s, &store.Loader{S: s}, o, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	focus := []string{}
	for _, q := range d.panels("", p) {
		focus = append(focus, string(q.key))
	}
	if w < 110 || h < 30 { // the More menu is the tabbed layout's
		focus = append(focus, "more")
	}
	focus = append(focus, "insights", "ep", "c")
	var b strings.Builder
	for _, f := range focus {
		v, err := frame(s, o, p, w, h, f)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "=== %s %dx%d\n%s\n", f, w, h, v)
	}
	return b.String()
}

func TestGoldenFrames(t *testing.T) {
	defer func(loc *time.Location) { time.Local = loc }(time.Local)
	time.Local = time.UTC
	defer lipgloss.SetColorProfile(lipgloss.ColorProfile())
	isolatedRepo(t) // a fixed branch and git config; the stores are made here, named by a relative path
	stores := []struct {
		name  string
		s     *store.Store
		scope func() Origin
	}{
		{"fixture", fixtureIn(t, "fixture", goldenAt), nil},
		{"scoped", scopedIn(t, "scoped", goldenAt), func() Origin { return Origin{Name: "f1", How: howPicked, Text: "picked"} }},
	}
	for _, st := range stores {
		st.s.Root = st.name // relative to the working directory: the header reads the same everywhere
		o := goldenOptions()
		o.Scope = st.scope
		for _, sz := range goldenSizes {
			lipgloss.SetColorProfile(termenv.Ascii)
			golden(t, fmt.Sprintf("%s-%dx%d.txt", st.name, sz[0], sz[1]), goldenFrames(t, st.s, o, prefs{}, sz[0], sz[1]))
		}
		lipgloss.SetColorProfile(termenv.ANSI) // the cursors and marks, drawn in colour
		golden(t, st.name+"-100x28-ansi.txt", goldenFrames(t, st.s, o, prefs{}, 100, 28))
		lipgloss.SetColorProfile(termenv.Ascii)
		for _, sz := range goldenSizes { // the recently closed panel ("c")
			golden(t, fmt.Sprintf("%s-closed-%dx%d.txt", st.name, sz[0], sz[1]), goldenFrames(t, st.s, o, prefs{closed: true}, sz[0], sz[1]))
		}
		for _, w := range []int{140, 80} {
			v, err := Snapshot(st.s, o, w, 5)
			if err != nil {
				t.Fatal(err)
			}
			golden(t, fmt.Sprintf("%s-snapshot-%d.txt", st.name, w), v)
		}
	}
}
