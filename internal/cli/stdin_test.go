package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// withStdin runs gtix with os.Stdin fed from text through a pipe.
func withStdin(t *testing.T, text, dir string, args ...string) (string, string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		w.WriteString(text)
		w.Close()
	}()
	stdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = stdin; r.Close() }()
	return gtixErr(t, dir, args...)
}

// texts returns the description and acceptance of a ticket.
func texts(t *testing.T, dir, id string) (desc, acc string) {
	t.Helper()
	out, _ := gtix(t, dir, "show", id, "--json")
	var v struct {
		Description string `json:"description"`
		Acceptance  string `json:"acceptance"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return v.Description, v.Acceptance
}

// create reads a text field from stdin when its file flag is "-", and when the flag itself
// is "-".
func TestCreateReadsTextFromStdin(t *testing.T) {
	dir := repoWithStore(t)
	out, _, err := withStdin(t, "piped description\n", dir, "create", "a", "--description-file", "-")
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := texts(t, dir, strings.TrimSpace(out)); d != "piped description" {
		t.Errorf("description = %q", d)
	}
	out, _, err = withStdin(t, "piped acceptance", dir, "create", "b", "--acceptance", "-", "-d", "inline")
	if err != nil {
		t.Fatal(err)
	}
	if d, a := texts(t, dir, strings.TrimSpace(out)); d != "inline" || a != "piped acceptance" {
		t.Errorf("description = %q, acceptance = %q", d, a)
	}
}

// update reads stdin once and gives the text to every ticket it changes, also with
// --append.
func TestUpdateGivesStdinToEveryTicket(t *testing.T) {
	dir := repoWithStore(t)
	a := idOf(gtix(t, dir, "create", "a", "--acceptance", "old"))
	b := idOf(gtix(t, dir, "create", "b"))
	if _, _, err := withStdin(t, "shared criteria", dir, "update", a, b, "--acceptance-file", "-"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a, b} {
		if _, acc := texts(t, dir, id); acc != "shared criteria" {
			t.Errorf("%s: acceptance = %q", id, acc)
		}
	}
	if _, _, err := withStdin(t, "more", dir, "update", a, b, "--description", "-", "--append"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a, b} {
		if d, _ := texts(t, dir, id); d != "more" {
			t.Errorf("%s: description = %q", id, d)
		}
	}
	if _, _, err := withStdin(t, "again", dir, "update", a, "--description-file", "-", "--append"); err != nil {
		t.Fatal(err)
	}
	if d, _ := texts(t, dir, a); d != "more\n\nagain" {
		t.Errorf("appended description = %q", d)
	}
}

// A field and its file flag together are refused, also when the file is stdin.
func TestTextFlagAndFileFlagTogetherAreRefused(t *testing.T) {
	dir := repoWithStore(t)
	_, _, err := withStdin(t, "x", dir, "create", "a", "-d", "inline", "--description-file", "-")
	if err == nil || !strings.Contains(err.Error(), "give --description or --description-file, not both") {
		t.Errorf("create: %v", err)
	}
}

// Stdin can feed only one field: with both --description-file - and --acceptance-file -
// the second field would silently get nothing (on update: lose its text), so gtix should
// refuse the command.
func TestStdinForTwoFieldsIsRefused(t *testing.T) {
	dir := repoWithStore(t)
	id := idOf(gtix(t, dir, "create", "a", "--acceptance", "keep me"))
	_, _, err := withStdin(t, "text", dir, "update", id, "--description-file", "-", "--acceptance-file", "-")
	if err == nil || !strings.Contains(err.Error(), "can be read once") {
		t.Fatalf("two fields from stdin were accepted: %v", err)
	}
	if _, acc := texts(t, dir, id); acc != "keep me" {
		t.Fatalf("the refused update changed the acceptance to %q", acc)
	}
	if _, _, err := withStdin(t, "text", dir, "create", "b", "--description", "-", "--acceptance-file", "-"); err == nil {
		t.Fatal("create took two fields from stdin")
	}
}
