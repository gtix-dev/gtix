package cli

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// What agents ran into while cleaning up a real store (gtix-feedback.md).
func TestAgentFeedback(t *testing.T) {
	dir := repoWithStore(t)
	t.Setenv("GTIX_PREFIX", "")
	id := func(o, _ string) string { return strings.TrimSpace(o) }

	t.Run("new ids follow the store", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "in.json")
		os.WriteFile(file, []byte(`[
		 {"id":"td-aaa111","title":"a","status":"open","type":"task","priority":2},
		 {"id":"td-bbb222","title":"b","status":"open","type":"task","priority":2}]`), 0o644)
		gtix(t, dir, "import", file)
		if got := id(gtix(t, dir, "create", "c")); !regexp.MustCompile(`^td-[0-9a-f]{6}$`).MatchString(got) {
			t.Fatalf("new id %q does not look like td-xxxxxx", got)
		}
	})

	epic := id(gtix(t, dir, "create", "epic", "-t", "epic"))
	a := id(gtix(t, dir, "create", "a", "-l", "x,y"))
	b := id(gtix(t, dir, "create", "b"))

	t.Run("bulk update in one commit, with a log entry", func(t *testing.T) {
		before := commits(t, dir)
		gtix(t, dir, "update", "--parent", epic, "--log", "moved under the epic", a, b)
		if n := commits(t, dir) - before; n != 1 {
			t.Fatalf("%d commits, want 1", n)
		}
		for _, x := range []string{a, b} {
			if out, _ := gtix(t, dir, "show", x); !strings.Contains(out, "parent: "+epic) || !strings.Contains(out, "moved under the epic") {
				t.Fatalf("%s not moved or not logged:\n%s", x, out)
			}
		}
		if _, _, err := gtixErr(t, dir, "update", "--parent", epic, a, "nonexistent-zzz"); err == nil {
			t.Fatal("an unknown id was accepted")
		}
		if _, _, err := gtixErr(t, dir, "update", "--title", "same", a, b); err == nil {
			t.Fatal("one title for several tickets")
		}
		if _, _, err := gtixErr(t, dir, "update", "-p", "P9", a, b); err == nil {
			t.Fatal("a bad value was accepted")
		}
		if out, _ := gtix(t, dir, "show", a); strings.Contains(out, "P9") {
			t.Fatal("a failed bulk update changed a ticket")
		}
	})

	t.Run("labels add and remove; branch rewrite", func(t *testing.T) {
		gtix(t, dir, "update", "--add-label", "z", "--rm-label", "x", "--branch", "renamed", a)
		var got struct {
			Labels []string `json:"labels"`
			Branch string   `json:"branch"`
		}
		js, _ := gtix(t, dir, "show", a, "--json")
		json.Unmarshal([]byte(js), &got)
		if strings.Join(got.Labels, ",") != "y,z" || got.Branch != "renamed" {
			t.Fatalf("labels %v branch %q", got.Labels, got.Branch)
		}
	})

	t.Run("json has every key", func(t *testing.T) {
		js, _ := gtix(t, dir, "query")
		var ts []map[string]any
		if err := json.Unmarshal([]byte(js), &ts); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"labels", "deps", "parent", "assignee", "closed_at", "description"} {
			for _, x := range ts {
				if _, ok := x[k]; !ok {
					t.Fatalf("%s lacks %q: %v", x["id"], k, x)
				}
			}
		}
		other := repoWithStore(t) // query output imports as it is
		file := filepath.Join(t.TempDir(), "q.json")
		os.WriteFile(file, []byte(js), 0o644)
		gtix(t, other, "import", file)
		if back, _ := gtix(t, other, "query", "-A"); back != js {
			t.Fatalf("round trip changed the tickets:\n%s\n---\n%s", js, back)
		}
		js, _ = gtix(t, dir, "blocked", "--json")
		if strings.TrimSpace(js) != "[]" {
			t.Fatalf("blocked: %s", js)
		}
	})

	t.Run("defer puts work off, undefer takes it up", func(t *testing.T) {
		gtix(t, dir, "update", "-p", "P0", b)
		if out, _ := gtix(t, dir, "next"); !strings.Contains(out, b) {
			t.Fatalf("next = %s", out)
		}
		if _, _, err := gtixErr(t, dir, "defer", b); err == nil {
			t.Fatal("defer without a reason")
		}
		gtix(t, dir, "defer", b, "-r", "out of scope for now")
		if out, _ := gtix(t, dir, "next"); strings.Contains(out, b) {
			t.Fatalf("next still picks deferred work: %s", out)
		}
		gtix(t, dir, "undefer", b)
		if out, _ := gtix(t, dir, "next"); !strings.Contains(out, b) {
			t.Fatalf("undefer: next = %s", out)
		}
	})

	t.Run("link and approvable", func(t *testing.T) {
		sh(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "work")
		sh(t, dir, "git", "branch", "side")
		gtix(t, dir, "link", a, "HEAD", "#42")
		if _, _, err := gtixErr(t, dir, "link", a, "no-such-ref"); err == nil {
			t.Fatal("linked an unknown commit")
		}
		if out, _ := gtix(t, dir, "show", a); !strings.Contains(out, "Links:") || !strings.Contains(out, "#42") {
			t.Fatalf("show lacks the links:\n%s", out)
		}
		for _, x := range []string{epic, a} {
			gtix(t, dir, "start", x)
			gtix(t, dir, "review", x)
		}
		out, _ := gtix(t, dir, "approvable")
		if !strings.Contains(out, a) || strings.Contains(out, epic+" ") || !strings.Contains(out, "1 more in review wait") {
			t.Fatalf("approvable:\n%s", out)
		}
		t.Setenv("GTIX_ACTOR", "reviewer")
		sh(t, dir, "git", "checkout", "-q", "-b", "older", "HEAD~1")
		_, e := gtix(t, dir, "approve", a)
		if !strings.Contains(e, "is not on the current branch") {
			t.Fatalf("approve did not note the unmerged commit: %q", e)
		}
	})

	t.Run("show wraps and cuts long entries", func(t *testing.T) {
		gtix(t, dir, "log", b, strings.Repeat("word ", 400))
		out, _ := gtix(t, dir, "show", b)
		if !strings.Contains(out, "more lines") || !strings.Contains(out, "--full") {
			t.Fatalf("no cut:\n%s", out)
		}
		for _, l := range strings.Split(out, "\n") {
			if len(l) > 110 {
				t.Fatalf("unwrapped line of %d", len(l))
			}
		}
		if out, _ := gtix(t, dir, "show", b, "--full"); strings.Contains(out, "more lines") {
			t.Fatal("--full still cuts")
		}
	})
}

func commits(t *testing.T, dir string) int {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-list", "--count", "gtix.dev").Output()
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

// The td features agents asked for: search, context, the commit at start and handoff,
// text from files and appended.
func TestAgentContextSearchAndCommits(t *testing.T) {
	dir := repoWithStore(t)
	t.Setenv("GTIX_ACTOR", "agent-1")
	id := func(o, _ string) string { return strings.TrimSpace(o) }
	a := id(gtix(t, dir, "create", "Cache eviction", "-d", "the LRU drops hot entries"))
	b := id(gtix(t, dir, "create", "Other work"))
	gtix(t, dir, "log", b, "touches eviction too")

	t.Run("search", func(t *testing.T) {
		out, _ := gtix(t, dir, "search", "eviction")
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != 2 || !strings.Contains(lines[0], a) || !strings.Contains(lines[0], "(title)") || !strings.Contains(lines[1], "(log)") {
			t.Fatalf("title match first, log match second:\n%s", out)
		}
		if out, _ := gtix(t, dir, "search", "lru", "hot"); !strings.Contains(out, "(description)") {
			t.Fatalf("description: %s", out)
		}
		if _, _, err := gtixErr(t, dir, "search", "nothing-like-this"); err == nil {
			t.Fatal("no match is an error")
		}
	})

	t.Run("start and handoff record the commit; context and check-handoff", func(t *testing.T) {
		gtix(t, dir, "start", a)
		sh(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "step")
		os.WriteFile(filepath.Join(dir, "wip.txt"), []byte("x"), 0o644)
		out, _ := gtix(t, dir, "show", a)
		if !regexp.MustCompile(`started .* by agent-1, at [0-9a-f]{12}, 1 commit since`).MatchString(out) {
			t.Fatalf("show lacks the start commit:\n%s", out)
		}
		if _, _, err := gtixErr(t, dir, "context", "--check-handoff"); err != nil {
			t.Fatal("handoff due right after start")
		}
		gtix(t, dir, "log", a, "found the cause")
		if out, _, err := gtixErr(t, dir, "context", "--check-handoff"); !errors.Is(err, errFound) || !strings.Contains(out, "handoff due: "+a) {
			t.Fatalf("worked since start, no handoff: %v %q", err, out)
		}
		out, _ = gtix(t, dir, "context")
		for _, want := range []string{"you are agent-1", "Your work in progress (1)", a, "1 commit(s) since", "handoff due"} {
			if !strings.Contains(out, want) {
				t.Fatalf("context lacks %q:\n%s", want, out)
			}
		}
		gtix(t, dir, "handoff", a, "--done", "cause found", "--remaining", "fix")
		if _, _, err := gtixErr(t, dir, "context", "--check-handoff"); err != nil {
			t.Fatal("still due after the handoff")
		}
		if out, _ := gtix(t, dir, "show", a); !regexp.MustCompile(`Last handoff \(agent-1, .*, at [0-9a-f]{12}, 1 uncommitted file\(s\)`).MatchString(out) {
			t.Fatalf("handoff lacks its commit:\n%s", out)
		}
		js, _ := gtix(t, dir, "context", "--json")
		var ctx struct {
			Work []struct {
				ID      string `json:"id"`
				Commits int    `json:"commits_since_start"`
			} `json:"in_progress"`
		}
		if err := json.Unmarshal([]byte(js), &ctx); err != nil || len(ctx.Work) != 1 || ctx.Work[0].Commits != 1 {
			t.Fatalf("json: %v %s", err, js)
		}
	})

	t.Run("text from files, appended", func(t *testing.T) {
		f := filepath.Join(t.TempDir(), "acc.md")
		os.WriteFile(f, []byte("- hot entries survive\n"), 0o644)
		gtix(t, dir, "update", a, "--acceptance-file", f)
		gtix(t, dir, "update", a, "--append", "-d", "Also: the budget.")
		var got struct{ Description, Acceptance string }
		js, _ := gtix(t, dir, "show", a, "--json")
		json.Unmarshal([]byte(js), &got)
		if got.Description != "the LRU drops hot entries\n\nAlso: the budget." || got.Acceptance != "- hot entries survive" {
			t.Fatalf("%+v", got)
		}
		if _, _, err := gtixErr(t, dir, "update", a, "-d", "x", "--description-file", f); err == nil {
			t.Fatal("both -d and --description-file")
		}
	})
}
