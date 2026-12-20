package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// twoClones makes a bare remote and two clones of it, a and b, each with a store: a
// creates the store and pushes it with sync, b's init fetches it. Git config is isolated
// as in repoWithStore.
func twoClones(t *testing.T) (a, b string) {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(cfg, []byte("[user]\n\tname = tester\n\temail = t@example.invalid\n[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GTIX_DIR", "")
	t.Setenv("GTIX_SCOPE", "")
	t.Setenv("GTIX_PREFIX", "")
	root := t.TempDir()
	bare := filepath.Join(root, "remote.git")
	a, b = filepath.Join(root, "a"), filepath.Join(root, "b")
	sh(t, root, "git", "init", "-q", "--bare", bare)
	sh(t, root, "git", "clone", "-q", bare, a)
	sh(t, a, "git", "commit", "-q", "--allow-empty", "-m", "code")
	sh(t, a, "git", "push", "-q", "origin", "main")
	gtix(t, a, "init")
	gtix(t, a, "sync")
	sh(t, root, "git", "clone", "-q", bare, b)
	if out, _ := gtix(t, b, "init"); !strings.Contains(out, "fetched branch gtix from origin") {
		t.Fatalf("the second clone must fetch the store: %q", out)
	}
	return a, b
}

// sync prints what it pulled and pushed: a ticket created in one clone reaches the other.
func TestSyncPushesAndPullsBetweenClones(t *testing.T) {
	a, b := twoClones(t)
	t.Setenv("GTIX_ACTOR", "alice")
	id := strings.TrimSpace(first(gtix(t, a, "create", "from a")))
	if out, _ := gtix(t, a, "sync"); strings.TrimSpace(out) != "pulled 0, pushed 1 commit(s)" {
		t.Errorf("push side: %q", out)
	}
	if out, _ := gtix(t, a, "sync"); strings.TrimSpace(out) != "pulled 0, pushed 0 commit(s)" {
		t.Errorf("nothing to do: %q", out)
	}
	t.Setenv("GTIX_ACTOR", "bob")
	if out, _ := gtix(t, b, "sync"); strings.Split(out, "\n")[0] != "pulled 1, pushed 0 commit(s)" { // the digest follows
		t.Errorf("pull side: %q", out)
	}
	if out, _ := gtix(t, b, "show", id); !strings.Contains(out, "from a") {
		t.Errorf("the ticket did not reach b:\n%s", out)
	}
}

// sync without a remote says that one is needed; a plain --dir store cannot sync at all.
func TestSyncNeedsARemoteAndAGitStore(t *testing.T) {
	dir := repoWithStore(t)
	_, _, err := gtixErr(t, dir, "sync")
	if err == nil || !strings.Contains(err.Error(), `no remote "origin"`) {
		t.Errorf("no remote: %v", err)
	}
	plain := t.TempDir()
	t.Setenv("GTIX_DIR", plain)
	gtix(t, t.TempDir(), "init", "--dir", plain)
	if _, _, err := gtixErr(t, plain, "sync"); err == nil || !strings.Contains(err.Error(), "sync needs a git store") {
		t.Errorf("plain store: %v", err)
	}
}

// claim starts the ticket and pushes the claim at once; the other clone's claim of the
// same ticket is refused because its first sync already sees the ticket started.
func TestClaimRefusesATicketClaimedElsewhere(t *testing.T) {
	a, b := twoClones(t)
	t.Setenv("GTIX_ACTOR", "alice")
	id := strings.TrimSpace(first(gtix(t, a, "create", "shared work")))
	gtix(t, a, "sync")
	t.Setenv("GTIX_ACTOR", "bob")
	gtix(t, b, "sync")

	t.Setenv("GTIX_ACTOR", "alice")
	out, _ := gtix(t, a, "claim", id)
	if !strings.Contains(out, id) || !strings.Contains(out, "in_progress") {
		t.Errorf("claim output: %q", out)
	}
	t.Setenv("GTIX_ACTOR", "bob")
	_, _, err := gtixErr(t, b, "claim", id)
	if err == nil || !strings.Contains(err.Error(), id+" is in_progress: cannot start it") {
		t.Fatalf("b's claim must be refused: %v", err)
	}
	if show, _ := gtix(t, b, "show", id); !strings.Contains(show, "alice") || strings.Contains(show, "bob") {
		t.Errorf("b must see alice's claim, unchanged:\n%s", show)
	}
	// nothing of b's refused claim is waiting to be pushed
	if out, _ := gtix(t, b, "sync"); strings.TrimSpace(out) != "pulled 0, pushed 0 commit(s)" {
		t.Errorf("a refused claim left something behind: %q", out)
	}
}

// claim in a clone without a remote fails on its first sync, before starting anything.
func TestClaimWithoutARemoteStartsNothing(t *testing.T) {
	dir := repoWithStore(t)
	id := strings.TrimSpace(first(gtix(t, dir, "create", "local only")))
	_, _, err := gtixErr(t, dir, "claim", id)
	if err == nil || !strings.Contains(err.Error(), `no remote "origin"`) {
		t.Fatalf("claim without a remote: %v", err)
	}
	if show, _ := gtix(t, dir, "show", id); !strings.Contains(show, "\nopen ·") {
		t.Errorf("the ticket must stay open:\n%s", show)
	}
}

// When the claim cannot be pushed, claim says it started the ticket only locally.
func TestClaimReportsAClaimItCouldNotPush(t *testing.T) {
	a, _ := twoClones(t)
	t.Setenv("GTIX_ACTOR", "alice")
	id := strings.TrimSpace(first(gtix(t, a, "create", "unpushable")))
	gtix(t, a, "sync")
	// fetching still works, pushing goes nowhere
	sh(t, a, "git", "config", "remote.origin.pushurl", filepath.Join(t.TempDir(), "missing.git"))
	_, _, err := gtixErr(t, a, "claim", id)
	if err == nil || !strings.Contains(err.Error(), "started locally but could not push the claim") {
		t.Fatalf("claim with a failing push: %v", err)
	}
	if show, _ := gtix(t, a, "show", id); !strings.Contains(show, "in_progress") {
		t.Errorf("the local start must stay:\n%s", show)
	}
}
