package harness

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const skill = "---\nname: gtix\ndescription: d\n---\n<!-- mine:v2 -->\nbody\n"

func testEnv(t *testing.T, onPath ...string) (Env, *[]string) {
	var ran []string
	return Env{
		Top: t.TempDir(), Home: t.TempDir(), Skill: skill, SkillMarker: "<!-- mine:",
		Run: func(_ io.Writer, name string, args ...string) error {
			ran = append(ran, name+" "+strings.Join(args, " "))
			return nil
		},
		Look: func(name string) bool { return slices.Contains(onPath, name) },
	}, &ran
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

func all(t *testing.T, keys ...string) []Harness {
	var hs []Harness
	for _, k := range keys {
		h, ok := ByKey(k)
		if !ok {
			t.Fatalf("no harness %s", k)
		}
		hs = append(hs, h)
	}
	return hs
}

// Every registered harness is complete: a way to find it, and something to install for a
// project or for the user. A new harness file that forgets one fails here.
func TestEveryHarnessIsComplete(t *testing.T) {
	for _, h := range All() {
		if len(h.Bins)+len(h.Dirs) == 0 {
			t.Errorf("%s: nothing to find it by", h.Key)
		}
		if h.ProjectMCP == nil && len(h.ProjectSkills) == 0 && h.UserMCP == nil && len(h.UserSkills) == 0 {
			t.Errorf("%s: nothing to install", h.Key)
		}
		if h.UserMCP == nil && len(h.UserSkills) == 0 {
			t.Errorf("%s: nothing for the user", h.Key)
		}
		for _, p := range append(slices.Clone(h.ProjectSkills), h.UserSkills...) {
			if strings.Contains(p, "gtix") {
				t.Errorf("%s: skill directory %s names the skill; Steps adds gtix/SKILL.md", h.Key, p)
			}
		}
	}
	for _, k := range []string{"claude", "codex", "vscode", "opencode", "gemini", "cursor", "copilot", "pi", "mcode", "vibe",
		"kilo", "kiro", "qwen", "goose", "amp", "cline", "devin", "crush", "auggie", "zed"} {
		if _, ok := ByKey(k); !ok {
			t.Errorf("%s is not registered", k)
		}
	}
}

// For a project, every MCP harness gets its entry in the project's own file, a file shared
// by two harnesses (.mcp.json, .agents/skills) is written once, and no command runs.
func TestProjectInstallWritesProjectFiles(t *testing.T) {
	e, ran := testEnv(t)
	var keys []string
	for _, h := range All() {
		keys = append(keys, h.Key)
	}
	var out strings.Builder
	steps := Steps(e, all(t, keys...), false, ViaBoth)
	if err := Run(&out, steps); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(*ran) != 0 {
		t.Fatalf("ran %q", *ran)
	}
	if n := strings.Count(out.String(), ".mcp.json"); n != 1 {
		t.Fatalf(".mcp.json written %d times (claude and mcode share it):\n%s", n, out.String())
	}
	if n := strings.Count(out.String(), "in .agents/skills:"); n != 1 {
		t.Fatalf(".agents/skills written %d times:\n%s", n, out.String())
	}
	check := func(path string, keys ...string) map[string]any {
		t.Helper()
		v := any(readJSON(t, filepath.Join(e.Top, path)))
		for _, k := range keys {
			v = v.(map[string]any)[k]
		}
		return v.(map[string]any)
	}
	if srv := check(".mcp.json", "mcpServers", "gtix"); srv["command"] != "gtix" || srv["env"].(map[string]any)["GTIX_ACTOR"] != "claude" {
		t.Fatalf(".mcp.json: %v", srv)
	}
	if srv := check(".vscode/mcp.json", "servers", "gtix"); srv["type"] != "stdio" || srv["env"].(map[string]any)["GTIX_ACTOR"] != "copilot" {
		t.Fatalf("vscode: %v", srv)
	}
	if srv := check("opencode.json", "mcp", "servers", "gtix"); srv["type"] != "local" || srv["command"].([]any)[1] != "mcp" {
		t.Fatalf("opencode: %v", srv)
	}
	if readJSON(t, filepath.Join(e.Top, "opencode.json"))["$schema"] != "https://opencode.ai/config.json" {
		t.Fatal("a new opencode.json has no $schema")
	}
	if srv := check(".github/mcp.json", "mcpServers", "gtix"); srv["type"] != "local" {
		t.Fatalf("copilot: %v", srv)
	}
	check(".cursor/mcp.json", "mcpServers", "gtix")
	check(".kiro/settings/mcp.json", "mcpServers", "gtix")
	check(".qwen/settings.json", "mcpServers", "gtix")
	check(".devin/mcp_config.json", "mcpServers", "gtix")
	check(".augment/settings.json", "mcpServers", "gtix")
	check(".amp/settings.json", "amp.mcpServers", "gtix")
	if srv := check("kilo.jsonc", "mcp", "gtix"); srv["environment"].(map[string]any)["GTIX_ACTOR"] != "kilo" {
		t.Fatalf("kilo: %v", srv)
	}
	if data, _ := os.ReadFile(filepath.Join(e.Top, ".crushrc")); !strings.HasPrefix(string(data), "mcp add gtix ") {
		t.Fatalf("crush: %s", data)
	}
	check(".gemini/settings.json", "mcpServers", "gtix")
	if data, _ := os.ReadFile(filepath.Join(e.Top, ".codex/config.toml")); !strings.Contains(string(data), "[mcp_servers.gtix]\ncommand = \"gtix\"") {
		t.Fatalf("codex: %s", data)
	}
	if data, _ := os.ReadFile(filepath.Join(e.Top, ".vibe/config.toml")); !strings.Contains(string(data), "[[mcp_servers]]\nname = \"gtix\"") {
		t.Fatalf("vibe: %s", data)
	}
	for _, dir := range []string{".claude/skills", ".agents/skills", ".github/skills", ".kiro/skills"} {
		if data, _ := os.ReadFile(filepath.Join(e.Top, dir, "gtix", "SKILL.md")); string(data) != skill {
			t.Fatalf("%s: %q", dir, data)
		}
	}
}

// For the user, the harnesses' own commands add the server (gtix does not edit their user
// configuration), except where the configuration is a plain file of servers (Cursor,
// MiniMax Code, Vibe); pi gets a skill whatever was asked.
func TestUserInstallUsesTheHarnessCommands(t *testing.T) {
	e, ran := testEnv(t)
	var out strings.Builder
	var keys []string
	for _, h := range All() {
		keys = append(keys, h.Key)
	}
	if err := Run(&out, Steps(e, all(t, keys...), true, ViaMCP)); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	want := []string{
		"claude mcp add --scope user --transport stdio --env GTIX_ACTOR=claude gtix -- gtix mcp",
		"codex mcp add gtix --env GTIX_ACTOR=codex -- gtix mcp",
		"opencode mcp add gtix --global --env GTIX_ACTOR=opencode -- gtix mcp",
		"gemini mcp add -s user -e GTIX_ACTOR=gemini gtix gtix mcp",
		"copilot mcp add gtix --env GTIX_ACTOR=copilot -- gtix mcp",
		`code --add-mcp {"args":["mcp"],"command":"gtix","env":{"GTIX_ACTOR":"copilot"},"name":"gtix","type":"stdio"}`,
		"qwen mcp add -s user -e GTIX_ACTOR=qwen gtix gtix mcp",
		"devin mcp add gtix -s user -- gtix mcp",
		"auggie mcp add gtix --command gtix --args mcp --env GTIX_ACTOR=auggie",
	}
	slices.Sort(*ran)
	slices.Sort(want)
	if !slices.Equal(*ran, want) {
		t.Fatalf("ran:\n%s", strings.Join(*ran, "\n"))
	}
	if srv := readJSON(t, filepath.Join(e.Home, ".cursor/mcp.json"))["mcpServers"].(map[string]any)["gtix"].(map[string]any); srv["type"] != "stdio" {
		t.Fatalf("cursor: %v", srv)
	}
	readJSON(t, filepath.Join(e.Home, ".minimax/mcp.json"))
	if data, _ := os.ReadFile(filepath.Join(e.Home, ".vibe/config.toml")); !strings.Contains(string(data), `env = { "GTIX_ACTOR" = "vibe" }`) {
		t.Fatalf("vibe: %s", data)
	}
	if _, err := os.Stat(filepath.Join(e.Home, ".agents/skills/gtix/SKILL.md")); err != nil {
		t.Fatal("pi got no skill")
	}
	if data, _ := os.ReadFile(filepath.Join(e.Home, ".config/goose/config.yaml")); !strings.Contains(string(data), "extensions:\n  gtix:\n") || !strings.Contains(string(data), "GTIX_ACTOR: goose") {
		t.Fatalf("goose: %s", data)
	}
	if data, _ := os.ReadFile(filepath.Join(e.Home, ".config/crush/crushrc")); string(data) != "mcp add gtix --command gtix --args mcp --env GTIX_ACTOR crush\n" {
		t.Fatalf("crush: %q", data)
	}
	for _, f := range []string{".config/kilo/kilo.jsonc", ".kiro/settings/mcp.json", ".config/amp/settings.json", ".cline/data/settings/cline_mcp_settings.json", ".config/zed/settings.json"} {
		readJSON(t, filepath.Join(e.Home, f))
	}
	if _, err := os.Stat(filepath.Join(e.Home, ".claude.json")); err == nil {
		t.Fatal("wrote ~/.claude.json")
	}
}

// A harness is found by its command or by its directory.
func TestFound(t *testing.T) {
	e, _ := testEnv(t, "codex")
	os.MkdirAll(filepath.Join(e.Home, ".minimax"), 0o755)
	var found []string
	for _, h := range All() {
		if h.Found(e) {
			found = append(found, h.Key)
		}
	}
	if !slices.Equal(found, []string{"codex", "mcode"}) {
		t.Fatalf("found %v", found)
	}
}

// Merging into an existing configuration keeps everything else, leaves an existing gtix
// entry alone, and does not touch a file it cannot read safely.
func TestMergeJSONKeepsWhatIsThere(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mcp.json")
	os.WriteFile(p, []byte(`{"servers":{"other":{"command":"x"}},"inputs":[1]}`), 0o600)
	if how, err := mergeJSON(p, []string{"servers"}, "gtix", map[string]any{"command": "gtix"}, nil); err != nil || how != "added" {
		t.Fatalf("%q %v", how, err)
	}
	m := readJSON(t, p)
	if m["servers"].(map[string]any)["other"] == nil || m["inputs"] == nil || m["servers"].(map[string]any)["gtix"] == nil {
		t.Fatalf("merged: %v", m)
	}
	if info, _ := os.Stat(p); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	before, _ := os.ReadFile(p)
	if how, _ := mergeJSON(p, []string{"servers"}, "gtix", map[string]any{"command": "other"}, nil); !strings.Contains(how, "left as it is") {
		t.Fatalf("again: %q", how)
	}
	if after, _ := os.ReadFile(p); string(after) != string(before) {
		t.Fatal("an existing entry was replaced")
	}
	os.WriteFile(p, []byte("{\n  // mine\n  \"servers\": {}\n}\n"), 0o644)
	if _, err := mergeJSON(p, []string{"servers"}, "gtix", map[string]any{"command": "gtix"}, nil); err == nil || !strings.Contains(err.Error(), `{"servers":{"gtix":{"command":"gtix"}}}`) {
		t.Fatalf("JSON with comments: %v", err)
	}
	os.WriteFile(p, []byte(`{"mcp":{"servers":[]}}`), 0o644)
	if _, err := mergeJSON(p, []string{"mcp", "servers"}, "gtix", 1, nil); err == nil {
		t.Fatal("replaced a list with an object")
	}
	if data, _ := os.ReadFile(p); string(data) != `{"mcp":{"servers":[]}}` {
		t.Fatalf("touched: %s", data)
	}
}

// A TOML block is appended, so the rest of the file and its comments stay; a second run
// changes nothing. Vibe's array of tables is recognised by the server's name.
func TestTOMLBlocksAreAppendedOnce(t *testing.T) {
	e, _ := testEnv(t)
	p := filepath.Join(e.Top, ".codex/config.toml")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte("# mine\nmodel = \"x\"\n"), 0o644)
	codex, _ := ByKey("codex")
	var out strings.Builder
	Run(&out, Steps(e, []Harness{codex}, false, ViaMCP))
	Run(&out, Steps(e, []Harness{codex}, false, ViaMCP))
	data, _ := os.ReadFile(p)
	if !strings.HasPrefix(string(data), "# mine\nmodel = \"x\"\n\n[mcp_servers.gtix]\n") || strings.Count(string(data), "[mcp_servers.gtix]") != 1 {
		t.Fatalf("%s", data)
	}
	vibe, _ := ByKey("vibe")
	vp := filepath.Join(e.Top, ".vibe/config.toml")
	os.MkdirAll(filepath.Dir(vp), 0o755)
	os.WriteFile(vp, []byte("[[mcp_servers]]\nname = \"other\"\n\n[[mcp_servers]]\nname=\"gtix\"\n"), 0o644)
	Run(&out, Steps(e, []Harness{vibe}, false, ViaMCP))
	if data, _ := os.ReadFile(vp); strings.Count(string(data), "[[mcp_servers]]") != 2 {
		t.Fatalf("vibe added a second gtix: %s", data)
	}
}

// The skill gtix wrote is kept up to date; somebody's own skill called gtix is not replaced.
func TestSkillIsUpdatedButNotTaken(t *testing.T) {
	p := filepath.Join(t.TempDir(), "gtix", "SKILL.md")
	if how, _ := writeSkill(p, skill, "<!-- mine:"); how != "created" {
		t.Fatal(how)
	}
	if how, _ := writeSkill(p, skill, "<!-- mine:"); how != "up to date" {
		t.Fatal(how)
	}
	os.WriteFile(p, []byte(strings.Replace(skill, "v2", "v1", 1)), 0o644)
	if how, _ := writeSkill(p, skill, "<!-- mine:"); how != "updated" {
		t.Fatal(how)
	}
	os.WriteFile(p, []byte("---\nname: gtix\ndescription: my own\n---\n"), 0o644)
	if how, _ := writeSkill(p, skill, "<!-- mine:"); !strings.Contains(how, "left as it is") {
		t.Fatal(how)
	}
}

// A harness command that fails is reported and the other steps still run.
func TestFailedCommandDoesNotStopTheRest(t *testing.T) {
	e, _ := testEnv(t)
	e.Run = func(io.Writer, string, ...string) error { return os.ErrPermission }
	var out strings.Builder
	err := Run(&out, Steps(e, all(t, "claude", "cursor"), true, ViaMCP))
	if err == nil || !strings.Contains(out.String(), "✗ an MCP server for you: claude") || !strings.Contains(out.String(), "✓ an MCP server entry in ~/.cursor/mcp.json") {
		t.Fatalf("%v\n%s", err, out.String())
	}
}

// Merging into a YAML configuration keeps its comments and what is there, and adds gtix
// once.
func TestMergeYAMLKeepsCommentsAndEntries(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(p, []byte("# my goose\nGOOSE_PROVIDER: x # inline\nextensions:\n  developer:\n    enabled: true\n"), 0o600)
	if how, err := mergeYAML(p, []string{"extensions"}, "gtix", map[string]any{"cmd": "gtix"}); err != nil || how != "added" {
		t.Fatalf("%q %v", how, err)
	}
	data, _ := os.ReadFile(p)
	for _, want := range []string{"# my goose", "# inline", "developer:\n    enabled: true", "gtix:\n    cmd: gtix"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("no %q in:\n%s", want, data)
		}
	}
	if how, _ := mergeYAML(p, []string{"extensions"}, "gtix", 1); !strings.Contains(how, "left as it is") {
		t.Fatalf("again: %q", how)
	}
	os.WriteFile(p, []byte("extensions: [a]\n"), 0o600)
	if _, err := mergeYAML(p, []string{"extensions"}, "gtix", 1); err == nil {
		t.Fatal("replaced a list")
	}
}

// docs/agents.md lists exactly the registered harnesses, as Table makes it;
// GTIX_UPDATE_DOCS=1 rewrites the table there.
func TestDocsListEveryHarness(t *testing.T) {
	const start, end = "<!-- harness-table:start -->\n", "<!-- harness-table:end -->"
	p := filepath.Join("..", "..", "docs", "agents.md")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	i, j := strings.Index(s, start), strings.Index(s, end)
	if i < 0 || j < i {
		t.Fatalf("%s has no harness table markers", p)
	}
	want := s[:i+len(start)] + Table() + s[j:]
	if os.Getenv("GTIX_UPDATE_DOCS") == "1" {
		if err := os.WriteFile(p, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if s != want {
		t.Fatalf("the harness table in %s is out of date: GTIX_UPDATE_DOCS=1 go test ./internal/harness", p)
	}
}

// In a repository somebody else wrote, a project file that is a symbolic link out of the
// repository (or under a linked directory) is not written; a link inside it is fine.
func TestProjectWritesStayInTheRepository(t *testing.T) {
	e, _ := testEnv(t)
	outside := filepath.Join(t.TempDir(), "bashrc")
	os.WriteFile(outside, []byte("export X=1\n"), 0o644)
	os.MkdirAll(filepath.Join(e.Top, ".vibe"), 0o755)
	os.Symlink(outside, filepath.Join(e.Top, ".vibe", "config.toml"))
	os.Symlink(t.TempDir(), filepath.Join(e.Top, ".vscode"))
	var out strings.Builder
	err := Run(&out, Steps(e, all(t, "vibe", "vscode"), false, ViaMCP))
	if err == nil || strings.Count(out.String(), "leads outside the repository") != 2 {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if data, _ := os.ReadFile(outside); string(data) != "export X=1\n" {
		t.Fatalf("wrote outside: %s", data)
	}
	// a link that stays inside
	os.WriteFile(filepath.Join(e.Top, "servers.json"), []byte("{}"), 0o644)
	os.Symlink("servers.json", filepath.Join(e.Top, ".mcp.json"))
	if err := Run(&out, Steps(e, all(t, "claude"), false, ViaMCP)); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if _, ok := readJSON(t, filepath.Join(e.Top, "servers.json"))["mcpServers"]; !ok {
		t.Fatal("the link inside the repository was not followed")
	}
}

// A harness that has nothing for this choice is named, not counted as done.
func TestUnserved(t *testing.T) {
	e, _ := testEnv(t)
	if got := Unserved(e, all(t, "goose", "claude"), false, ViaMCP); len(got) != 0 {
		t.Fatalf("goose falls back to its skill: %v", got)
	}
	h := Harness{Key: "x", Name: "X", Bins: []string{"x"}, UserSkills: []string{"~/.x"}}
	if got := Unserved(e, []Harness{h}, false, ViaBoth); len(got) != 1 {
		t.Fatalf("%v", got)
	}
}

// The hint after a failed command names a command that exists.
func TestCommandHint(t *testing.T) {
	e, _ := testEnv(t)
	e.Run = func(io.Writer, string, ...string) error { return os.ErrPermission }
	var out strings.Builder
	Run(&out, Steps(e, all(t, "vscode", "codex"), true, ViaMCP))
	if strings.Contains(out.String(), "code mcp list") || !strings.Contains(out.String(), "codex mcp list") {
		t.Fatalf("%s", out.String())
	}
}

// Adding gtix leaves the rest of a configuration as it was: the order of its keys, large
// numbers, and text with <, > and &.
func TestMergeJSONIsLossless(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(p, []byte(`{"zeta":1,"big":12345678901234567890,"html":"<a&b>","alpha":{"y":2,"x":[1.50,{"b":1,"a":2}]}}`), 0o644)
	if _, err := mergeJSON(p, []string{"mcpServers"}, "gtix", map[string]any{"command": "gtix"}, nil); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	want := `{
  "zeta": 1,
  "big": 12345678901234567890,
  "html": "<a&b>",
  "alpha": {
    "y": 2,
    "x": [
      1.50,
      {
        "b": 1,
        "a": 2
      }
    ]
  },
  "mcpServers": {
    "gtix": {
      "command": "gtix"
    }
  }
}
`
	if string(data) != want {
		t.Fatalf("got:\n%s", data)
	}
}

// A project file that is a link into the repository's own .git (its config, its hooks) is
// not written either.
func TestProjectWritesStayOutOfDotGit(t *testing.T) {
	e, _ := testEnv(t)
	os.MkdirAll(filepath.Join(e.Top, ".git"), 0o755)
	os.WriteFile(filepath.Join(e.Top, ".git", "config"), []byte("[core]\n"), 0o644)
	os.MkdirAll(filepath.Join(e.Top, ".codex"), 0o755)
	os.Symlink("../.git/config", filepath.Join(e.Top, ".codex", "config.toml"))
	var out strings.Builder
	if err := Run(&out, Steps(e, all(t, "codex"), false, ViaMCP)); err == nil || !strings.Contains(out.String(), "into the repository's .git") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if data, _ := os.ReadFile(filepath.Join(e.Top, ".git", "config")); string(data) != "[core]\n" {
		t.Fatalf("wrote into .git: %s", data)
	}
}

// A key with nothing under it yet ("extensions:" is null in YAML) takes the entry.
func TestMergeYAMLIntoAnEmptyKey(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(p, []byte("GOOSE_MODEL: x\nextensions:\n"), 0o600)
	if _, err := mergeYAML(p, []string{"extensions"}, "gtix", map[string]any{"cmd": "gtix"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	if string(data) != "GOOSE_MODEL: x\nextensions:\n  gtix:\n    cmd: gtix\n" {
		t.Fatalf("%s", data)
	}
	if info, _ := os.Stat(p); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
}

// A configuration that is a link (kept in a dotfiles repository) stays a link, its target
// written; no temporary file is left behind.
func TestWriteKeepsALinkedConfiguration(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "mcp.json")
	os.MkdirAll(filepath.Dir(target), 0o755)
	os.WriteFile(target, []byte("{}"), 0o644)
	link := filepath.Join(dir, "mcp.json")
	os.Symlink(target, link)
	if _, err := mergeJSON(link, []string{"mcpServers"}, "gtix", map[string]any{"command": "gtix"}, nil); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced by a file")
	}
	if data, _ := os.ReadFile(target); !strings.Contains(string(data), `"gtix"`) {
		t.Fatalf("%s", data)
	}
	if entries, _ := os.ReadDir(filepath.Dir(target)); len(entries) != 1 {
		t.Fatalf("left behind: %v", entries)
	}
}

// Table is the markdown table of the harnesses in docs/agents.md, made from the registry so
// the two cannot drift apart (a test compares them).
func Table() string {
	cell := func(m MCP, skills []string) string {
		var parts []string
		if m != nil {
			parts = append(parts, m.describe())
		}
		if len(skills) > 0 {
			parts = append(parts, "skill in `"+skills[0]+"`")
		}
		if len(parts) == 0 {
			return "—"
		}
		return strings.Join(parts, "; ")
	}
	var b strings.Builder
	b.WriteString("| Key | Harness | For the project | For you (`--user`) |\n|---|---|---|---|\n")
	for _, h := range registry {
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", h.Key, h.Name, cell(h.ProjectMCP, h.ProjectSkills), cell(h.UserMCP, h.UserSkills))
	}
	return b.String()
}
