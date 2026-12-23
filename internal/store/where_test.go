package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

// codeClone clones remote as name, with one code commit pushed, without a store.
func codeClone(t *testing.T, remote, name string) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(remote), name)
	run(t, filepath.Dir(remote), "git", "clone", "-q", remote, name)
	if _, err := os.Stat(filepath.Join(dir, "README")); err != nil {
		run(t, dir, "sh", "-c", "echo code > README && git add README && git commit -qm code && git push -q origin HEAD")
	}
	t.Chdir(dir)
	return dir
}

func bare(t *testing.T, base, name string) string {
	t.Helper()
	base = realPath(base) // as git reports paths: a temporary directory may be a link (macOS)
	p := filepath.Join(base, name)
	run(t, base, "git", "init", "-q", "--bare", p)
	return p
}

func addTicket(t *testing.T, s *Store, id, title string) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	put(t, s, &ticket.Ticket{ID: id, Title: title, Status: ticket.Open, Type: "task", Created: now, Updated: now},
		ticket.Entry{TS: now, Ticket: id, Actor: "a", Kind: ticket.KindCreate})
}

// refsMatching lists the refs of the repository at dir whose name contains part.
func refsMatching(t *testing.T, dir, part string) []string {
	t.Helper()
	var got []string
	for r := range strings.FieldsSeq(out(t, dir, "for-each-ref", "--format=%(refname)")) {
		if strings.Contains(r, part) {
			got = append(got, r)
		}
	}
	return got
}

// With a central repository the tickets never enter the code repository: after creating
// and syncing tickets, not even git push --all or --mirror of the code repository brings a
// ticket ref to its (public) origin. The central repository has them.
func TestCentralRepositoryNeverLeaksIntoTheCode(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	public, central := bare(t, base, "public.git"), bare(t, base, "tickets.git")
	code := codeClone(t, public, "code")
	s, how, err := InitWith(InitOptions{Repo: central, Branch: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Central != central || s.Branch != "web" || filepath.Base(s.Root) != "gtix" || !strings.Contains(how, central) {
		t.Fatalf("store %+v (%s)", s, how)
	}
	addTicket(t, s, "pv-1", "secret plan")
	if _, err := s.Sync(); err != nil {
		t.Fatal(err)
	}
	if got := out(t, central, "show", "web:tickets/pv-1.md"); !strings.Contains(got, "secret plan") {
		t.Fatalf("central repository has no ticket:\n%s", got)
	}

	run(t, code, "git", "push", "-q", "--all", "origin")
	mirror := bare(t, base, "mirror.git")
	run(t, code, "git", "push", "-q", "--mirror", mirror)
	for _, dir := range []string{code, public, mirror} {
		for _, part := range []string{"gtix", "web", "tickets"} {
			if refs := refsMatching(t, dir, part); len(refs) > 0 {
				t.Fatalf("%s has ticket refs: %v", dir, refs)
			}
		}
	}
	if pinned := out(t, code, "config", "--get", "gtix.repo"); pinned != central {
		t.Fatalf("gtix.repo = %q", pinned)
	}

	// opened again, it is the same store, and Where says where the tickets are
	again, err := Open()
	if err != nil || again.Central != central || again.Branch != "web" || again.Root != s.Root {
		t.Fatalf("reopened: %+v %v", again, err)
	}
	if w := again.Where(); w != "branch web of "+central {
		t.Fatalf("Where: %q", w)
	}
}

// --shared writes .gtix; a teammate's init reads it, says so, pins it, and sees the same
// tickets. A later change of .gtix is not followed: gtix warns and keeps what init pinned.
func TestSharedSettingsFileIsReadOnInitAndPinned(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	public, central := bare(t, base, "public.git"), bare(t, base, "tickets.git")
	a := codeClone(t, public, "a")
	s, _, err := InitWith(InitOptions{Repo: central, Branch: "web", Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	addTicket(t, s, "sh-1", "shared work")
	if _, err := s.Sync(); err != nil {
		t.Fatal(err)
	}
	run(t, a, "sh", "-c", "git add .gtix && git commit -qm 'tickets live in the central repository' && git push -q")

	b := codeClone(t, public, "b")
	sb, how, err := InitWith(InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if sb.Central != central || sb.Branch != "web" || !strings.Contains(how, ".gtix") || !strings.Contains(how, "fetched branch web") {
		t.Fatalf("teammate store %+v (%s)", sb, how)
	}
	if got, err := sb.Get("sh-1"); err != nil || got.Title != "shared work" {
		t.Fatalf("teammate does not see the ticket: %v %v", got, err)
	}

	var notes []string
	prev := SetNotify(func(m string) { notes = append(notes, m) })
	t.Cleanup(func() { SetNotify(prev) })
	other := bare(t, base, "elsewhere.git")
	run(t, b, "git", "config", "-f", ".gtix", "gtix.repo", other)
	reopened, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Central != central {
		t.Fatalf("followed the changed .gtix to %s", reopened.Central)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], other) || !strings.Contains(notes[0], "keeps what init pinned") {
		t.Fatalf("no warning about the changed .gtix: %q", notes)
	}
}

// A store an earlier version made, on the branch gtix.dev in .git/gtix.dev without a format
// marker, opens unchanged: the same branch, the same directory, and its next change adds
// the marker. Nothing is moved.
func TestEarlierGtixDevStoreKeepsWorking(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	code := codeClone(t, bare(t, base, "public.git"), "code")
	legacy := filepath.Join(code, ".git", LegacyBranch)
	run(t, code, "git", "worktree", "add", "-q", "--orphan", "-b", LegacyBranch, legacy)
	run(t, legacy, "sh", "-c", "mkdir tickets && touch tickets/.keep && git add -A && git commit -qm 'gtix: init'")

	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if s.Root != legacy || s.Branch != LegacyBranch {
		t.Fatalf("opened %s on %s", s.Root, s.Branch)
	}
	addTicket(t, s, "old-1", "still here")
	if f := out(t, code, "show", LegacyBranch+":"+FormatFile); f != "1" {
		t.Fatalf("format marker %q", f)
	}
	if refs := refsMatching(t, code, "refs/heads/gtix"); len(refs) != 1 || refs[0] != "refs/heads/gtix.dev" {
		t.Fatalf("branches %v, want only gtix.dev", refs)
	}
	if _, err := os.Stat(filepath.Join(code, ".git", DefaultBranch)); err == nil {
		t.Fatal("a .git/gtix directory appeared next to the earlier store")
	}
	if s2, how, err := InitWith(InitOptions{}); err != nil || s2.Root != legacy || !strings.Contains(how, "already initialized") {
		t.Fatalf("init on the earlier store: %v %q", err, how)
	}
}

// A fresh clone of a repository whose origin has the earlier branch gtix.dev adopts it,
// in .git/gtix.dev where earlier versions on the same machine look; a repository without
// tickets gets the branch gtix.
func TestFreshCloneAdoptsTheBranchOriginHas(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	public := bare(t, base, "public.git")
	a := codeClone(t, public, "a")
	if _, _, err := InitWith(InitOptions{Branch: LegacyBranch}); err != nil {
		t.Fatal(err)
	}
	sa, _ := Open()
	addTicket(t, sa, "lg-1", "on the earlier branch")
	if _, err := sa.Sync(); err != nil {
		t.Fatal(err)
	}
	_ = a

	codeClone(t, public, "b")
	sb, how, err := InitWith(InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if sb.Branch != LegacyBranch || filepath.Base(sb.Root) != LegacyBranch || !strings.Contains(how, "fetched branch gtix.dev") {
		t.Fatalf("adopted %s at %s (%s)", sb.Branch, sb.Root, how)
	}
	if _, err := sb.Get("lg-1"); err != nil {
		t.Fatal(err)
	}

	codeClone(t, bare(t, base, "fresh.git"), "c")
	sc, _, err := InitWith(InitOptions{})
	if err != nil || sc.Branch != DefaultBranch || filepath.Base(sc.Root) != DefaultBranch {
		t.Fatalf("fresh repository: %+v %v", sc, err)
	}
}

// Several projects share one central repository, a branch each: a second project's init
// creates its branch there without touching the first's.
func TestCentralRepositoryHoldsABranchPerProject(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	central := bare(t, base, "tickets.git")
	codeClone(t, bare(t, base, "web.git"), "web")
	sw, _, err := InitWith(InitOptions{Repo: central, Branch: "web"})
	if err != nil {
		t.Fatal(err)
	}
	addTicket(t, sw, "w-1", "web work")
	if _, err := sw.Sync(); err != nil {
		t.Fatal(err)
	}
	codeClone(t, bare(t, base, "api.git"), "api")
	sa, how, err := InitWith(InitOptions{Repo: central, Branch: "api"})
	if err != nil || !strings.Contains(how, "created branch api") {
		t.Fatalf("api: %v %q", err, how)
	}
	addTicket(t, sa, "a-1", "api work")
	if _, err := sa.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := sa.Get("w-1"); err == nil {
		t.Fatal("the api project sees the web project's ticket")
	}
	if got := out(t, central, "for-each-ref", "--format=%(refname)", "refs/heads"); got != "refs/heads/api\nrefs/heads/web" {
		t.Fatalf("central branches:\n%s", got)
	}
}

// A repository that already keeps tickets on a branch of its own is not switched to a
// central repository behind the user's back; neither is a store already set up elsewhere.
func TestInitRefusesToMoveTickets(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	central := bare(t, base, "tickets.git")
	codeClone(t, bare(t, base, "public.git"), "code")
	if _, _, err := InitWith(InitOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := InitWith(InitOptions{Repo: central}); err == nil || !strings.Contains(err.Error(), "does not move tickets") {
		t.Fatalf("switched an existing store to a central repository: %v", err)
	}
	if _, _, err := InitWith(InitOptions{Branch: "other"}); err == nil || !strings.Contains(err.Error(), "does not move tickets") {
		t.Fatalf("switched an existing store to another branch: %v", err)
	}

	// the store directory removed by hand, the branch is still there: central is refused
	s, _ := Open()
	run(t, s.Repo, "git", "worktree", "remove", "--force", s.Root)
	if _, _, err := InitWith(InitOptions{Repo: central}); err == nil || !strings.Contains(err.Error(), "already keeps tickets on its branch gtix") {
		t.Fatalf("central over an existing ticket branch: %v", err)
	}
}

// A central clone deleted by hand is cloned again on the next command, from what init pinned.
func TestMissingCentralCloneIsRestored(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	central := bare(t, base, "tickets.git")
	codeClone(t, bare(t, base, "public.git"), "code")
	s, _, err := InitWith(InitOptions{Repo: central})
	if err != nil {
		t.Fatal(err)
	}
	addTicket(t, s, "rs-1", "pushed before the loss")
	if _, err := s.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(s.Root); err != nil {
		t.Fatal(err)
	}
	var notes []string
	prev := SetNotify(func(m string) { notes = append(notes, m) })
	t.Cleanup(func() { SetNotify(prev) })
	again, err := Open()
	if err != nil || again.Central != central {
		t.Fatalf("restore: %+v %v", again, err)
	}
	if _, err := again.Get("rs-1"); err != nil || len(notes) != 1 || !strings.Contains(notes[0], "set it up again") {
		t.Fatalf("ticket %v, notes %q", err, notes)
	}
}

// Repository and branch values that git would read as options, or that run commands, are
// refused before git sees them.
func TestRepositoryAndBranchAreValidated(t *testing.T) {
	isolateGit(t)
	for _, bad := range []string{"--upload-pack=touch /tmp/x", "-oProxyCommand=x", "ext::sh -c touch% /tmp/x", "fd::3", "a\nb"} {
		if err := ValidateRepo(bad); err == nil {
			t.Errorf("repository %q accepted", bad)
		}
	}
	for _, good := range []string{"git@github.com:acme/tickets.git", "https://example.com/t.git", "/srv/tickets.git", "../tickets"} {
		if err := ValidateRepo(good); err != nil {
			t.Errorf("repository %q refused: %v", good, err)
		}
	}
	for _, bad := range []string{"-x", "a..b", "a b", "x.lock"} {
		if err := ValidateBranch(bad); err == nil {
			t.Errorf("branch %q accepted", bad)
		}
	}
	codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	run(t, ".", "git", "config", "-f", ".gtix", "gtix.repo", "--upload-pack=touch /tmp/x")
	if _, _, err := InitWith(InitOptions{}); err == nil || !strings.Contains(err.Error(), "may not start with -") {
		t.Fatalf("a .gtix naming an option: %v", err)
	}
}

// A store of a newer format is read, but not changed: an old gtix on one machine must not
// damage what a newer one wrote.
func TestNewerFormatIsReadButNotChanged(t *testing.T) {
	s, tk, _ := one(t)
	if err := os.WriteFile(filepath.Join(s.Root, FormatFile), []byte(strconv.Itoa(FormatVersion+1)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(tk.ID); err != nil {
		t.Fatalf("reading a newer store: %v", err)
	}
	tk.Title = "changed"
	err := s.Mutate("change", func() error { return s.Put(tk) })
	if !errors.Is(err, ErrNewerFormat) || !strings.Contains(err.Error(), "upgrade gtix") {
		t.Fatalf("changed a newer store: %v", err)
	}
	if got, _ := s.Get(tk.ID); got.Title == "changed" {
		t.Fatal("the ticket was written")
	}
	if _, err := s.Sync(); !errors.Is(err, ErrNewerFormat) {
		t.Fatalf("synced a newer store: %v", err)
	}
	if err := os.WriteFile(filepath.Join(s.Root, FormatFile), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Mutate("change", func() error { return nil }); err == nil || !strings.Contains(err.Error(), "not a format version") {
		t.Fatalf("an unreadable marker: %v", err)
	}
}

// A checkout of a central ticket repository given as GTIX_DIR is a git store, whatever its
// branch is called: the format marker says so.
func TestGtixDirCheckoutOfACentralBranch(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	central := bare(t, base, "tickets.git")
	codeClone(t, bare(t, base, "public.git"), "code")
	s, _, err := InitWith(InitOptions{Repo: central, Branch: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sync(); err != nil {
		t.Fatal(err)
	}
	co := filepath.Join(base, "checkout")
	run(t, base, "git", "clone", "-q", "--branch", "web", central, co)
	t.Setenv("GTIX_DIR", co)
	d, err := Open()
	if err != nil || !d.Git || d.Branch != "web" {
		t.Fatalf("GTIX_DIR checkout: %+v %v", d, err)
	}
}

func TestParseGitVersion(t *testing.T) {
	for in, want := range map[string][3]int{
		"git version 2.43.0":                    {2, 43, 0},
		"git version 2.39.3 (Apple Git-146)":    {2, 39, 3},
		"git version 2.42.0.windows.2":          {2, 42, 0},
		"git version 2.45.1.473.g83b5d8e1c0e1d": {2, 45, 1},
	} {
		if got, err := parseGitVersion(in); err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	if _, err := parseGitVersion("hub version 1"); err == nil {
		t.Error("read a version from nonsense")
	}
}

// A frontmatter key a newer gtix wrote survives this one's writes: an edit, and a sync that
// resolves a conflict on the ticket, keep it on both clones.
func TestUnknownFrontmatterKeySurvivesEditAndConflict(t *testing.T) {
	a, b, dirA, dirB, tk := twoClones(t)
	t.Chdir(dirA)
	md := filepath.Join(a.Root, "tickets", tk.ID+".md")
	if err := a.Mutate("newer field", func() error {
		data, err := os.ReadFile(md)
		if err != nil {
			return err
		}
		return os.WriteFile(md, []byte(strings.Replace(string(data), "\npriority: 2\n", "\npriority: 2\nestimate: 3\n", 1)), 0o644)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}

	// both change the ticket; b changes it last, so b's side wins the conflict
	t.Chdir(dirA)
	ta, _ := a.Get(tk.ID)
	ta.Title, ta.Updated = "from a", tk.Updated.Add(time.Minute)
	if err := a.Mutate("a", func() error { return a.Put(ta) }); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirB)
	tb, _ := b.Get(tk.ID)
	tb.Title, tb.Updated = "from b", tk.Updated.Add(2*time.Minute)
	if err := b.Mutate("b", func() error { return b.Put(tb) }); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dirA)
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Store{a, b} {
		data, _ := os.ReadFile(filepath.Join(s.Root, "tickets", tk.ID+".md"))
		if !strings.Contains(string(data), "title: from b") || !strings.Contains(string(data), "estimate: 3") {
			t.Fatalf("%s:\n%s", s.Root, data)
		}
	}
}

// A changed .gtix is adopted on request, and only once nothing of the current store would be
// lost: unpushed work is refused, synced work is left on origin, and the clone then uses
// what .gtix says. A plain init says that .gtix changed instead of saying nothing.
func TestInitAdoptsAChangedSettingsFile(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	oldC, newC := bare(t, base, "old.git"), bare(t, base, "new.git")
	code := codeClone(t, bare(t, base, "public.git"), "code")
	s, _, err := InitWith(InitOptions{Repo: oldC})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sync(); err != nil {
		t.Fatal(err)
	}
	run(t, code, "git", "config", "-f", ".gtix", "gtix.repo", newC)
	run(t, code, "git", "config", "-f", ".gtix", "gtix.branch", "web")
	if _, how, err := InitWith(InitOptions{}); err != nil || !strings.Contains(how, "gtix init --adopt") || !strings.Contains(how, newC) {
		t.Fatalf("init on a changed .gtix: %v %q", err, how)
	}

	addTicket(t, s, "ad-1", "not pushed yet")
	if _, _, err := InitWith(InitOptions{Adopt: true}); err == nil || !strings.Contains(err.Error(), "not on origin") {
		t.Fatalf("adopted over unpushed work: %v", err)
	}
	if _, err := s.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := InitWith(InitOptions{Adopt: true, Branch: "x"}); err == nil {
		t.Fatal("--adopt with --branch")
	}
	n, _, err := InitWith(InitOptions{Adopt: true})
	if err != nil || n.Central != newC || n.Branch != "web" {
		t.Fatalf("adopt: %+v %v", n, err)
	}
	if got := out(t, code, "config", "--get", "gtix.repo"); got != newC {
		t.Fatalf("pinned %q", got)
	}
	if got := out(t, oldC, "show", DefaultBranch+":tickets/ad-1.md"); !strings.Contains(got, "not pushed yet") {
		t.Fatal("the old repository lost the ticket")
	}
}

// A store on the default branch with a .gtix naming another place: init points at --adopt
// rather than at deleting things by hand.
func TestInitOnDefaultStoreSuggestsAdopt(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	code := codeClone(t, bare(t, base, "public.git"), "code")
	if _, _, err := InitWith(InitOptions{}); err != nil {
		t.Fatal(err)
	}
	run(t, code, "git", "config", "-f", ".gtix", "gtix.branch", "other")
	if _, _, err := InitWith(InitOptions{}); err == nil || !strings.Contains(err.Error(), "gtix init --adopt") {
		t.Fatalf("%v", err)
	}
}

// --shared makes .gtix say exactly where this clone keeps its tickets: an earlier repository
// does not linger, and the default needs (and keeps) no file.
func TestSharedWritesExactlyTheSettings(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	code := codeClone(t, bare(t, base, "public.git"), "code")
	if _, how, err := InitWith(InitOptions{Shared: true}); err != nil || !strings.Contains(how, "the default needs no .gtix") {
		t.Fatalf("%v %q", err, how)
	}
	if _, err := os.Stat(filepath.Join(code, ".gtix")); err == nil {
		t.Fatal("wrote an empty .gtix")
	}
	run(t, code, "git", "config", "-f", ".gtix", "gtix.repo", "git@old:tickets.git")
	if w, err := WriteSettingsFile(code, Settings{Branch: "web"}); err != nil || !strings.HasPrefix(w, "wrote ") {
		t.Fatalf("%v %q", err, w)
	}
	if got := out(t, code, "config", "-f", ".gtix", "--list"); got != "gtix.branch=web" {
		t.Fatalf(".gtix: %q", got)
	}
	if w, _ := WriteSettingsFile(code, Settings{}); !strings.Contains(w, "removed") {
		t.Fatalf("%q", w)
	}
	if _, err := os.Stat(filepath.Join(code, ".gtix")); err == nil {
		t.Fatal(".gtix kept for the default")
	}
}

// A push refused by a hook or a branch rule is not a race with another clone: it is
// reported as it is, not retried.
func TestPushRejectedTellsRacesFromRefusals(t *testing.T) {
	for msg, race := range map[string]bool{
		" ! [rejected]        gtix -> gtix (fetch first)":                    true,
		" ! [rejected]        gtix -> gtix (non-fast-forward)":               true,
		" ! [remote rejected] gtix -> gtix (pre-receive hook declined)":      false,
		" ! [remote rejected] gtix -> gtix (protected branch hook declined)": false,
		"fatal: Could not read from remote repository.":                      false,
	} {
		if got := pushRejected(errors.New(msg)); got != race {
			t.Errorf("%q: %v", msg, got)
		}
	}
}

// A marker of 0 or below is not a version: it is refused like text, not rewritten.
func TestFormatMarkerBelowOneIsRefused(t *testing.T) {
	s, _, _ := one(t)
	os.WriteFile(filepath.Join(s.Root, FormatFile), []byte("0\n"), 0o644)
	if err := s.Mutate("x", func() error { return nil }); err == nil || !strings.Contains(err.Error(), "not a format version") {
		t.Fatalf("%v", err)
	}
}

// Adopting from a branch of the code repository to a central repository works, and the
// code repository is left without ticket refs of its own.
func TestAdoptFromBranchToCentral(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	central := bare(t, base, "tickets.git")
	code := codeClone(t, bare(t, base, "public.git"), "code")
	s, _, err := InitWith(InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	addTicket(t, s, "mv-1", "on the branch")
	if _, err := s.Sync(); err != nil {
		t.Fatal(err)
	}
	run(t, code, "git", "config", "-f", ".gtix", "gtix.repo", filepath.Join(base, "nowhere.git"))
	if _, _, err := InitWith(InitOptions{Adopt: true}); err == nil || !strings.Contains(err.Error(), "cannot reach") {
		t.Fatalf("adopted an unreachable repository: %v", err)
	}
	if _, err := Open(); err != nil {
		t.Fatalf("the clone was left without its store: %v", err)
	}
	run(t, code, "git", "config", "-f", ".gtix", "gtix.repo", central)
	n, _, err := InitWith(InitOptions{Adopt: true})
	if err != nil || n.Central != central {
		t.Fatalf("adopt: %+v %v", n, err)
	}
	if refs := refsMatching(t, code, "refs/heads/gtix"); len(refs) != 0 {
		t.Fatalf("ticket refs left in the code repository: %v", refs)
	}
	if _, err := Open(); err != nil {
		t.Fatal(err)
	}
}

// A branch that holds code is not taken for tickets: init --branch main, or a .gtix naming
// a code branch, is refused before anything is committed onto it.
func TestInitRefusesACodeBranch(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	code := codeClone(t, bare(t, base, "public.git"), "code")
	run(t, code, "git", "branch", "develop")
	before := out(t, code, "rev-parse", "develop")
	if _, _, err := InitWith(InitOptions{Branch: "develop"}); err == nil || !strings.Contains(err.Error(), "holds no tickets") {
		t.Fatalf("%v", err)
	}
	run(t, code, "sh", "-c", "mkdir -p tickets && touch tickets/x && git add tickets && git commit -qm 'a code dir named tickets' && git branch withtickets")
	if _, _, err := InitWith(InitOptions{Branch: "withtickets"}); err == nil || !strings.Contains(err.Error(), "shares history") {
		t.Fatalf("%v", err)
	}
	if out(t, code, "rev-parse", "develop") != before {
		t.Fatal("committed onto the code branch")
	}
}

// A plain store in GTIX_DIR at the top of a code repository stays plain after its first
// change: its own format marker does not make the code branch a ticket branch.
func TestGtixDirPlainStoreInACodeRepositoryStaysPlain(t *testing.T) {
	isolateGit(t)
	code := codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	if _, _, err := InitWith(InitOptions{Dir: code}); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(code, "secret.txt"), []byte("x"), 0o644)
	t.Setenv("GTIX_DIR", code)
	for i := range 2 {
		s, err := Open()
		if err != nil || s.Git {
			t.Fatalf("open %d: git=%v %v", i, s != nil && s.Git, err)
		}
		addTicket(t, s, fmt.Sprintf("pl-%d", i), "plain")
	}
	if got := out(t, code, "log", "--oneline"); strings.Count(got, "\n") != 0 {
		t.Fatalf("committed to the code branch:\n%s", got)
	}
}

// A central clone that lost its tickets/ directory is checked out again, not deleted and
// cloned anew: commits not pushed yet survive.
func TestCentralCloneMissingTicketsKeepsUnpushedWork(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	central := bare(t, base, "tickets.git")
	codeClone(t, bare(t, base, "public.git"), "code")
	s, _, err := InitWith(InitOptions{Repo: central})
	if err != nil {
		t.Fatal(err)
	}
	addTicket(t, s, "un-1", "not pushed")
	os.RemoveAll(filepath.Join(s.Root, "tickets"))
	again, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := again.Get("un-1"); err != nil {
		t.Fatalf("the unpushed ticket is gone: %v", err)
	}
}

// Sync looks at the format of what it fetched: a store origin's newer gtix upgraded is not
// rebased onto and pushed to by an older one.
func TestSyncRefusesANewerFormatOnOrigin(t *testing.T) {
	a, b, dirA, dirB, _ := twoClones(t)
	t.Chdir(dirA)
	run(t, a.Root, "sh", "-c", fmt.Sprintf("echo %d > .gtix-format && git commit -qam 'format 2' && git push -q", FormatVersion+1))
	t.Chdir(dirB)
	addTicket(t, b, "fm-1", "older clone's work")
	if _, err := b.Sync(); !errors.Is(err, ErrNewerFormat) {
		t.Fatalf("synced onto a newer format: %v", err)
	}
	if got := out(t, dirA, "-C", a.Root, "log", "-1", "--format=%s", "origin/"+DefaultBranch); got != "format 2" {
		t.Fatalf("pushed onto it: %s", got)
	}
}

// A store directory deleted by hand is set up again from what init saved for the clone,
// not from .gtix, which only init reads.
func TestMissingStoreDoesNotFollowTheSettingsFile(t *testing.T) {
	isolateGit(t)
	code := codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	s, _, err := InitWith(InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	run(t, code, "git", "config", "-f", ".gtix", "gtix.branch", "other")
	run(t, code, "git", "worktree", "remove", "--force", s.Root)
	again, err := Open()
	if err != nil || again.Branch != DefaultBranch {
		t.Fatalf("%+v %v", again, err)
	}
	if refs := refsMatching(t, code, "refs/heads/other"); len(refs) != 0 {
		t.Fatalf("followed .gtix: %v", refs)
	}
}

// Text from .gtix is cleaned before it reaches the terminal, and a branch from the user's
// global configuration is not taken for this clone's pin.
func TestSettingsFileTextIsCleanedAndPinsAreLocal(t *testing.T) {
	isolateGit(t)
	code := codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	if _, _, err := InitWith(InitOptions{}); err != nil {
		t.Fatal(err)
	}
	run(t, code, "git", "config", "-f", ".gtix", "gtix.branch", "x\x1b[2Jy")
	var notes []string
	prev := SetNotify(func(m string) { notes = append(notes, m) })
	t.Cleanup(func() { SetNotify(prev) })
	if _, err := Open(); err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || strings.ContainsRune(notes[0], 0x1b) {
		t.Fatalf("%q", notes)
	}
	run(t, code, "git", "config", "--global", "gtix.branch", "elsewhere")
	if p := pinned(code); p.Branch != "" {
		t.Fatalf("took the global gtix.branch: %q", p.Branch)
	}
}

// A relative --repo is the path from where init runs, not from inside .git.
func TestRelativeRepoIsFromTheWorkingDirectory(t *testing.T) {
	isolateGit(t)
	base := realPath(t.TempDir()) // codeClone works from there
	bare(t, base, "tickets.git")
	codeClone(t, bare(t, base, "public.git"), "code")
	s, _, err := InitWith(InitOptions{Repo: "../tickets.git"})
	if err != nil || s.Central != filepath.Join(base, "tickets.git") {
		t.Fatalf("%+v %v", s, err)
	}
}

// --shared does not write through a .gtix that is a link out of the repository.
func TestSharedDoesNotFollowALinkOut(t *testing.T) {
	isolateGit(t)
	code := codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	outside := filepath.Join(t.TempDir(), "x")
	os.WriteFile(outside, nil, 0o644)
	os.Symlink(outside, filepath.Join(code, ".gtix"))
	if _, err := WriteSettingsFile(code, Settings{Branch: "web"}); err == nil {
		t.Fatal("wrote through the link")
	}
}

// A plain directory init saves for the repository (the wizard's choice) is where later
// commands find the tickets.
func TestPinnedPlainDirectory(t *testing.T) {
	isolateGit(t)
	code := codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	dir := filepath.Join(t.TempDir(), "notes")
	if _, how, err := InitWith(InitOptions{Dir: dir, PinDir: true}); err != nil || !strings.Contains(how, "gtix.dir") {
		t.Fatalf("%v %q", err, how)
	}
	s, err := Open()
	if err != nil || s.Root != dir || s.Git {
		t.Fatalf("%+v %v", s, err)
	}
	if !Inspect().Store {
		t.Fatal("the wizard would ask again")
	}
	_ = code
}

// A relative repository in .gtix is from the repository's top: init, the warning and adopt
// all read it so, and --shared writes a relative --repo as a relative path, for teammates.
func TestSettingsFileRelativeRepository(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	central := bare(t, base, "tickets.git")
	code := codeClone(t, bare(t, base, "public.git"), "code")
	s, how, err := InitWith(InitOptions{Repo: "../tickets.git", Branch: "web", Shared: true})
	if err != nil || s.Central != central {
		t.Fatalf("%+v %v", s, err)
	}
	if got := out(t, code, "config", "-f", ".gtix", "gtix.repo"); got != "../tickets.git" {
		t.Fatalf(".gtix has %q (%s)", got, how)
	}
	var notes []string
	prev := SetNotify(func(m string) { notes = append(notes, m) })
	t.Cleanup(func() { SetNotify(prev) })
	if _, err := Open(); err != nil || len(notes) != 0 {
		t.Fatalf("%v %q", err, notes)
	}
	if _, how, err := InitWith(InitOptions{Adopt: true}); err != nil || !strings.Contains(how, "already initialized") {
		t.Fatalf("adopt re-did the store: %q %v", how, err)
	}
}

// A .gtix that leaves the branch out means the default: a store on another branch differs.
func TestSettingsFileWithoutBranchIsTheDefault(t *testing.T) {
	isolateGit(t)
	code := codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	if _, _, err := InitWith(InitOptions{Branch: "web", Shared: true}); err != nil {
		t.Fatal(err)
	}
	run(t, code, "git", "config", "-f", ".gtix", "--unset", "gtix.branch")
	run(t, code, "git", "config", "-f", ".gtix", "gtix.other", "x") // the file stays
	var notes []string
	prev := SetNotify(func(m string) { notes = append(notes, m) })
	t.Cleanup(func() { SetNotify(prev) })
	if _, err := Open(); err != nil || len(notes) != 1 || !strings.Contains(notes[0], "branch gtix of this repository") {
		t.Fatalf("%v %q", err, notes)
	}
}

// init in a repository that keeps its tickets in a plain directory (gtix.dir) opens that
// store and sets up no other.
func TestInitKeepsThePinnedPlainDirectory(t *testing.T) {
	isolateGit(t)
	code := codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	dir := filepath.Join(t.TempDir(), "notes")
	if _, _, err := InitWith(InitOptions{Dir: dir, PinDir: true}); err != nil {
		t.Fatal(err)
	}
	s, how, err := InitWith(InitOptions{})
	if err != nil || s.Root != dir || !strings.Contains(how, "gtix.dir") {
		t.Fatalf("%+v %q %v", s, how, err)
	}
	if refs := refsMatching(t, code, "refs/heads/gtix"); len(refs) != 0 {
		t.Fatal("set up a second store")
	}
	if _, _, err := InitWith(InitOptions{Branch: "web"}); err == nil || !strings.Contains(err.Error(), "gtix.dir") {
		t.Fatalf("%v", err)
	}
}

// init --shared in a clone set up from a .gtix with a relative repository keeps it relative.
func TestSharedKeepsTheRelativeRepositoryOfTheFile(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	bare(t, base, "tickets.git")
	code := codeClone(t, bare(t, base, "public.git"), "code")
	run(t, code, "git", "config", "-f", ".gtix", "gtix.repo", "../tickets.git")
	run(t, code, "git", "config", "-f", ".gtix", "gtix.branch", "web")
	if _, _, err := InitWith(InitOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := InitWith(InitOptions{Shared: true}); err != nil {
		t.Fatal(err)
	}
	if got := out(t, code, "config", "-f", ".gtix", "gtix.repo"); got != "../tickets.git" {
		t.Fatalf(".gtix now has %q", got)
	}
}

// A GTIX_DIR clone of a central repository says which one, as .git/gtix does.
func TestGtixDirCloneNamesItsCentralRepository(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	central := bare(t, base, "tickets.git")
	codeClone(t, bare(t, base, "public.git"), "code")
	s, _, err := InitWith(InitOptions{Repo: central, Branch: "web"})
	if err != nil {
		t.Fatal(err)
	}
	addTicket(t, s, "cd-1", "x")
	if _, err := s.Sync(); err != nil {
		t.Fatal(err)
	}
	checkout := filepath.Join(base, "checkout")
	run(t, base, "git", "clone", "-q", "-b", "web", central, checkout)
	t.Setenv("GTIX_DIR", checkout)
	g, err := Open()
	if err != nil || g.Where() != "branch web of "+central {
		t.Fatalf("%v %q", err, g.Where())
	}
}

// A plain store in GTIX_DIR is made and opened without git, as with --dir.
func TestGtixDirPlainStoreNeedsNoGit(t *testing.T) {
	prev := gitVersion
	gitVersion = func() ([3]int, error) { return [3]int{2, 30, 0}, nil } // too old for a git store
	t.Cleanup(func() { gitVersion = prev })
	dir := filepath.Join(t.TempDir(), "store")
	t.Chdir(t.TempDir())
	t.Setenv("GTIX_DIR", dir)
	if s, _, err := InitWith(InitOptions{}); err != nil || s.Git {
		t.Fatalf("%+v %v", s, err)
	}
	if _, how, err := InitWith(InitOptions{}); err != nil || !strings.Contains(how, "already initialized") {
		t.Fatalf("%q %v", how, err)
	}
	if !Inspect().Store {
		t.Fatal("init would run the wizard for a store set up already")
	}
}

// A GTIX_DIR checkout of a ticket branch needs a git new enough: init says so, and does not
// pass it off as a plain store that every later command then refuses.
func TestGtixDirCheckoutWithAnOldGitFails(t *testing.T) {
	isolateGit(t)
	dir := filepath.Join(t.TempDir(), "checkout")
	run(t, t.TempDir(), "git", "init", "-q", "-b", "web", dir)
	run(t, dir, "sh", "-c", "mkdir tickets && touch tickets/.keep && echo 1 > .gtix-format && git add -A && git commit -qm store")
	prev := gitVersion
	gitVersion = func() ([3]int, error) { return [3]int{2, 39, 0}, nil }
	t.Cleanup(func() { gitVersion = prev })
	t.Setenv("GTIX_DIR", dir)
	if s, how, err := InitWith(InitOptions{}); err == nil || !strings.Contains(err.Error(), "git 2.42") {
		t.Fatalf("%+v %q %v", s, how, err)
	}
}

// With GTIX_DIR set, init does not set up a store elsewhere that GTIX_DIR would hide.
func TestGtixDirRefusesInitFlags(t *testing.T) {
	isolateGit(t)
	codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	t.Setenv("GTIX_DIR", filepath.Join(t.TempDir(), "plain"))
	if _, _, err := InitWith(InitOptions{Branch: "web"}); err == nil || !strings.Contains(err.Error(), "GTIX_DIR names the store") {
		t.Fatalf("%v", err)
	}
}

// Without git, init and every command say so, not that this is no repository.
func TestMissingGitIsReported(t *testing.T) {
	isolateGit(t)
	codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	prev := gitVersion
	gitVersion = func() ([3]int, error) { return [3]int{}, errors.New("git is not installed or not on PATH") }
	t.Cleanup(func() { gitVersion = prev })
	t.Setenv("PATH", t.TempDir())
	if _, _, err := InitWith(InitOptions{}); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("init: %v", err)
	}
	if _, err := Open(); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("open: %v", err)
	}
}

// Open, init and the wizard's Inspect take the store's place from locate: for each thing
// that can decide it they agree, and init sets up no second store.
func TestOneOrderEverywhere(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, code string) string // returns the store's root
	}{
		{"GTIX_DIR", func(t *testing.T, code string) string {
			d := filepath.Join(t.TempDir(), "env")
			t.Setenv("GTIX_DIR", d)
			if _, _, err := InitWith(InitOptions{}); err != nil {
				t.Fatal(err)
			}
			return d
		}},
		{"gtix.dir", func(t *testing.T, code string) string {
			d := filepath.Join(t.TempDir(), "pinned")
			if _, _, err := InitWith(InitOptions{Dir: d, PinDir: true}); err != nil {
				t.Fatal(err)
			}
			return d
		}},
		{"gtix.dir relative, set by hand", func(t *testing.T, code string) string {
			run(t, code, "git", "config", "gtix.dir", "notes")
			if _, _, err := InitWith(InitOptions{}); err != nil { // sets it up there
				t.Fatal(err)
			}
			return filepath.Join(code, "notes")
		}},
		{"the repository's store", func(t *testing.T, code string) string {
			s, _, err := InitWith(InitOptions{})
			if err != nil {
				t.Fatal(err)
			}
			return s.Root
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			isolateGit(t)
			code := codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
			root := c.setup(t, code)
			os.MkdirAll(filepath.Join(code, "sub"), 0o755)
			t.Chdir(filepath.Join(code, "sub")) // from anywhere in the repository
			s, err := Open()
			if err != nil || s.Root != root {
				t.Fatalf("Open: %+v %v, want %s", s, err, root)
			}
			if again, how, err := InitWith(InitOptions{}); err != nil || again.Root != root || !strings.Contains(how, "already initialized") {
				t.Fatalf("init: %+v %q %v", again, how, err)
			}
			if in := Inspect(); !in.Store || !in.Decided() {
				t.Fatalf("Inspect: %+v", in)
			}
			if c.name != "the repository's store" {
				if _, _, err := InitWith(InitOptions{Branch: "web"}); err == nil {
					t.Fatal("init --branch set up a store nothing opens")
				}
				if _, _, err := InitWith(InitOptions{Dir: filepath.Join(t.TempDir(), "other")}); err == nil {
					t.Fatal("init --dir set up a store nothing opens")
				}
				if refs := refsMatching(t, code, "refs/heads/"); len(refs) != 1 {
					t.Fatalf("a ticket branch was made: %v", refs)
				}
			}
		})
	}
}

// A plain store saved for the repository and deleted since: commands say init sets it up,
// and init does (it does not send the user back to itself).
func TestPinnedPlainDirectoryDeleted(t *testing.T) {
	isolateGit(t)
	codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	d := filepath.Join(t.TempDir(), "pinned")
	if _, _, err := InitWith(InitOptions{Dir: d, PinDir: true}); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(d)
	if _, err := Open(); err == nil || !strings.Contains(err.Error(), "`gtix init` sets it up") {
		t.Fatalf("%v", err)
	}
	if _, _, err := InitWith(InitOptions{}); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(); err != nil || s.Root != d {
		t.Fatalf("%+v %v", s, err)
	}
}

// A plain directory is not saved for a repository that has its store already; one made
// without saving says how commands find it.
func TestPlainDirectoryNextToTheRepositoryStore(t *testing.T) {
	isolateGit(t)
	codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	if _, _, err := InitWith(InitOptions{}); err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(t.TempDir(), "notes")
	if _, _, err := InitWith(InitOptions{Dir: d, PinDir: true}); err == nil || !strings.Contains(err.Error(), "second one") {
		t.Fatalf("%v", err)
	}
	if _, how, err := InitWith(InitOptions{Dir: d}); err != nil || !strings.Contains(how, "GTIX_DIR="+d) {
		t.Fatalf("%q %v", how, err)
	}
}

// A GTIX_DIR checkout of a ticket branch needs a working git to open as well: without one
// it is not taken for a plain store.
func TestGtixDirCheckoutOpensOnlyWithGit(t *testing.T) {
	isolateGit(t)
	dir := filepath.Join(t.TempDir(), "checkout")
	run(t, t.TempDir(), "git", "init", "-q", "-b", "web", dir)
	run(t, dir, "sh", "-c", "mkdir tickets && touch tickets/.keep && echo 1 > .gtix-format && git add -A && git commit -qm store")
	prev := gitVersion
	gitVersion = func() ([3]int, error) { return [3]int{2, 39, 0}, nil }
	t.Cleanup(func() { gitVersion = prev })
	t.Setenv("GTIX_DIR", dir)
	if s, err := Open(); err == nil || !strings.Contains(err.Error(), "git 2.42") {
		t.Fatalf("%+v %v", s, err)
	}
}

// A repository git refuses to read (owned by somebody else, say) is reported as such, not as
// no repository.
func TestUnreadableRepositoryIsReported(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"fatal: detected dubious ownership in repository at '/x'\" >&2\nexit 128\n"), 0o755)
	prev := gitVersion
	gitVersion = func() ([3]int, error) { return [3]int{2, 45, 0}, nil }
	t.Cleanup(func() { gitVersion = prev })
	t.Setenv("PATH", bin)
	t.Setenv("GTIX_DIR", "")
	if _, err := Open(); err == nil || !strings.Contains(err.Error(), "dubious ownership") {
		t.Fatalf("open: %v", err)
	}
	if _, _, err := InitWith(InitOptions{}); err == nil || !strings.Contains(err.Error(), "dubious ownership") {
		t.Fatalf("init: %v", err)
	}
}

// A plain store at a code repository's top opens with any git: the minimum version is for
// git stores. Without git gtix cannot tell, and says so instead of guessing.
func TestGtixDirPlainStoreAtACodeTopWithAnOldGit(t *testing.T) {
	isolateGit(t)
	code := codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	if _, _, err := InitWith(InitOptions{Dir: code}); err != nil {
		t.Fatal(err)
	}
	prev := gitVersion
	t.Cleanup(func() { gitVersion = prev })
	t.Setenv("GTIX_DIR", code)
	gitVersion = func() ([3]int, error) { return [3]int{2, 39, 0}, nil }
	if s, err := Open(); err != nil || s.Git {
		t.Fatalf("old git: %+v %v", s, err)
	}
	gitVersion = func() ([3]int, error) { return [3]int{}, errors.New("git is not installed or not on PATH") }
	if _, err := Open(); err == nil || !strings.Contains(err.Error(), "needs git") {
		t.Fatalf("no git: %v", err)
	}
}

// Whether this is a repository is read from git's message in the C locale, whatever the
// user's: a translated git would word it differently.
func TestRepositoryLookupIgnoresTheLocale(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "git"), []byte(`#!/bin/sh
if [ "$LC_ALL" = C ]; then echo "fatal: not a git repository (or any of the parent directories): .git" >&2
else echo "fatal: kein Git-Repository" >&2; fi
exit 128
`), 0o755)
	prev := gitVersion
	gitVersion = func() ([3]int, error) { return [3]int{2, 45, 0}, nil }
	t.Cleanup(func() { gitVersion = prev })
	t.Setenv("PATH", bin)
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	t.Setenv("GTIX_DIR", "")
	if _, err := Open(); !errors.Is(err, ErrNotInitialized) {
		t.Fatalf("%v", err)
	}
}

// init --repo ../x --shared from a working directory reached through a symbolic link (as
// every temporary directory on macOS) writes ../x, not a path between two spellings.
func TestSharedRelativeRepositoryThroughALink(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	bare(t, base, "tickets.git")
	codeClone(t, bare(t, base, "public.git"), "code")
	link := filepath.Join(t.TempDir(), "link")
	os.Symlink(realPath(base), link)
	t.Chdir(filepath.Join(link, "code"))
	if _, _, err := InitWith(InitOptions{Repo: "../tickets.git", Shared: true}); err != nil {
		t.Fatal(err)
	}
	if got := out(t, filepath.Join(link, "code"), "config", "-f", ".gtix", "gtix.repo"); got != "../tickets.git" {
		t.Fatalf(".gtix has %q", got)
	}
}

// A fresh clone of a repository that keeps its tickets on a branch needs no init: the first
// command sets the store up from the branch the clone has from origin, under the current
// name or the earlier one.
func TestFreshCloneSetsUpTheStoreFromOrigin(t *testing.T) {
	for _, branch := range []string{DefaultBranch, LegacyBranch} {
		t.Run(branch, func(t *testing.T) {
			isolateGit(t)
			remote := bare(t, t.TempDir(), "remote.git")
			a := clone(t, remote, "a")
			addTicket(t, a, "rp-1", "from a")
			if _, err := a.Sync(); err != nil {
				t.Fatal(err)
			}
			if branch != DefaultBranch {
				run(t, remote, "git", "branch", "-m", DefaultBranch, branch)
			}
			run(t, filepath.Dir(remote), "git", "clone", "-q", remote, "b")
			t.Chdir(filepath.Join(filepath.Dir(remote), "b"))
			var notes []string
			prev := SetNotify(func(m string) { notes = append(notes, m) })
			t.Cleanup(func() { SetNotify(prev) })
			s, err := Open()
			if err != nil {
				t.Fatal(err)
			}
			if s.Branch != branch || filepath.Base(s.Root) != branch {
				t.Fatalf("branch %s at %s, want %s", s.Branch, s.Root, branch)
			}
			if _, err := os.Stat(filepath.Join(s.Root, "tickets", "rp-1.md")); err != nil {
				t.Fatalf("the tickets from origin are missing: %v", err)
			}
			if len(notes) != 1 || !strings.Contains(notes[0], "first use in this clone") || !strings.Contains(notes[0], "origin/"+branch) {
				t.Fatalf("%q", notes)
			}
		})
	}
}

// Without a ticket branch on origin a fresh clone still needs init; with a .gtix it is init's
// to read, and the error says so instead of setting up a branch store.
func TestFreshCloneWithoutTicketBranchOrWithSettingsFile(t *testing.T) {
	isolateGit(t)
	code := codeClone(t, bare(t, t.TempDir(), "public.git"), "code")
	if _, err := Open(); !errors.Is(err, ErrNotInitialized) {
		t.Fatalf("no ticket branch: %v", err)
	}
	run(t, code, "git", "config", "-f", ".gtix", "gtix.repo", "../tickets.git")
	_, err := Open()
	if !errors.Is(err, ErrNotInitialized) || !strings.Contains(err.Error(), ".gtix") {
		t.Fatalf("with .gtix: %v", err)
	}
	if refs := refsMatching(t, code, "refs/heads/"+DefaultBranch); len(refs) != 0 {
		t.Fatalf("set up a branch store: %v", refs)
	}
}

// Outside git the nearest .gtix-tickets (here or above) is the store; one further down is
// set up rather than refused, and wins below it. Inside a repository the repository's store
// decides, never a .gtix-tickets around it; GTIX_DIR beats all.
func TestNearestPlainStore(t *testing.T) {
	isolateGit(t)
	t.Setenv("GTIX_DIR", "")
	root := t.TempDir()
	t.Chdir(root)
	if _, how, err := InitWith(InitOptions{Dir: PlainDir}); err != nil || !strings.Contains(how, "commands find it from "+root) {
		t.Fatalf("%v: %s", err, how)
	}
	sub := filepath.Join(root, "x", "y")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if s, err := Open(); err != nil || s.Root != filepath.Join(root, PlainDir) {
		t.Fatalf("from below: %v %+v", err, s)
	}
	t.Chdir(filepath.Join(root, "x"))
	if _, _, err := InitWith(InitOptions{Dir: PlainDir}); err != nil {
		t.Fatalf("a store below another refused: %v", err)
	}
	t.Chdir(sub)
	if s, err := Open(); err != nil || s.Root != filepath.Join(root, "x", PlainDir) {
		t.Fatalf("the nearest: %v %+v", err, s)
	}
	elsewhere := filepath.Join(t.TempDir(), "s")
	t.Setenv("GTIX_DIR", elsewhere)
	if p, err := locate(); err != nil || p.dir != elsewhere {
		t.Fatalf("GTIX_DIR: %v %+v", err, p)
	}
	// another user's .gtix-tickets (in /tmp, say) is passed over, and its flags get the plain answer
	t.Setenv("GTIX_DIR", "")
	t.Chdir(sub)
	prev := ownedByMe
	ownedByMe = func(string) bool { return false }
	_, err := Open()
	ownedByMe = prev
	if !errors.Is(err, ErrNotInitialized) || !strings.Contains(err.Error(), "gtix init --dir "+PlainDir) {
		t.Fatalf("another user's store: %v", err)
	}
	if _, _, err := InitWith(InitOptions{Repo: "x"}); err == nil || !strings.Contains(err.Error(), "not inside a git repository") {
		t.Fatalf("--repo below a store: %v", err)
	}
	if os.Geteuid() != 0 && (ownedByMe("/") || !ownedByMe(root)) {
		t.Fatalf("owner: / %v, %s %v", ownedByMe("/"), root, ownedByMe(root))
	}
	t.Setenv("GTIX_DIR", "")
	repo := filepath.Join(root, "repo")
	run(t, root, "git", "init", "-q", repo)
	t.Chdir(repo)
	if p, err := locate(); err != nil || p.dir != "" {
		t.Fatalf("in a repository: %v %+v", err, p)
	}
}

// A repository git refuses to read is said so, not passed over for a .gtix-tickets above it.
func TestRefusedRepositoryIsNotPassedOver(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, PlainDir, "tickets"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"fatal: detected dubious ownership in repository at '$PWD'\" >&2\nexit 128\n"), 0o755)
	prev := gitVersion
	gitVersion = func() ([3]int, error) { return [3]int{2, 45, 0}, nil }
	t.Cleanup(func() { gitVersion = prev })
	t.Setenv("PATH", bin)
	t.Setenv("GTIX_DIR", "")
	t.Chdir(root)
	if _, err := Open(); err == nil || !strings.Contains(err.Error(), "dubious ownership") {
		t.Fatalf("%v", err)
	}
}
