package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gtix.dev/internal/digest"
	"gtix.dev/internal/store"
)

// After a sync, the summary line stays first; what someone else did to my tickets is listed
// under "for you", the rest after it, and --json carries every change.
func TestSyncPrintsWhatCameInForMe(t *testing.T) {
	a, b := twoClones(t)
	t.Setenv("GTIX_ACTOR", "bob")
	id := strings.TrimSpace(first(gtix(t, b, "create", "bob's task")))
	gtix(t, b, "start", id)
	gtix(t, b, "sync")
	t.Setenv("GTIX_ACTOR", "alice")
	gtix(t, a, "sync")
	gtix(t, a, "log", id, "--kind", "blocker", "the staging database is gone")
	other := strings.TrimSpace(first(gtix(t, a, "create", "alice's own")))
	gtix(t, a, "sync")

	t.Setenv("GTIX_ACTOR", "bob")
	out, _ := gtix(t, b, "sync")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if lines[0] != "pulled 1, pushed 0 commit(s)" { // alice's two changes squashed into one commit
		t.Fatalf("summary line %q", lines[0])
	}
	want := []string{"for you:", "  " + id + "  blocker by alice: the staging database is gone  · bob's task",
		"also: 1 change(s) on 1 ticket(s)", "  " + other + "  new task P2 by alice  · alice's own"}
	if strings.Join(lines[1:], "\n") != strings.Join(want, "\n") {
		t.Errorf("digest:\n%s\nwant:\n%s", strings.Join(lines[1:], "\n"), strings.Join(want, "\n"))
	}

	t.Setenv("GTIX_ACTOR", "alice")
	gtix(t, a, "close", other, "done elsewhere")
	gtix(t, a, "sync")
	t.Setenv("GTIX_ACTOR", "bob")
	out, _ = gtix(t, b, "sync", "--json")
	var res store.SyncResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if res.Pulled != 1 || len(res.Changes) != 1 || res.Changes[0].Kind != digest.ChangeClosed || res.Changes[0].ForMe || res.Changes[0].Actor != "alice" {
		t.Errorf("json result %+v", res)
	}
	if !strings.Contains(out, `"resolved": []`) || !strings.Contains(out, `"kept": []`) || !strings.Contains(out, `"for_me": false`) {
		t.Errorf("json keys:\n%s", out)
	}
}

// status tells where the tickets are, how far from the remote, what waits for a commit,
// when this clone last synced and how many tickets there are; --json has the same.
func TestStatusReportsStoreRemoteAndCounts(t *testing.T) {
	a, _ := twoClones(t)
	gtix(t, a, "create", "one")
	out, _ := gtix(t, a, "status")
	for _, want := range []string{"tickets  branch gtix of this repository", "remote   origin/gtix, 1 ahead, 0 behind as of the last fetch: gtix sync",
		"changes  all committed", "synced   ", " ago (", "scope    none: every ticket", "count    1 open · 0 in progress · 0 in review · 0 closed"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	gtix(t, a, "sync")
	if out, _ := gtix(t, a, "status"); !strings.Contains(out, "remote   origin/gtix, up to date as of the last fetch") {
		t.Errorf("after the sync:\n%s", out)
	}
	out, _ = gtix(t, a, "status", "--json")
	var st struct {
		Branch   string         `json:"branch"`
		Tracking bool           `json:"tracking"`
		Ahead    int            `json:"ahead"`
		Pending  []string       `json:"pending"`
		LastSync *string        `json:"last_sync"`
		Counts   map[string]int `json:"counts"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if st.Branch != "gtix" || !st.Tracking || st.Ahead != 0 || st.Pending == nil || st.LastSync == nil || st.Counts["open"] != 1 || st.Counts["closed"] != 0 {
		t.Errorf("status json %+v\n%s", st, out)
	}
}

// A clone without a remote, never synced, says how to get one; the scope narrows the counts.
func TestStatusWithoutRemoteInAScope(t *testing.T) {
	dir := repoWithStore(t)
	gtix(t, dir, "create", "free")
	t.Setenv("GTIX_SCOPE", "auth")
	gtix(t, dir, "create", "login")
	out, _ := gtix(t, dir, "status")
	for _, want := range []string{"remote   none: add origin to the repository to sync", "synced   never from this clone",
		"scope    auth (GTIX_SCOPE)", "count    2 open", "in scope: 1 open"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

// status warns on stderr about a ticket file it cannot read, as every command that loads them.
func TestStatusWarnsAboutADamagedTicket(t *testing.T) {
	dir := repoWithStore(t)
	gtix(t, dir, "create", "fine")
	if err := os.WriteFile(filepath.Join(dir, ".git", "gtix", "tickets", "bad-1.md"), []byte("not a ticket"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errOut := gtix(t, dir, "status")
	if !strings.Contains(errOut, "gtix: warning:") || !strings.Contains(errOut, "bad-1") {
		t.Errorf("no warning about bad-1 on stderr: %q", errOut)
	}
	if strings.Contains(out, "warning") {
		t.Errorf("the warning went to stdout:\n%s", out)
	}
}

// A reassignment with the real update command reaches the new assignee as for them, named by
// who made it; claim shows on stderr what its first sync brought in.
func TestSyncDigestOfAReassignmentAndOfClaim(t *testing.T) {
	a, b := twoClones(t)
	t.Setenv("GTIX_ACTOR", "alice")
	id := strings.TrimSpace(first(gtix(t, a, "create", "triage the crash")))
	gtix(t, a, "sync")
	t.Setenv("GTIX_ACTOR", "bob")
	gtix(t, b, "sync")
	t.Setenv("GTIX_ACTOR", "alice")
	gtix(t, a, "update", id, "--assignee", "bob")
	next := strings.TrimSpace(first(gtix(t, a, "create", "next one")))
	gtix(t, a, "sync")

	t.Setenv("GTIX_ACTOR", "bob")
	out, errOut := gtix(t, b, "claim", next)
	if !strings.Contains(errOut, "for you:\n  "+id+"  assigned to bob by alice  · triage the crash") {
		t.Errorf("claim's stderr:\n%s", errOut)
	}
	if strings.Contains(out, "for you") {
		t.Errorf("the digest went to claim's stdout:\n%s", out)
	}
}
