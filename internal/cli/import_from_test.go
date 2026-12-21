package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// ghFixture is what `gh issue list --state all --json ...` prints for a small repository:
// an open bug with a priority label, a milestone, an assignee and comments typed in a browser
// (CRLF line ends), and a closed enhancement whose body has markdown and unicode. Fields gh
// adds beyond the ones asked for (id, authorAssociation, ...) are left in on purpose.
const ghFixture = `[
  {
    "assignees": [{"id": "MDQ6VXNlcjE=", "login": "alice", "name": "Alice"}, {"id": "MDQ6VXNlcjI=", "login": "bob", "name": ""}],
    "author": {"id": "MDQ6VXNlcjM=", "is_bot": false, "login": "carol", "name": "Carol"},
    "body": "Crash on start.\r\n\r\n` + "```" + `\r\npanic: nil map\r\n` + "```" + `",
    "closedAt": null,
    "comments": [
      {"id": "IC_1", "author": {"login": "bob"}, "authorAssociation": "MEMBER", "body": "Reproduced on linux.\r\nNot on mac.", "createdAt": "2026-03-02T10:00:00Z", "includesEdit": false, "isMinimized": false, "minimizedReason": "", "reactionGroups": [], "url": "https://github.com/acme/app/issues/12#issuecomment-1", "viewerDidAuthor": false},
      {"id": "IC_2", "author": {"login": "alice"}, "authorAssociation": "MEMBER", "body": "Fix is in #13.", "createdAt": "2026-03-03T09:30:00Z", "includesEdit": false, "isMinimized": false, "minimizedReason": "", "reactionGroups": [], "url": "https://github.com/acme/app/issues/12#issuecomment-2", "viewerDidAuthor": false}
    ],
    "createdAt": "2026-03-01T08:00:00Z",
    "labels": [{"id": "LA_1", "name": "bug", "description": "Something isn't working", "color": "d73a4a"}, {"id": "LA_2", "name": "priority: high", "description": "", "color": "ff0000"}, {"id": "LA_3", "name": "good first issue", "description": "", "color": "7057ff"}],
    "milestone": {"number": 1, "title": "m1", "description": "", "dueOn": null},
    "number": 12,
    "state": "OPEN",
    "title": "App crashes on start",
    "updatedAt": "2026-03-03T09:30:00Z",
    "url": "https://github.com/acme/app/issues/12"
  },
  {
    "assignees": [],
    "author": {"login": "dmitri"},
    "body": "## Übersicht\n\nSupport für **Emoji** 🎉 in titles — and *日本語*.\n\n- [x] parse\n- [ ] render",
    "closedAt": "2026-02-20T17:45:00Z",
    "comments": [],
    "createdAt": "2026-02-01T12:00:00Z",
    "labels": [{"name": "enhancement"}, {"name": "documentation"}, {"name": "P3"}],
    "milestone": {"number": 2, "title": "Version 2 m2", "description": "", "dueOn": "2026-06-01T00:00:00Z"},
    "number": 7,
    "state": "CLOSED",
    "title": "Emoji 🎉 in titles",
    "updatedAt": "2026-02-20T17:45:00Z",
    "url": "https://github.com/acme/app/issues/7"
  }
]`

func atoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(f, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

// openIn opens the store of dir, as the commands there do.
func openIn(t *testing.T, dir string) *store.Store {
	t.Helper()
	t.Chdir(dir)
	s, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// storeCommits counts the commits of the store's branch.
func storeCommits(t *testing.T, s *store.Store) string {
	t.Helper()
	out, err := exec.Command("git", "-C", s.Root, "rev-list", "--count", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// GitHub issues become tickets with their fields mapped: state, type and priority from
// labels, milestone and other labels as dashed words, first assignee, CRLF made newlines, markdown and unicode
// kept, and a log of create, link, comments and the closing, in time order, in one commit.
func TestImportFromGitHub(t *testing.T) {
	dir := repoWithStore(t)
	t.Setenv("GTIX_PREFIX", "")
	before := storeCommits(t, openIn(t, dir))
	out, _ := gtix(t, dir, "import", "--from", "github", writeFile(t, "issues.json", ghFixture))
	if !strings.Contains(out, "imported 2, skipped 0") {
		t.Fatalf("got %q", out)
	}
	s := openIn(t, dir)
	if got, want := storeCommits(t, s), before; got != fmt.Sprint(atoi(t, want)+1) {
		t.Fatalf("want one commit for the import, the store went from %s to %s commits", want, got)
	}

	bug, err := s.Get("gt-gh12")
	if err != nil {
		t.Fatal(err)
	}
	if bug.Status != ticket.Open || bug.Type != "bug" || bug.Priority != 1 || bug.Assignee != "alice" || !bug.ClosedAt.IsZero() {
		t.Fatalf("open issue mapped wrong: %+v", bug)
	}
	if want := []string{"good-first-issue", "m1"}; !slices.Equal(bug.Labels, want) {
		t.Fatalf("labels %q, want %q (type and priority labels go into the fields)", bug.Labels, want)
	}
	if bug.Description != "Crash on start.\n\n```\npanic: nil map\n```" {
		t.Fatalf("description %q", bug.Description)
	}
	if ticket.Milestone(bug) != 1 {
		t.Fatal("the milestone label must rank the ticket")
	}
	log, err := s.Log("gt-gh12")
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range log {
		kinds = append(kinds, string(e.Kind)+":"+e.Actor)
	}
	if want := []string{"create:carol", "link:carol", "comment:bob", "comment:alice"}; !slices.Equal(kinds, want) {
		t.Fatalf("log %q, want %q", kinds, want)
	}
	if log[1].Msg != "https://github.com/acme/app/issues/12" || log[2].Msg != "Reproduced on linux.\nNot on mac." ||
		!log[2].TS.Equal(time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("link or comment wrong: %+v", log)
	}

	feat, err := s.Get("gt-gh7")
	if err != nil {
		t.Fatal(err)
	}
	closed := time.Date(2026, 2, 20, 17, 45, 0, 0, time.UTC)
	if feat.Status != ticket.Closed || feat.Type != "feature" || feat.Priority != 3 || feat.Assignee != "" || !feat.ClosedAt.Equal(closed) {
		t.Fatalf("closed issue mapped wrong: %+v", feat)
	}
	if want := []string{"documentation", "Version-2-m2"}; !slices.Equal(feat.Labels, want) {
		t.Fatalf("labels %q, want %q", feat.Labels, want)
	}
	if feat.Title != "Emoji 🎉 in titles" || !strings.Contains(feat.Description, "## Übersicht") || !strings.Contains(feat.Description, "*日本語*") {
		t.Fatalf("markdown or unicode lost: %q %q", feat.Title, feat.Description)
	}
	log, _ = s.Log("gt-gh7")
	last := log[len(log)-1]
	if last.Kind != ticket.KindStatus || last.From != ticket.Open || last.To != ticket.Closed || !last.TS.Equal(closed) {
		t.Fatalf("want the closing last in the log: %+v", log)
	}
	// the short suffix finds the ticket, as for any other id
	if out, _ := gtix(t, dir, "show", "gh7"); !strings.Contains(out, "gt-gh7") {
		t.Fatalf("show gh7: %q", out)
	}
}

// A re-import of the same issues adds only the new ones with --skip-existing, and refuses
// without it. Issues are found by their URL, so a prefix changed since does not import them
// twice, and imported ids do not change the prefix new ids get.
func TestImportFromGitHubAgainSkipsExisting(t *testing.T) {
	dir := repoWithStore(t)
	t.Setenv("GTIX_PREFIX", "")
	file := writeFile(t, "issues.json", ghFixture)
	gtix(t, dir, "import", "--from", "github", file)
	if _, _, err := gtixErr(t, dir, "import", "--from", "github", file); err == nil || !strings.Contains(err.Error(), "--skip-existing") {
		t.Fatalf("want a refusal of the existing tickets, got %v", err)
	}
	var issues []map[string]any
	if err := json.Unmarshal([]byte(ghFixture), &issues); err != nil {
		t.Fatal(err)
	}
	more := map[string]any{"number": 123456, "title": "new since", "body": "", "state": "OPEN",
		"createdAt": "2026-04-01T00:00:00Z", "updatedAt": "2026-04-01T00:00:00Z", "author": map[string]any{"login": "erin"}}
	data, _ := json.Marshal(append(issues, more))
	out, _ := gtix(t, dir, "import", "--from", "github", "--skip-existing", writeFile(t, "more.json", string(data)))
	if !strings.Contains(out, "imported 1, skipped 2") {
		t.Fatalf("got %q", out)
	}
	s := openIn(t, dir)
	got, err := s.Get("gt-gh123456")
	if err != nil || got.Priority != 2 || got.Type != "task" {
		t.Fatalf("an issue without labels gets the defaults of create: %+v %v", got, err)
	}
	t.Setenv("GTIX_PREFIX", "web")
	if out, _ := gtix(t, dir, "import", "--from", "github", "--skip-existing", file); !strings.Contains(out, "imported 0, skipped 2") {
		t.Fatalf("a changed prefix must not import the issues again: %q", out)
	}
	t.Setenv("GTIX_PREFIX", "")
	if id, _ := gtix(t, dir, "create", "native"); !strings.HasPrefix(strings.TrimSpace(id), "gt-") || strings.Contains(id, "gh") {
		t.Fatalf("new ids must keep the store's format: %q", id)
	}
}

// An issue of another repository with a number imported before is refused rather than
// skipped as if it were the same issue: the error says to set GTIX_PREFIX, which imports it
// under other ids.
func TestImportFromGitHubOtherRepositoryNeedsAPrefix(t *testing.T) {
	dir := repoWithStore(t)
	t.Setenv("GTIX_PREFIX", "")
	gtix(t, dir, "import", "--from", "github", writeFile(t, "issues.json", ghFixture))
	other := `[{"number": 12, "title": "elsewhere", "state": "OPEN", "createdAt": "2026-01-01T00:00:00Z",
	  "url": "https://github.com/acme/lib/issues/12"}]`
	file := writeFile(t, "other.json", other)
	if _, _, err := gtixErr(t, dir, "import", "--from", "github", "--skip-existing", file); err == nil || !strings.Contains(err.Error(), "GTIX_PREFIX") {
		t.Fatalf("want a refusal naming GTIX_PREFIX, got %v", err)
	}
	t.Setenv("GTIX_PREFIX", "lib")
	gtix(t, dir, "import", "--from", "github", file)
	if got, err := openIn(t, dir).Get("lib-gh12"); err != nil || got.Title != "elsewhere" {
		t.Fatalf("%+v %v", got, err)
	}
}

// One issue as `gh issue view --json` prints it (an object, not an array) imports too, under
// the prefix GTIX_PREFIX sets, with the default author for a deleted account.
func TestImportFromGitHubSingleIssue(t *testing.T) {
	dir := repoWithStore(t)
	t.Setenv("GTIX_PREFIX", "web")
	one := `{"number": 3, "title": "Only one", "body": "", "state": "CLOSED", "closedAt": null,
	  "createdAt": "2026-01-01T00:00:00Z", "updatedAt": "2026-01-05T00:00:00Z", "labels": [{"name": "kind/chore"}, {"name": "priority/critical"}]}`
	gtix(t, dir, "import", "--from", "github", writeFile(t, "one.json", one))
	s := openIn(t, dir)
	got, err := s.Get("web-gh3")
	if err != nil {
		t.Fatal(err)
	}
	if got.Type != "chore" || got.Priority != 0 || len(got.Labels) != 0 || !got.ClosedAt.Equal(time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("got %+v (a closed issue without closedAt is closed at its last update)", got)
	}
	log, _ := s.Log("web-gh3")
	if log[0].Actor != "ghost" {
		t.Fatalf("an issue without an author is by ghost, as GitHub shows it: %+v", log[0])
	}
}

// A file with one bad issue writes nothing, also not the good ones before it; a gtix file
// given as GitHub's is refused for its missing numbers.
func TestImportFromGitHubBrokenFileWritesNothing(t *testing.T) {
	dir := repoWithStore(t)
	t.Setenv("GTIX_PREFIX", "")
	before := storeCommits(t, openIn(t, dir))
	bad := `[{"number": 1, "title": "good", "state": "OPEN", "createdAt": "2026-01-01T00:00:00Z"},
	  {"number": 2, "title": "from the future", "state": "OPEN", "createdAt": "2999-01-01T00:00:00Z"}]`
	if _, _, err := gtixErr(t, dir, "import", "--from", "github", writeFile(t, "bad.json", bad)); err == nil || !strings.Contains(err.Error(), "future") {
		t.Fatalf("want a refusal of the future time, got %v", err)
	}
	merged := `[{"number": 1, "title": "good", "state": "MERGED", "createdAt": "2026-01-01T00:00:00Z"}]`
	if _, _, err := gtixErr(t, dir, "import", "--from", "github", writeFile(t, "merged.json", merged)); err == nil || !strings.Contains(err.Error(), "MERGED") {
		t.Fatalf("want a refusal of the state, got %v", err)
	}
	native := `[{"id": "imp-1", "title": "one", "status": "open"}]`
	if _, _, err := gtixErr(t, dir, "import", "--from", "github", writeFile(t, "native.json", native)); err == nil || !strings.Contains(err.Error(), "no number") {
		t.Fatalf("want a refusal of a file that is not gh's, got %v", err)
	}
	s := openIn(t, dir)
	if s.Exists("gt-gh1") || storeCommits(t, s) != before {
		t.Fatal("a refused import wrote something")
	}
	if _, _, err := gtixErr(t, dir, "import", "--from", "jira", writeFile(t, "x.json", "[]")); err == nil || !strings.Contains(err.Error(), "github") {
		t.Fatalf("want the formats named, got %v", err)
	}
}

// A ticket too large to store is refused while the file is checked, before any ticket is
// written: the import is all or nothing.
func TestImportOfAnOversizedTicketWritesNothing(t *testing.T) {
	dir := repoWithStore(t)
	big := strings.Repeat("x", 5<<20)
	in := `[{"id":"bg-1","title":"small","status":"open"},{"id":"bg-2","title":"huge","status":"open","description":"` + big + `"}]`
	f := filepath.Join(t.TempDir(), "big.json")
	if err := os.WriteFile(f, []byte(in), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := gtixErr(t, dir, "import", f); err == nil || !strings.Contains(err.Error(), "shorten the description") {
		t.Fatalf("oversized ticket: %v", err)
	}
	if got, _ := gtix(t, dir, "list", "-A", "--json"); strings.TrimSpace(got) != "[]" {
		t.Fatalf("written anyway: %s", got)
	}
}

// A gtix file's ticket without priority is P2 as with create, one without title is
// refused, and a closed one without closed_at gets its last update as the closing time.
func TestImportDefaultsAndRefusals(t *testing.T) {
	dir := repoWithStore(t)
	f := filepath.Join(t.TempDir(), "in.json")
	os.WriteFile(f, []byte(`[{"id":"im-1","title":"no priority","status":"open"},
	 {"id":"im-2","title":"done","status":"closed","priority":1,"updated":"2026-01-02T00:00:00Z"}]`), 0o644)
	gtix(t, dir, "import", f)
	out, _ := gtix(t, dir, "show", "--json", "im-1")
	if !strings.Contains(out, `"priority": 2`) {
		t.Fatalf("im-1: %s", out)
	}
	out, _ = gtix(t, dir, "show", "--json", "im-2")
	if !strings.Contains(out, `"closed_at": "2026-01-02T00:00:00Z"`) {
		t.Fatalf("im-2: %s", out)
	}
	os.WriteFile(f, []byte(`[{"id":"im-4","title":"no times","status":"closed"}]`), 0o644)
	gtix(t, dir, "import", f)
	if out, _ = gtix(t, dir, "show", "--json", "im-4"); strings.Contains(out, `"closed_at": null`) || !strings.Contains(out, `"closed_at": "`) {
		t.Fatalf("im-4: %s", out)
	}
	os.WriteFile(f, []byte(`[{"id":"im-3","title":" ","status":"open"}]`), 0o644)
	if _, _, err := gtixErr(t, dir, "import", f); err == nil || !strings.Contains(err.Error(), "no title") {
		t.Fatalf("%v", err)
	}
}

// A write that fails halfway through an import takes the import's tickets away again, so
// none of it is left for the next commit.
func TestImportFailingHalfwayLeavesNothing(t *testing.T) {
	dir := repoWithStore(t)
	root := filepath.Join(dir, ".git", "gtix", "tickets")
	os.Mkdir(filepath.Join(root, "im-9.jsonl"), 0o755) // the second ticket's log cannot be written
	f := filepath.Join(t.TempDir(), "in.json")
	os.WriteFile(f, []byte(`[{"id":"im-8","title":"first","status":"open","log":[{"ts":"2026-01-01T00:00:00Z","actor":"a","kind":"create"}]},
	 {"id":"im-9","title":"second","status":"open","log":[{"ts":"2026-01-01T00:00:00Z","actor":"a","kind":"create"}]}]`), 0o644)
	if _, _, err := gtixErr(t, dir, "import", f); err == nil {
		t.Fatal("the import did not fail")
	}
	for _, name := range []string{"im-8.md", "im-8.jsonl", "im-9.md"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			t.Fatalf("%s left behind", name)
		}
	}
}
