package cli

import (
	"encoding/json"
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
