package cli

import (
	"bytes"
	"strings"
	"testing"

	"gtix.dev/internal/store"
)

func idsAsking(t *testing.T, dir, answer string) string {
	t.Helper()
	prev := interactive
	interactive = func() bool { return true }
	t.Cleanup(func() { interactive = prev })
	t.Chdir(dir)
	var out bytes.Buffer
	root := Root()
	root.SetArgs([]string{"ids", "short"})
	root.SetIn(strings.NewReader(answer))
	root.SetOut(&out)
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// gtix ids shows the switch; short shows what it will do and asks (not asked off a terminal
// without --yes; --dry-run changes nothing), then renames; long switches off, renaming nothing.
func TestIDsCommand(t *testing.T) {
	dir := repoWithStore(t)
	id := strings.TrimSpace(first(gtix(t, dir, "create", "one")))
	if out, _ := gtix(t, dir, "ids"); !strings.Contains(out, "short ids: off: new ids get 10 hex digits") {
		t.Fatalf("ids: %s", out)
	}
	if out, _ := gtix(t, dir, "ids", "short", "--dry-run"); !strings.Contains(out, id+" → "+id[:7]) {
		t.Fatalf("dry run: %s", out)
	}
	if _, _, err := gtixErr(t, dir, "ids", "short"); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("not on a terminal: %v", err)
	}
	if out := idsAsking(t, dir, "n\n"); !strings.Contains(out, "nothing changed") {
		t.Fatalf("answered no: %s", out)
	}
	if out, _ := gtix(t, dir, "show", id); !strings.Contains(out, id) {
		t.Fatalf("renamed anyway:\n%s", out)
	}
	if out := idsAsking(t, dir, "y\n"); !strings.Contains(out, "short ids: on, 1 ticket renamed") {
		t.Fatalf("answered yes: %s", out)
	}
	if out, stderr, err := gtixErr(t, dir, "show", id); err != nil || !strings.Contains(out, id[:7]+" ") || !strings.Contains(stderr, "was renamed to "+id[:7]) {
		t.Fatalf("old id: %v\n%s%s", err, out, stderr)
	}
	if out, _ := gtix(t, dir, "ids", "--json"); !strings.Contains(out, `"short": true`) || !strings.Contains(out, `"digits": 4`) {
		t.Fatalf("json: %s", out)
	}
	if n := strings.TrimSpace(first(gtix(t, dir, "create", "two"))); len(n) != 7 {
		t.Fatalf("new id %s", n)
	}
	gtix(t, dir, "ids", "long")
	if n := strings.TrimSpace(first(gtix(t, dir, "create", "three"))); len(n) != 13 {
		t.Fatalf("new id when off %s", n)
	}
	t.Chdir(dir)
	s, _ := store.Open()
	if ids, _ := s.IDs(); len(ids) != 3 || s.ShortIDs() {
		t.Fatalf("off: %v %v", ids, s.ShortIDs())
	}
}
