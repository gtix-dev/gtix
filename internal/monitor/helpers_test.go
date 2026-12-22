package monitor

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

func fixture(t *testing.T) *store.Store {
	t.Helper()
	return fixtureAt(t, time.Now().UTC())
}

// fixtureAt is the fixture with every time at now: the golden frames pin it.
func fixtureAt(t *testing.T, now time.Time) *store.Store {
	t.Helper()
	return fixtureIn(t, t.TempDir(), now)
}

// fixtureIn is the fixture in the directory dir.
func fixtureIn(t *testing.T, dir string, now time.Time) *store.Store {
	t.Helper()
	s, _, err := store.InitWith(store.InitOptions{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(id, title string, st ticket.Status, prio int, deps ...string) *ticket.Ticket {
		return &ticket.Ticket{ID: id, Title: title, Status: st, Type: "task", Priority: prio, Deps: deps, Created: now, Updated: now}
	}
	epic := mk("ep", "Big epic", ticket.Open, 1)
	epic.Type = "epic"
	ts := []*ticket.Ticket{
		epic,
		mk("a", "First step "+strings.Repeat("long title ", 20), ticket.Open, 1),
		mk("b", "Second step", ticket.Open, 2, "a"),
		mk("c", "Third step", ticket.InProgress, 2, "b"),
		mk("r", "Awaiting review", ticket.InReview, 0),
		mk("z", "Done", ticket.Closed, 2),
	}
	for _, x := range ts[1:] {
		x.Parent = "ep"
	}
	err = s.Mutate("fixture", func() error {
		for _, x := range ts {
			if err := s.Put(x); err != nil {
				return err
			}
		}
		return s.Append(ticket.Entry{TS: now, Ticket: "c", Actor: "agent-1", Kind: "progress", Msg: "halfway"})
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// at finds the screen cell of the first occurrence of text in a rendered view.
func at(t *testing.T, view, text string) (x, y int) {
	t.Helper()
	for y, l := range strings.Split(ansi.Strip(view), "\n") {
		if before, _, ok := strings.Cut(l, text); ok {
			return lipgloss.Width(before), y
		}
	}
	t.Fatalf("%q not on screen:\n%s", text, ansi.Strip(view))
	return 0, 0
}

// scoped puts the fixture in scope "f1", except "a" (another team's ticket b waits on) and an
// unscoped chore; "x" of scope f2 waits on c.
func scoped(t *testing.T) *store.Store {
	t.Helper()
	return scopedAt(t, time.Now().UTC())
}

// scopedAt is the scoped fixture with every time at now.
func scopedAt(t *testing.T, now time.Time) *store.Store {
	t.Helper()
	return scopedIn(t, t.TempDir(), now)
}

// scopedIn is the scoped fixture in the directory dir.
func scopedIn(t *testing.T, dir string, now time.Time) *store.Store {
	t.Helper()
	s := fixtureIn(t, dir, now)
	err := s.Mutate("scopes", func() error {
		for _, id := range []string{"ep", "a", "b", "c", "r", "z"} {
			x, err := s.Get(id)
			if err != nil {
				return err
			}
			x.Scope = "f1"
			if id == "a" {
				x.Scope = "f2"
			}
			if err := s.Put(x); err != nil {
				return err
			}
		}
		if err := s.Put(&ticket.Ticket{ID: "x", Title: "Needs our c", Status: ticket.Open, Type: "task", Priority: 2, Scope: "f2", Deps: []string{"c"}, Created: now, Updated: now}); err != nil {
			return err
		}
		return s.Put(&ticket.Ticket{ID: "chore", Title: "Unscoped chore", Status: ticket.Open, Type: "task", Priority: 0, Created: now, Updated: now})
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func first[A, B any](a A, _ B) A { return a }

// loaded is a monitor over s, loaded and sized, the way the other tests set one up.
func loaded(t *testing.T, s *store.Store, o Options, w, h int) *model {
	t.Helper()
	if o.Interval == 0 {
		o.Interval = time.Hour
	}
	m := newModel(s, o)
	var err error
	if m.d, err = load(m.b, m.o, m.prefs); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m.View()
	return m
}

// isolatedRepo makes a throwaway code repository with one commit, points git at a throwaway
// global config and moves into the repository, so nothing reaches the user's git.
func isolatedRepo(t *testing.T) string {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	content := "[user]\n\tname = tester\n\temail = tester@example.invalid\n[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n"
	if err := os.WriteFile(cfg, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GTIX_DIR", "")
	t.Setenv(store.DeferEnv, "")
	repo := filepath.Join(t.TempDir(), "code")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(repo))
	gitIn(t, repo, "init", "-q")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "code")
	t.Chdir(repo)
	return repo
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// pressDigitOf focuses panel k on the board the way the user does: by its digit.
func pressDigitOf(t *testing.T, m *model, k panelID) {
	t.Helper()
	ps, _ := m.screen()
	i := slices.Index(digitPanels[:], k)
	if i < 0 || !ps.has(k) {
		t.Fatalf("panel %q has no digit on this screen", k)
	}
	m.Update(keyNamed(strconv.Itoa(i + 1)))
	if m.board.focus != k {
		t.Fatalf("digit %d focused %q, not %q", i+1, m.board.focus, k)
	}
}

// search searches the board for words the way the user does: /, the words, enter.
func search(t *testing.T, m *model, words string) {
	t.Helper()
	m.Update(keyNamed("/"))
	for _, r := range words {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.Update(keyNamed("enter"))
	if m.board.filter != words || m.board.filtering {
		t.Fatalf("searching %q: filter %q, typing %v", words, m.board.filter, m.board.filtering)
	}
}
