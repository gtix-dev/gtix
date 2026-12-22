package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

// The CLI takes the labels and log kinds the MCP server takes, no others; a label made
// before the check can still be removed.
func TestLabelsAndKindsAreChecked(t *testing.T) {
	dir := repoWithStore(t)
	out, _ := gtix(t, dir, "create", "first", "-l", "ok,fine")
	id := strings.TrimSpace(out)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"create", "second", "-l", "two words"}, `"two words" is not a label`},
		{[]string{"update", id, "--add-label", "a b"}, `"a b" is not a label`},
		{[]string{"update", id, "-l", "x\ty"}, `is not a label`},
		{[]string{"log", id, "went on", "-k", "Big Decision"}, `"Big Decision" is not an entry kind`},
		{[]string{"log", id, "went on", "-k", ""}, `"" is not an entry kind`},
	} {
		_, _, err := gtixErr(t, dir, c.args...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.args, err, c.want)
		}
	}
	gtix(t, dir, "log", id, "went on", "-k", "decision")
	gtix(t, dir, "update", id, "--add-label", "more", "--rm-label", "fine")
	if out, _ := gtix(t, dir, "show", id); !strings.Contains(out, "labels: ok, more\n") {
		t.Fatalf("labels after the changes:\n%s", out)
	}
}

// An imported ticket's labels are checked as those given on the command line.
func TestImportChecksLabels(t *testing.T) {
	it := &ImportTicket{}
	it.Ticket.ID, it.Ticket.Title, it.Ticket.Status, it.Ticket.Labels = "gt-1", "x", "open", []string{"fine", "not fine"}
	if err := validateImport(it); err == nil || !strings.Contains(err.Error(), `"not fine" is not a label`) {
		t.Fatalf("import took a bad label: %v", err)
	}
	it.Ticket.Labels = []string{"fine"}
	if err := validateImport(it); err != nil {
		t.Fatal(err)
	}
}

// A GitHub label of separators only is dropped, one gtix cannot keep (too long) is left out
// with a note; the issue is imported all the same.
func TestImportFromGitHubLeavesOutBadLabels(t *testing.T) {
	dir := repoWithStore(t)
	long := strings.Repeat("😀", 26) // 104 bytes
	issues := `[{"number": 7, "title": "Odd labels", "state": "OPEN", "createdAt": "2026-03-01T08:00:00Z", "updatedAt": "2026-03-01T08:00:00Z",
		"labels": [{"name": ", ;"}, {"name": "` + long + `"}, {"name": "kept one"}]}]`
	_, errOut := gtix(t, dir, "import", "--from", "github", writeFile(t, "issues.json", issues))
	if !strings.Contains(errOut, "gtix: note: issue #7: label left out:") {
		t.Errorf("no note for the long label:\n%s", errOut)
	}
	out, _ := gtix(t, dir, "list", "-A")
	if !strings.Contains(out, "Odd labels") {
		t.Fatalf("the issue was not imported:\n%s", out)
	}
	var id string
	for l := range strings.SplitSeq(out, "\n") {
		if strings.Contains(l, "Odd labels") {
			id = strings.Fields(l)[1]
		}
	}
	if show, _ := gtix(t, dir, "show", id); !strings.Contains(show, "labels: kept-one\n") {
		t.Fatalf("labels:\n%s", show)
	}
}

// An imported log entry's kind is checked as gtix log -k checks it.
func TestImportChecksLogKinds(t *testing.T) {
	it := &ImportTicket{}
	it.Ticket.ID, it.Ticket.Title, it.Ticket.Status = "gt-1", "x", "open"
	it.Log = []ticket.Entry{{TS: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Kind: "Big Decision"}}
	if err := validateImport(it); err == nil || !strings.Contains(err.Error(), `"Big Decision" is not an entry kind`) {
		t.Fatalf("import took a bad kind: %v", err)
	}
}

// edit refuses a new label the CLI would refuse, and keeps one the ticket had already.
func TestEditChecksNewLabels(t *testing.T) {
	dir := repoWithStore(t)
	out, _ := gtix(t, dir, "create", "first", "-l", "ok")
	id := strings.TrimSpace(out)
	editor := filepath.Join(t.TempDir(), "editor.sh")
	os.WriteFile(editor, []byte("#!/bin/sh\nawk '{print} /^    - ok$/ {print \"    - two words\"}' \"$1\" > \"$1.new\" && mv \"$1.new\" \"$1\"\n"), 0o755)
	t.Setenv("EDITOR", editor)
	if _, _, err := gtixErr(t, dir, "edit", id); err == nil || !strings.Contains(err.Error(), `"two words" is not a label`) {
		t.Fatalf("edit took a bad label: %v", err)
	}
}

// A label made before the check (written into the file here) survives an edit of something
// else, and --rm-label takes it away.
func TestOldBadLabelStaysUntilRemoved(t *testing.T) {
	dir := repoWithStore(t)
	out, _ := gtix(t, dir, "create", "first", "-l", "ok")
	id := strings.TrimSpace(out)
	p := filepath.Join(dir, ".git", "gtix", "tickets", id+".md")
	b, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(b), "    - ok\n", "    - ok\n    - two words\n", 1)), 0o644)
	editor := filepath.Join(t.TempDir(), "editor.sh")
	os.WriteFile(editor, []byte("#!/bin/sh\nawk '{ if ($0 ~ /^title: /) print \"title: Second\"; else print }' \"$1\" > \"$1.new\" && mv \"$1.new\" \"$1\"\n"), 0o755)
	t.Setenv("EDITOR", editor)
	gtix(t, dir, "edit", id)
	if show, _ := gtix(t, dir, "show", id); !strings.Contains(show, "Second") || !strings.Contains(show, "labels: ok, two words\n") {
		t.Fatalf("after the edit:\n%s", show)
	}
	gtix(t, dir, "update", id, "--rm-label", "two words")
	if show, _ := gtix(t, dir, "show", id); !strings.Contains(show, "labels: ok\n") {
		t.Fatalf("after --rm-label:\n%s", show)
	}
}
