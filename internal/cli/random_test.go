package cli

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

// Random sequences of commands, each checked against what must hold after them: that finds
// the cases nobody thought of. A run is known by its seed; a failure prints it and every
// command. GTIX_RANDOM=<n> makes n runs of each test (make random: many), GTIX_SEED=<s>
// starts at another seed.
func randomRuns(t *testing.T, run func(w *world)) {
	n, seed := 6, uint64(1)
	if v, err := strconv.Atoi(os.Getenv("GTIX_RANDOM")); err == nil {
		n = v
	}
	if v, err := strconv.ParseUint(os.Getenv("GTIX_SEED"), 10, 64); err == nil {
		seed = v
	}
	if testing.Short() {
		n = min(n, 2)
	}
	for i := range uint64(n) {
		s := seed + i
		t.Run(fmt.Sprint("seed ", s), func(t *testing.T) {
			t.Parallel()
			w := &world{T: t, Rand: rand.New(rand.NewPCG(s, 0)), seed: s, dir: t.TempDir()}
			cfg := filepath.Join(w.dir, "gitconfig")
			os.WriteFile(cfg, []byte("[user]\n\tname = tester\n\temail = t@example.invalid\n[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n"), 0o644)
			for _, kv := range os.Environ() {
				if !strings.HasPrefix(kv, "GTIX_") && !strings.HasPrefix(kv, "GIT_") {
					w.env = append(w.env, kv)
				}
			}
			w.env = append(w.env, "GIT_CONFIG_GLOBAL="+cfg, "GIT_CONFIG_NOSYSTEM=1", "GTIX_TEST_MAIN=1", "GTIX_NO_UPDATE_CHECK=1", "GTIX_COVERDIR="+os.Getenv("GTIX_COVERDIR"))
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("again: GTIX_RANDOM=1 GTIX_SEED=%d go test ./internal/cli -run '%s'\n%s", s, strings.Split(t.Name(), "/")[0], strings.Join(w.hist, "\n"))
				}
			})
			run(w)
		})
	}
}

// world is the clones of one run, a and b, of the bare repository o.git.
type world struct {
	*testing.T
	*rand.Rand
	seed uint64
	dir  string
	env  []string
	hist []string
	took time.Duration // the last sync, to kill one in the middle on any machine
}

func pick[E any](w *world, xs []E) E { return xs[w.IntN(len(xs))] }

func (w *world) git(clone string, args ...string) string {
	w.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = filepath.Join(w.dir, clone), w.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.Fatalf("git %v in %s: %v %s", args, clone, err, out)
	}
	return string(out)
}

func (w *world) cmd(clone string, args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir, cmd.Env = filepath.Join(w.dir, clone), append(slices.Clone(w.env), "GTIX_ACTOR="+clone)
	return cmd
}

// try runs gtix in a clone.
func (w *world) try(clone string, args ...string) (stdout, stderr string, ok bool) {
	return w.finish(clone, w.cmd(clone, args...), args)
}

// later is try with the commit left to the next command, as the monitor does.
func (w *world) later(clone string, args ...string) (stdout, stderr string, ok bool) {
	cmd := w.cmd(clone, args...)
	cmd.Env = append(cmd.Env, "GTIX_DEFER_COMMIT=1")
	return w.finish(clone+" (commit later)", cmd, args)
}

func (w *world) finish(where string, cmd *exec.Cmd, args []string) (string, string, bool) {
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	began := time.Now()
	err := cmd.Run()
	if args[0] == "sync" {
		w.took = time.Since(began)
	}
	w.hist = append(w.hist, fmt.Sprintf("%s: gtix %s -> %v | %s | %s", where, strings.Join(args, " "), err, strings.TrimSpace(out.String()), strings.TrimSpace(errOut.String())))
	return out.String(), errOut.String(), err == nil
}

func (w *world) must(clone string, args ...string) string {
	w.Helper()
	out, errOut, ok := w.try(clone, args...)
	if !ok {
		w.Fatalf("%s: gtix %v: %s", clone, args, errOut)
	}
	return out
}

// kill runs gtix and kills it, and the git it runs, after a moment. The locks they leave look
// old then, as when somebody comes back later.
func (w *world) kill(clone string, args ...string) {
	cmd := w.cmd(clone, args...)
	ownGroup(cmd)
	if err := cmd.Start(); err != nil {
		w.Fatal(err)
	}
	time.Sleep(time.Duration(w.Float64() * float64(max(w.took, 20*time.Millisecond))))
	killGroup(cmd)
	err := cmd.Wait()
	w.hist = append(w.hist, fmt.Sprintf("%s: gtix %s, killed: %v", clone, strings.Join(args, " "), err))
	old := time.Now().Add(-5 * time.Minute)
	filepath.WalkDir(filepath.Join(w.dir, clone, ".git"), func(p string, _ fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".lock") {
			os.Chtimes(p, old, old)
		}
		return nil
	})
	// the push runs the server's git here too: its locks are the server's to remove
	filepath.WalkDir(filepath.Join(w.dir, "o.git"), func(p string, _ fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".lock") {
			os.Remove(p)
		}
		return nil
	})
}

// start makes o.git and the clone a with a store; join makes b.
func (w *world) start() {
	w.git("", "init", "-q", "--bare", "o.git")
	w.git("", "init", "-q", "a")
	w.git("a", "commit", "-q", "--allow-empty", "-m", "code")
	w.git("a", "remote", "add", "origin", filepath.Join(w.dir, "o.git"))
	w.git("a", "push", "-q", "origin", "main")
	w.must("a", "init")
	w.must("a", "sync")
}

func (w *world) join() {
	w.git("", "clone", "-q", "o.git", "b")
	w.must("b", "init")
	w.must("b", "sync")
}

// make makes a ticket for each name: name0 its title, "body of name" its text, which stays;
// as an import they share the creation time and have no log.
func (w *world) make(names []string, imported bool) {
	if !imported {
		for _, n := range names {
			w.must("a", "create", n+"0", "-d", "body of "+n)
		}
		return
	}
	var ts []map[string]any
	for _, n := range names {
		ts = append(ts, map[string]any{"id": "i-" + strings.ToLower(n), "title": n + "0", "description": strings.Repeat("words they all have\n", 5) + "body of " + n,
			"status": "open", "type": "task", "priority": 2, "created": "2026-01-01T00:00:00Z", "updated": "2026-01-01T00:00:00Z", "log": []any{}})
	}
	data, _ := json.Marshal(ts)
	file := filepath.Join(w.dir, "import.json")
	os.WriteFile(file, data, 0o644)
	w.must("a", "import", file)
}

// live is the tickets of a clone by name; one that is there twice, or mixed up with another,
// fails the run.
func (w *world) live(clone string) map[string]*ticket.Ticket {
	w.Helper()
	files, _ := filepath.Glob(filepath.Join(w.dir, clone, ".git/gtix/tickets/*.md"))
	out := map[string]*ticket.Ticket{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			w.Fatal(err)
		}
		t, err := ticket.Parse(data)
		if err != nil {
			w.Fatalf("%s: %v", f, err)
		}
		n := t.Description[strings.LastIndex(t.Description, " ")+1:]
		if !strings.HasPrefix(t.Title, n) || t.ID+".md" != filepath.Base(f) {
			w.Fatalf("%s: the text of %s under the title %s and id %s", f, n, t.Title, t.ID)
		}
		if out[n] != nil {
			w.Fatalf("%s: %s is there twice: %s and %s", clone, n, out[n].ID, t.ID)
		}
		out[n] = t
	}
	return out
}

func keys(m map[string]*ticket.Ticket) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// One clone: tickets are renamed, also to ids they or others had, deleted and restored by any
// id they had, some of it not committed at once, with syncs between. restore brings back the
// ticket deleted last under the id, else the last deleted that had it, as it was last.
func TestRandomDeleteAndRestore(t *testing.T) {
	type model struct {
		id, title string
		live      bool
		had       []string
		at        int // when it was deleted: in which order, and between which syncs
		syncs     int
	}
	randomRuns(t, func(w *world) {
		w.start()
		names := []string{"A", "B", "C"}[:1+w.IntN(3)]
		w.make(names, w.seed%3 == 0)
		w.must("a", "sync")
		m, step, syncs := map[string]*model{}, 0, 0
		for n, x := range w.live("a") {
			m[n] = &model{id: x.ID, title: x.Title, live: true, had: []string{x.ID}}
		}
		change := func(args ...string) {
			run := w.try
			if w.IntN(7) == 0 {
				run = w.later
			}
			if _, errOut, ok := run("a", args...); !ok {
				w.Fatalf("gtix %v: %s", args, errOut)
			}
		}
		for range 10 + w.IntN(6) {
			step++
			var live, dead, ids []string
			used := map[string]bool{}
			for _, n := range names {
				ids = append(ids, m[n].had...)
				if m[n].live {
					live, used[m[n].id] = append(live, n), true
				} else {
					dead = append(dead, n)
				}
			}
			if w.seed%2 == 0 && w.IntN(4) == 0 {
				w.must("a", "sync")
				syncs++
			}
			switch o := w.IntN(100); {
			case len(live) > 0 && o < 40:
				x := m[pick(w, live)]
				free := slices.DeleteFunc(append(ids, "x-one", "y-two"), func(id string) bool { return used[id] })
				if len(free) == 0 {
					continue
				}
				to := pick(w, free)
				change("rename", x.id, to)
				x.id, x.had = to, append(x.had, to)
			case len(live) > 0 && o < 65:
				x := m[pick(w, live)]
				change("delete", x.id, "-r", "x")
				x.live, x.at, x.syncs = false, step, syncs
			case len(live) > 0 && o < 72:
				n := pick(w, live)
				m[n].title = fmt.Sprint(n, step)
				change("update", m[n].id, "--title", m[n].title)
			default:
				id := pick(w, ids)
				var had []string // the last deleted last, those deleted under the id after all others
				for _, n := range dead {
					if slices.Contains(m[n].had, id) {
						had = append(had, n)
					}
				}
				slices.SortFunc(had, func(x, y string) int {
					if a, b := m[x].id == id, m[y].id == id; a != b {
						if a {
							return 1
						}
						return -1
					}
					return m[x].at - m[y].at
				})
				_, errOut, ok := w.try("a", "restore", id)
				if ok != (len(had) > 0) {
					w.Fatalf("restore %s: %v, deleted tickets that had it: %v", id, ok, had)
				}
				if !ok {
					break
				}
				want := had[len(had)-1]
				for n, x := range w.live("a") {
					if m[n].live {
						continue
					}
					// deletions that a sync made one commit of have no order: the other is named
					tied := slices.Contains(had, n) && m[n].syncs == m[want].syncs && m[want].syncs < syncs && strings.Contains(errOut, m[want].id)
					if n != want && !tied {
						w.Fatalf("restore %s brought %s back, not %s", id, n, want)
					}
					m[n].live, m[n].id, m[n].had = true, x.ID, append(m[n].had, x.ID)
				}
			}
			now := w.live("a")
			for _, n := range names {
				switch x := now[n]; {
				case (x != nil) != m[n].live:
					w.Fatalf("%s: there %v, want %v", n, x != nil, m[n].live)
				case x != nil && (x.ID != m[n].id || x.Title != m[n].title):
					w.Fatalf("%s: %s %q, want %s %q", n, x.ID, x.Title, m[n].id, m[n].title)
				}
			}
		}
	})
}

// Two clones, b's clock behind: whatever they rename, delete, restore and edit between
// syncs, they end the same, no ticket is lost, doubled or mixed up with another, and restore
// copies no ticket that is there.
func TestRandomTwoClones(t *testing.T) {
	randomRuns(t, func(w *world) {
		w.start()
		names := []string{"A", "B", "C"}[:2+w.IntN(2)]
		w.make(names, w.seed%2 == 0)
		w.must("a", "sync")
		w.join()
		had, deleted := map[string][]string{}, map[string]bool{}
		for n, x := range w.live("a") {
			had[n] = []string{x.ID}
		}
		for round := range 2 + w.IntN(3) {
			before := w.live("a")
			cut, back := map[string]bool{}, map[string]bool{} // deleted, and restored, in this round
			for _, i := range w.Perm(2) {
				c := string("ab"[i])
				for step := range w.IntN(4) {
					now := w.live(c)
					var gone []string // everywhere since the last round
					for _, n := range names {
						if before[n] == nil && now[n] == nil && !back[n] && !cut[n] {
							gone = append(gone, n)
						}
					}
					switch o := w.IntN(100); {
					case len(now) > 0 && o < 40:
						n := pick(w, keys(now))
						free := []string{"x-one", fmt.Sprintf("n-%d%d%s", round, step, c)}
						for _, m := range names {
							free = append(free, had[m]...)
						}
						to := pick(w, slices.DeleteFunc(free, func(id string) bool {
							return slices.ContainsFunc(keys(now), func(m string) bool { return now[m].ID == id })
						}))
						w.must(c, "rename", now[n].ID, to)
						had[n] = append(had[n], to)
						if c == "b" && w.seed%3 > 0 {
							w.setBack(to)
						}
					case len(now) > 0 && o < 60:
						n := pick(w, keys(now))
						w.must(c, "delete", now[n].ID, "-r", "x")
						deleted[n], cut[n] = true, true
					case len(now) > 0 && o < 85:
						n := pick(w, keys(now))
						w.must(c, "update", now[n].ID, "--title", fmt.Sprint(n, round, step, c))
					case len(gone) > 0:
						if _, _, ok := w.try(c, "restore", pick(w, had[pick(w, gone)])); ok {
							for n, x := range w.live(c) {
								if now[n] == nil {
									back[n], had[n] = true, append(had[n], x.ID)
									deleted[n] = cut[n]
								}
							}
						}
					}
				}
				w.must(c, "sync")
			}
			for _, c := range []string{"a", "b", "a"} {
				w.must(c, "sync")
			}
			a, b := w.live("a"), w.live("b")
			for _, n := range names {
				x, y := a[n], b[n]
				switch {
				case (x == nil) != (y == nil) || x != nil && (x.ID != y.ID || x.Title != y.Title):
					w.Fatalf("%s: a has %+v, b %+v", n, x, y)
				case x == nil && !deleted[n]:
					w.Fatalf("%s is lost", n)
				case x == nil:
					continue
				}
				had[n] = append(had[n], x.ID)
				if !cut[n] {
					deleted[n] = false
				}
				for _, id := range had[n] {
					others := slices.ContainsFunc(names, func(m string) bool { return m != n && slices.Contains(had[m], id) })
					if _, _, ok := w.try("a", "restore", id); ok && !others {
						w.Fatalf("restore %s copied %s, which is there", id, n)
					} else if ok { // another ticket that had it: as if it were deleted again
						for m, y := range w.live("a") {
							if a[m] == nil {
								w.must("a", "delete", y.ID, "-r", "x")
							}
						}
					}
				}
			}
			w.must("a", "sync")
			w.must("b", "sync")
		}
	})
}

// setBack makes the last log entry of a ticket in b one of an hour ago.
func (w *world) setBack(id string) {
	store := filepath.Join("b", ".git", "gtix")
	file := filepath.Join(w.dir, store, "tickets", id+".jsonl")
	data, err := os.ReadFile(file)
	if err != nil {
		w.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	var en map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &en); err != nil {
		w.Fatal(err)
	}
	en["ts"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	last, _ := json.Marshal(en)
	lines[len(lines)-1] = string(last)
	os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	w.git(store, "commit", "-qam", "a clock behind")
}

// Whenever a sync (or ids short) is killed, every log entry of both clones is there once
// after the next one, and every ticket.
func TestRandomKills(t *testing.T) {
	randomRuns(t, func(w *world) {
		w.start()
		names := []string{"A", "B", "C", "D"}
		w.make(names, false)
		w.must("a", "sync")
		w.join()
		logged, n := map[string][]string{}, 0
		note := func(c string) {
			n++
			name, msg := pick(w, names), fmt.Sprintf("entry-%d-", n)
			x := w.live(c)[name]
			if x == nil {
				w.Fatalf("%s lost %s", c, name)
			}
			w.must(c, "log", x.ID, msg)
			logged[name] = append(logged[name], msg)
		}
		for round := range 3 {
			for _, c := range []string{"a", "b"} {
				note(c)
				w.must(c, "rename", w.live(c)[pick(w, names)].ID, fmt.Sprintf("r%d%s-zz", round, c))
				note(c)
			}
			w.must("a", "sync")
			if round == 1 {
				w.kill("b", "ids", "short", "--yes")
			}
			w.kill("b", "sync")
			w.try("b", "log", "missing-1", "x") // any change first puts back what was left half made
			note("b")
			w.must("b", "sync")
			w.must("a", "sync")
		}
		w.must("b", "sync")
		for _, c := range []string{"a", "b"} {
			live := w.live(c)
			for _, name := range names {
				if live[name] == nil {
					w.Fatalf("%s lost %s", c, name)
				}
				log, err := os.ReadFile(filepath.Join(w.dir, c, ".git/gtix/tickets", live[name].ID+".jsonl"))
				if err != nil {
					w.Fatal(err)
				}
				for _, msg := range logged[name] {
					if got := strings.Count(string(log), msg); got != 1 {
						w.Fatalf("%s: %s of %s is there %d times", c, msg, name, got)
					}
				}
			}
		}
	})
}

// A ticket changed and then deleted comes back with its last changes in another clone, however
// often the sync was killed; one origin never had does not get there.
func TestRandomKilledSyncKeepsDeletedTickets(t *testing.T) {
	randomRuns(t, func(w *world) {
		w.start()
		w.make([]string{"A", "B"}, false)
		w.must("a", "sync")
		w.join()
		a := w.live("a")
		x, last := a["A"].ID, a["A"].ID
		w.must("a", "log", x, "last work")
		if w.seed%2 == 0 {
			last = "moved"
			w.must("a", "rename", x, last)
		}
		w.must("a", "delete", last, "-r", "gone")
		mistake := strings.TrimSpace(w.must("a", "create", "C0", "-d", "body of C"))
		w.must("a", "delete", mistake, "-r", "a mistake")
		if w.seed%3 == 0 {
			w.must("a", "rename", a["B"].ID, "moved")
		}
		if w.seed%4 == 0 {
			w.must("b", "log", a["B"].ID, "work in b")
			w.must("b", "sync")
		}
		for range 1 + w.IntN(2) {
			w.kill("a", "sync")
		}
		w.must("a", "sync")
		w.must("b", "sync")
		w.must("b", "restore", x)
		if back := w.live("b")["A"]; back == nil || !strings.Contains(w.must("b", "show", back.ID), "last work") {
			w.Fatal("the last work is lost")
		}
		if out := w.git("o.git", "log", "--all", "--format=%h", "--", "tickets/"+mistake+".md"); out != "" {
			w.Fatalf("the ticket created by mistake was pushed: %s", out)
		}
		if out := w.git("a/.git/gtix", "status", "--porcelain"); out != "" {
			w.Fatalf("left behind: %s", out)
		}
	})
}
