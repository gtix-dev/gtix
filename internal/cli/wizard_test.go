package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gtix.dev/internal/harness"
	"gtix.dev/internal/store"
)

// bareRepo is a code repository without a store, with git isolated as repoWithStore does it.
func bareRepo(t *testing.T) string {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(cfg, []byte("[user]\n\tname = tester\n\temail = t@example.invalid\n[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GTIX_DIR", "GTIX_SCOPE", "GTIX_REPO", "GTIX_BRANCH"} {
		t.Setenv(k, "")
	}
	dir := t.TempDir()
	sh(t, dir, "git", "init", "-q")
	sh(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "code")
	t.Chdir(dir)
	return dir
}

// fakeEnv finds the commands named on PATH (and gtix), records what it runs, and keeps
// home in a temporary directory.
func fakeEnv(t *testing.T, top string, onPath ...string) (harness.Env, *[]string) {
	var ran []string
	e := installEnv(top)
	e.Home = t.TempDir()
	e.Run = func(_ io.Writer, name string, args ...string) error {
		ran = append(ran, name+" "+strings.Join(args, " "))
		return nil
	}
	e.Look = func(name string) bool { return name == "gtix" || slices.Contains(onPath, name) }
	return e, &ran
}

func answers(lines ...string) (*asker, *strings.Builder) {
	var out strings.Builder
	return &asker{in: bufio.NewReader(strings.NewReader(strings.Join(lines, "\n") + "\n")), out: &out}, &out
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s: %v\n%s", path, err, data)
	}
	return m
}

// The wizard of a first init: a central repository shared through .gtix, the agent
// section, and two harnesses found on the machine connected for the project, by MCP and
// skill. Nothing happens before the summary is confirmed; then all of it does.
func TestWizardSetsUpCentralStoreAndHarnesses(t *testing.T) {
	top := bareRepo(t)
	central := filepath.Join(t.TempDir(), "tickets.git")
	sh(t, top, "git", "init", "-q", "--bare", central)
	e, ran := fakeEnv(t, top, "claude", "codex")
	a, out := answers(
		"3", central, "web", // a central repository, its branch
		"",    // .gtix for teammates: yes
		"",    // AGENTS.md: yes
		"1 2", // the harnesses found: claude and codex (none is chosen for you)
		"3",   // both MCP and skill
		"",    // for this project
		"",    // go ahead
	)
	p, err := wizard(a, store.Inspect(), e)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(top, ".gtix")); err == nil {
		t.Fatal("wrote before the summary was confirmed")
	}
	if strings.Contains(out.String(), "OpenCode") || strings.Contains(out.String(), "Kiro") {
		t.Fatalf("listed tools that are not installed:\n%s", out)
	}
	for _, want := range []string{"Connect which agent tools found on this machine", "1) Claude Code", "2) Codex CLI", "on the branch web of " + central, "write .gtix", "an MCP server entry in .mcp.json", "the gtix skill in .agents/skills"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("the wizard did not say %q:\n%s", want, out)
		}
	}
	var res strings.Builder
	if err := carryOut(&res, p, store.Inspect(), e); err != nil {
		t.Fatalf("%v\n%s", err, res.String())
	}
	s, err := store.Open()
	if err != nil || s.Central != central || s.Branch != "web" {
		t.Fatalf("store: %+v %v", s, err)
	}
	if data, _ := os.ReadFile(filepath.Join(top, ".gtix")); !strings.Contains(string(data), central) {
		t.Fatalf(".gtix: %s", data)
	}
	if data, _ := os.ReadFile(filepath.Join(top, "AGENTS.md")); !strings.Contains(string(data), "gtix claim") {
		t.Fatal("no agent section")
	}
	srv := readJSON(t, filepath.Join(top, ".mcp.json"))["mcpServers"].(map[string]any)["gtix"].(map[string]any)
	if srv["command"] != "gtix" || srv["env"].(map[string]any)["GTIX_ACTOR"] != "claude" {
		t.Fatalf(".mcp.json: %v", srv)
	}
	if data, _ := os.ReadFile(filepath.Join(top, ".codex", "config.toml")); !strings.Contains(string(data), "[mcp_servers.gtix]") {
		t.Fatalf("codex: %s", data)
	}
	for _, sk := range []string{".claude/skills/gtix/SKILL.md", ".agents/skills/gtix/SKILL.md"} {
		if data, _ := os.ReadFile(filepath.Join(top, sk)); !strings.HasPrefix(string(data), "---\nname: gtix\ndescription: ") {
			t.Fatalf("%s: %q", sk, data)
		}
	}
	if len(*ran) != 0 {
		t.Fatalf("a project install ran commands: %q", *ran)
	}
	if strings.Count(res.String(), ".agents/skills") != 1 {
		t.Fatalf("the shared skill was written more than once:\n%s", res.String())
	}
}

// Enter all the way: the branch gtix of this repository, the agent section, and no harness
// when none is found. The end of input before the summary cancels without a trace.
func TestWizardDefaultsAndCancel(t *testing.T) {
	top := bareRepo(t)
	e, _ := fakeEnv(t, top)
	a, out := answers("", "", "") // where, AGENTS.md, go ahead (no tool found: not asked)
	p, err := wizard(a, store.Inspect(), e)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.init != (store.InitOptions{}) || !p.agents || len(p.install) != 0 {
		t.Fatalf("plan: %+v", p)
	}
	if !strings.Contains(out.String(), "No agent tools found on this machine; gtix agents --install <key>") {
		t.Fatalf("no hint when nothing is installed:\n%s", out)
	}
	if !strings.Contains(out.String(), "keep the tickets on the branch gtix of this repository") {
		t.Fatalf("summary:\n%s", out)
	}

	a, _ = answers("2") // another branch, then the input ends
	if _, err := wizard(a, store.Inspect(), e); err != errCancelled {
		t.Fatalf("end of input: %v", err)
	}
	a, _ = answers("", "", "n") // where, AGENTS.md, no at the summary
	if _, err := wizard(a, store.Inspect(), e); err != errCancelled {
		t.Fatalf("no at the summary: %v", err)
	}
	if _, err := os.Stat(filepath.Join(top, ".git", "gtix")); err == nil {
		t.Fatal("a cancelled wizard created the store")
	}
}

// Bad answers are asked again rather than taken: a number out of range, a branch git
// refuses, a repository that would be read as an option.
func TestWizardAsksAgainOnBadAnswers(t *testing.T) {
	top := bareRepo(t)
	e, _ := fakeEnv(t, top)
	a, out := answers("9", "3", "--upload-pack=x", "../t.git", "a..b", "", "n", "n", "none", "")
	p, err := wizard(a, store.Inspect(), e)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p.init.Repo != "../t.git" || p.init.Branch != store.DefaultBranch || p.init.Shared || p.agents {
		t.Fatalf("plan: %+v", p.init)
	}
	for _, want := range []string{"a number from 1 to 4", "may not start with -", "a..b"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("no %q in:\n%s", want, out)
		}
	}
}

// A teammate's clone with .gtix committed: the wizard does not ask where the tickets live,
// it says so; a store set up already is not asked about on a plain init at all.
func TestWizardSkipsWhatTheRepositoryDecided(t *testing.T) {
	top := bareRepo(t)
	sh(t, top, "git", "config", "-f", ".gtix", "gtix.branch", "tickets")
	e, _ := fakeEnv(t, top)
	a, out := answers("", "none", "")
	if _, err := wizard(a, store.Inspect(), e); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out.String(), "Where should the tickets live?") || !strings.Contains(out.String(), "Tickets: on the branch tickets of this repository (.gtix) (already decided here)") {
		t.Fatalf("asked anyway:\n%s", out)
	}
}

// The first init on a terminal runs the wizard; with flags, or not on a terminal, init
// works as before; --wizard asks again in a clone set up already.
func TestInitRunsTheWizardTheFirstTimeOnATerminal(t *testing.T) {
	top := bareRepo(t)
	t.Setenv("HOME", t.TempDir()) // no harness is found
	prev := interactive
	interactive = func() bool { return true }
	t.Cleanup(func() { interactive = prev })
	in := func(s string) {
		r, w, _ := os.Pipe()
		w.WriteString(s)
		w.Close()
		old := os.Stdin
		os.Stdin = r
		t.Cleanup(func() { os.Stdin = old })
	}
	in("\nn\nnone\n\n")
	if _, e, err := gtixErr(t, top, "init"); err != nil || !strings.Contains(e, "Where should the tickets live?") {
		t.Fatalf("%v\n%s", err, e)
	}
	if _, err := os.Stat(filepath.Join(top, ".git", "gtix", "tickets")); err != nil {
		t.Fatal("no store after the wizard")
	}
	if _, e, err := gtixErr(t, top, "init"); err != nil || strings.Contains(e, "Where") {
		t.Fatalf("asked again in a clone set up already: %v %s", err, e)
	}
	in("n\nnone\n\n") // AGENTS.md, harnesses, go ahead
	if _, e, err := gtixErr(t, top, "init", "--wizard"); err != nil || !strings.Contains(e, "Tickets: on the branch gtix of this repository (already decided here)") {
		t.Fatalf("--wizard: %v %s", err, e)
	}
	other := bareRepo(t)
	if _, e, err := gtixErr(t, other, "init", "--branch", "t2"); err != nil || strings.Contains(e, "Where") {
		t.Fatalf("flags: %v %s", err, e)
	}
}

// gtix agents --install connects harnesses without questions; an unknown name is refused
// before anything is written.
func TestAgentsInstall(t *testing.T) {
	top := repoWithStore(t)
	t.Setenv("HOME", t.TempDir())
	if _, _, err := gtixErr(t, top, "agents", "--install", "vscode,nosuch"); err == nil || !strings.Contains(err.Error(), "unknown harness") {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := os.Stat(filepath.Join(top, ".vscode")); err == nil {
		t.Fatal("wrote before refusing")
	}
	out, _ := gtix(t, top, "agents", "--install", "vscode,pi", "--via", "both")
	for _, want := range []string{".vscode/mcp.json: created", ".github/skills: created", ".agents/skills: created"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in:\n%s", want, out)
		}
	}
	if srv := readJSON(t, filepath.Join(top, ".vscode", "mcp.json"))["servers"].(map[string]any)["gtix"].(map[string]any); srv["type"] != "stdio" {
		t.Fatalf("vscode: %v", srv)
	}
	bin := t.TempDir() // a PATH with git only: no harness of this machine is found
	gitPath, _ := exec.LookPath("git")
	os.Symlink(gitPath, filepath.Join(bin, "git"))
	t.Setenv("PATH", bin)
	if _, _, err := gtixErr(t, top, "agents", "--install", "found"); err == nil {
		t.Fatal("found nothing, did not say so")
	}
	if _, _, err := gtixErr(t, top, "agents", "--via", "skill"); err == nil {
		t.Fatal("--via without --install")
	}
}

// init refuses flag combinations it would otherwise ignore.
func TestInitRefusesIgnoredFlags(t *testing.T) {
	top := bareRepo(t)
	for _, args := range [][]string{
		{"init", "--wizard", "--dir", "x"},
		{"init", "--wizard", "--shared"},
		{"init", "--dir", "x", "--repo", "/r.git"},
		{"init", "--dir", "x", "--branch", "b"},
		{"init", "--dir", "x", "--adopt"},
	} {
		if _, _, err := gtixErr(t, top, args...); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	if _, err := os.Stat(filepath.Join(top, "x")); err == nil {
		t.Fatal("made a store anyway")
	}
}

// agents --write does not follow AGENTS.md out of the repository.
func TestAgentsWriteStaysInTheRepository(t *testing.T) {
	top := repoWithStore(t)
	outside := filepath.Join(t.TempDir(), "notes.md")
	os.WriteFile(outside, []byte("mine\n"), 0o644)
	os.Symlink(outside, filepath.Join(top, "AGENTS.md"))
	if _, _, err := gtixErr(t, top, "agents", "--write"); err == nil || !strings.Contains(err.Error(), "leads outside the repository") {
		t.Fatalf("%v", err)
	}
	if data, _ := os.ReadFile(outside); string(data) != "mine\n" {
		t.Fatalf("wrote outside: %s", data)
	}
}

// The plan names what decides it, cleaned: a plain store saved for the repository, and a
// .gtix whose text holds terminal control sequences.
func TestWizardPlanNamesWhatDecides(t *testing.T) {
	top := bareRepo(t)
	sh(t, top, "git", "config", "-f", ".gtix", "gtix.repo", "/tmp/x\x1b[2J\x1b]0;title\x07")
	e, _ := fakeEnv(t, top)
	a, out := answers("", "none", "n")
	wizard(a, store.Inspect(), e)
	if strings.ContainsRune(out.String(), 0x1b) || strings.ContainsRune(out.String(), 0x07) {
		t.Fatalf("control sequences reached the terminal: %q", out)
	}
	os.Remove(filepath.Join(top, ".gtix"))
	dir := filepath.Join(t.TempDir(), "plain")
	sh(t, top, "git", "config", "gtix.dir", dir)
	gtix(t, top, "init", "--dir", dir)
	a, out = answers("", "none", "n")
	wizard(a, store.Inspect(), e)
	if !strings.Contains(out.String(), "Tickets: in the directory "+dir+" (git config gtix.dir)") {
		t.Fatalf("%s", out)
	}
}

// Outside a git repository GTIX_DIR decides where the tickets go, as for every later command.
func TestWizardOutsideGitFollowsGtixDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	t.Chdir(t.TempDir())
	t.Setenv("GTIX_DIR", dir)
	e, _ := fakeEnv(t, "")
	setup := store.Inspect()
	a, out := answers("n", "none", "")
	p, err := wizard(a, setup, e)
	if err != nil || strings.Contains(out.String(), "Directory") || !strings.Contains(out.String(), "(GTIX_DIR)") {
		t.Fatalf("%v\n%s", err, out)
	}
	var w strings.Builder
	if err := carryOut(&w, p, setup, e); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tickets")); err != nil {
		t.Fatalf("no store in GTIX_DIR: %s", w.String())
	}
	if _, err := os.Stat(".gtix-tickets"); err == nil {
		t.Fatal("made a store in the working directory")
	}
}

// The agent tools question chooses none for you: Enter connects none, and asks nothing more.
func TestWizardConnectsNoToolUnchosen(t *testing.T) {
	top := bareRepo(t)
	e, _ := fakeEnv(t, top, "claude", "codex")
	a, out := answers("", "", "", "", "") // where, .gtix, AGENTS.md, the tools, go ahead
	p, err := wizard(a, store.Inspect(), e)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(p.install) != 0 || strings.Contains(out.String(), "How should the agents reach gtix") || !strings.Contains(out.String(), "numbers, all or none [none]") {
		t.Fatalf("Enter connected %d tools:\n%s", len(p.install), out)
	}
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.Contains(l, ") Claude Code") && strings.Contains(l, "*") {
			t.Fatalf("a tool chosen for you: %q", l)
		}
	}
}

// Outside git, the wizard's plain directory is found again by every later command run there
// or below; another name is set up with a warning that only GTIX_DIR finds it.
func TestWizardPlainStoreFoundAgain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GTIX_DIR", "")
	root := t.TempDir()
	t.Chdir(root)
	e, _ := fakeEnv(t, "")
	setup := store.Inspect()
	a, out := answers("", "n", "") // the directory (.gtix-tickets), AGENTS.md, go ahead
	p, err := wizard(a, setup, e)
	if err != nil || strings.Contains(out.String(), "only with GTIX_DIR") {
		t.Fatalf("%v\n%s", err, out)
	}
	var w strings.Builder
	if err := carryOut(&w, p, setup, e); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.String(), "commands find it from "+root) {
		t.Fatalf("init did not say where commands find it: %s", w.String())
	}
	sub := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{root, sub} {
		t.Chdir(d)
		s, err := store.Open()
		if err != nil || s.Root != filepath.Join(root, store.PlainDir) {
			t.Fatalf("from %s: %v %+v", d, err, s)
		}
	}

	// the usual name, but not here or above: commands run here would not find it
	fresh := t.TempDir()
	t.Chdir(fresh)
	a, out = answers("sub/"+store.PlainDir, "n", "n")
	if _, err := wizard(a, store.Inspect(), e); !errors.Is(err, errCancelled) || !strings.Contains(out.String(), "export GTIX_DIR="+filepath.Join(fresh, "sub", store.PlainDir)) {
		t.Fatalf("%v: no warning for sub/.gtix-tickets:\n%s", err, out)
	}

	other := t.TempDir()
	t.Chdir(other)
	a, out = answers("mine", "n", "")
	if p, err = wizard(a, store.Inspect(), e); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out.String(), "export GTIX_DIR="+filepath.Join(other, "mine")) {
		t.Fatalf("no warning for another name:\n%s", out)
	}
	w.Reset()
	if err := carryOut(&w, p, store.Inspect(), e); err != nil || !strings.Contains(w.String(), "only with GTIX_DIR") {
		t.Fatalf("%v: %s", err, w.String())
	}
	if _, err := store.Open(); !errors.Is(err, store.ErrNotInitialized) {
		t.Fatalf("another name found without GTIX_DIR: %v", err)
	}
}
