package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/coderepo"
)

func TestScopeBindingInheritsFromTheBaseBranchAndStaysLocal(t *testing.T) {
	isolateGit(t)
	t.Setenv("GTIX_SCOPE", "")
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	run(t, base, "git", "init", "-q", "--bare", remote)
	a := clone(t, remote, "a")
	dir := a.Repo
	git := func(args ...string) { t.Helper(); run(t, dir, append([]string{"git"}, args...)...) }
	scope := func() coderepo.ScopeInfo {
		t.Helper()
		info, err := coderepo.CurrentScope()
		if err != nil {
			t.Fatal(err)
		}
		return info
	}

	if info := scope(); info.Name != "" || info.How != "unbound" {
		t.Fatalf("fresh branch: %+v", info)
	}
	git("switch", "-q", "-c", "rr.master.feature1-base")
	if err := coderepo.BindScope("rr.master.feature1-base", "feature1"); err != nil {
		t.Fatal(err)
	}
	if info := scope(); info.Name != "feature1" || info.How != "bound" {
		t.Fatalf("bound branch: %+v", info)
	}

	// switch -c from the base (reflog: "Created from HEAD"), then from that branch
	git("switch", "-q", "-c", "parser")
	if info := scope(); info.Name != "feature1" || info.How != "inherited" || info.From != "rr.master.feature1-base" {
		t.Fatalf("switch -c: %+v", info)
	}
	if info := scope(); info.How != "bound" {
		t.Fatalf("inherited scope must be bound on first use: %+v", info)
	}
	git("switch", "-q", "-c", "parser-fix")
	if info := scope(); info.Name != "feature1" || info.From != "parser" {
		t.Fatalf("grandchild: %+v", info)
	}
	// switching away and back within the same second does not change the parent
	git("switch", "-q", "rr.master.feature1-base")
	git("switch", "-q", "-c", "tokenizer")
	git("switch", "-q", "main")
	git("switch", "-q", "tokenizer")
	if info := scope(); info.Name != "feature1" || info.From != "rr.master.feature1-base" {
		t.Fatalf("switch -c then away and back: %+v", info)
	}
	// an explicit start point, created while on another branch
	git("switch", "-q", "main")
	git("branch", "lexer", "rr.master.feature1-base")
	git("switch", "-q", "lexer")
	if info := scope(); info.Name != "feature1" || info.From != "rr.master.feature1-base" {
		t.Fatalf("branch with start point: %+v", info)
	}
	// "git branch x HEAD" (reflog "Created from HEAD", no checkout) takes the branch HEAD was
	// on; a checkout seconds later from another scope's branch must not count as its origin
	git("switch", "-q", "rr.master.feature1-base")
	git("branch", "docs", "HEAD")
	time.Sleep(1100 * time.Millisecond) // reflog times have whole seconds
	git("switch", "-q", "main")
	git("branch", "hb", "HEAD") // created from unbound main
	time.Sleep(2100 * time.Millisecond)
	git("switch", "-q", "rr.master.feature1-base")
	git("switch", "-q", "hb")
	if info := scope(); info.Name != "" || info.How != "unbound" {
		t.Fatalf("hb was created from main and must stay unbound: %+v", info)
	}
	git("switch", "-q", "docs")
	if info := scope(); info.Name != "feature1" || info.From != "rr.master.feature1-base" {
		t.Fatalf("branch HEAD without checkout: %+v", info)
	}
	// "git worktree add -b": the new worktree's HEAD log has no checkout; the creating one does
	git("switch", "-q", "rr.master.feature1-base")
	wt := filepath.Join(base, "wt")
	git("worktree", "add", "-q", "-b", "agent-wt", wt)
	t.Chdir(wt)
	if info := scope(); info.Name != "feature1" || info.From != "rr.master.feature1-base" {
		t.Fatalf("worktree add -b: %+v", info)
	}
	t.Chdir(dir)

	// main is not bound and does not inherit; opting out stops inheritance
	git("switch", "-q", "main")
	if info := scope(); info.Name != "" {
		t.Fatalf("main: %+v", info)
	}
	git("switch", "-q", "rr.master.feature1-base")
	git("switch", "-q", "-c", "spike")
	if err := coderepo.BindScope("spike", ""); err != nil {
		t.Fatal(err)
	}
	if info := scope(); info.Name != "" || info.How != "none" {
		t.Fatalf("opted out: %+v", info)
	}

	// renaming a branch keeps its binding
	git("branch", "-m", "parser", "parser2")
	git("switch", "-q", "parser2")
	if info := scope(); info.Name != "feature1" || info.How != "bound" {
		t.Fatalf("renamed: %+v", info)
	}

	bound := coderepo.ScopeBranches()
	if strings.Join(bound["feature1"], ",") != "agent-wt,docs,lexer,parser-fix,parser2,rr.master.feature1-base,tokenizer" || strings.Join(bound[""], ",") != "spike" {
		t.Errorf("bindings %v", bound)
	}

	// the environment overrides everything
	t.Setenv("GTIX_SCOPE", "other")
	if info := scope(); info.Name != "other" {
		t.Fatalf("env: %+v", info)
	}

	// nothing of it is in a commit, the index, the work tree or the remote
	git("push", "-q", "origin", "--all")
	for _, d := range []string{dir, remote} {
		out, err := os.ReadFile(filepath.Join(d, "config"))
		if d == dir {
			out, err = os.ReadFile(filepath.Join(d, ".git", "config"))
		}
		if err != nil {
			t.Fatal(err)
		}
		if has := strings.Contains(string(out), "gtixScope"); has != (d == dir) {
			t.Errorf("%s config has a binding: %v", d, has)
		}
	}
	log, _ := codeGitIn(t, remote, "log", "--all", "-p")
	status, _ := codeGitIn(t, dir, "status", "--porcelain")
	if strings.Contains(log, "feature1") || status != "" {
		t.Errorf("binding leaked into history or work tree: status %q", status)
	}
}

func codeGitIn(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	return git(dir, args...)
}

func TestWorktreesInheritWithoutCheckoutsAndNotByGuess(t *testing.T) {
	isolateGit(t)
	t.Setenv("GTIX_SCOPE", "")
	repo := filepath.Join(t.TempDir(), "r")
	run(t, filepath.Dir(repo), "git", "init", "-q", "-b", "main", repo) // main never checked out
	run(t, repo, "git", "commit", "-q", "--allow-empty", "-m", "one")
	t.Chdir(repo)
	scopeIn := func(dir string) coderepo.ScopeInfo {
		t.Helper()
		t.Chdir(dir)
		info, err := coderepo.CurrentScope()
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	if err := coderepo.BindScope("main", "f0"); err != nil {
		t.Fatal(err)
	}
	wts := t.TempDir()
	// from a worktree whose HEAD log has no checkout entry
	run(t, repo, "git", "worktree", "add", "-q", "-b", "wtb", filepath.Join(wts, "wtb"))
	if info := scopeIn(filepath.Join(wts, "wtb")); info.Name != "f0" || info.From != "main" {
		t.Fatalf("worktree add -b from a fresh repository: %+v", info)
	}
	// a base worktree that moved on to its own commit, and a child worktree made from it
	run(t, repo, "git", "worktree", "add", "-q", "-b", "base1", filepath.Join(wts, "base1"))
	run(t, filepath.Join(wts, "base1"), "git", "commit", "-q", "--allow-empty", "-m", "base")
	if err := coderepo.BindScope("base1", "f1"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	run(t, filepath.Join(wts, "base1"), "git", "worktree", "add", "-q", "-b", "child", filepath.Join(wts, "child"))
	if info := scopeIn(filepath.Join(wts, "child")); info.Name != "f1" || info.From != "base1" {
		t.Fatalf("worktree add -b from a worktree made by worktree add -b: %+v", info)
	}
	// worktrees made one after another from main: all candidates are in scope f0
	run(t, repo, "git", "worktree", "add", "-q", "-b", "a1", filepath.Join(wts, "a1"))
	time.Sleep(1100 * time.Millisecond)
	run(t, repo, "git", "worktree", "add", "-q", "-b", "a2", filepath.Join(wts, "a2"))
	if info := scopeIn(filepath.Join(wts, "a2")); info.Name != "f0" {
		t.Fatalf("parallel worktrees of one scope must inherit it: %+v", info)
	}
	// base2 still on main's commit: made from base2's worktree, the parent cannot be told
	run(t, repo, "git", "worktree", "add", "-q", "-b", "base2", filepath.Join(wts, "base2"))
	if err := coderepo.BindScope("base2", "f2"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	run(t, filepath.Join(wts, "base2"), "git", "worktree", "add", "-q", "-b", "child2", filepath.Join(wts, "child2"))
	if info := scopeIn(filepath.Join(wts, "child2")); info.Name != "" || info.How != "unbound" {
		t.Fatalf("an ambiguous parent must leave the branch unbound, not guess: %+v", info)
	}
}
