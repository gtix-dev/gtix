// Package harness connects agent harnesses (Claude Code, Codex, OpenCode, ...) to gtix: an
// MCP server entry in their configuration, or a skill (a SKILL.md telling the agent to run
// the gtix command), for one project or for the user.
//
// Each harness is a declarative Harness in a file of its own that registers itself
// (func init() { Register(Harness{...}) }); adding one means adding a file. What a Harness
// says it does is carried out by the few writers in write.go, which share the rules: gtix
// only adds its own "gtix" entry, leaves an existing one as it is, does not touch a file it
// cannot read safely, and changes a user's own configuration through the harness's own
// command where there is one ("claude mcp add ...") rather than by editing it.
package harness

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"gtix.dev/internal/safepath"
)

// Name is the server's and the skill's name in every harness.
const Name = "gtix"

// Harness describes one agent harness. Paths are relative to the project's top directory,
// or to the home directory when they start with "~/".
type Harness struct {
	Key  string // what --install takes
	Name string // what the wizard shows

	Bins []string // commands that show it is installed
	Dirs []string // or directories (under ~/)

	Actor string // GTIX_ACTOR its MCP server runs with; Key when empty

	ProjectMCP MCP // nil: it has no project MCP configuration
	UserMCP    MCP // nil: none for the user either

	ProjectSkills []string // skill directories it reads in a project
	UserSkills    []string // and for the user

	Note string // shown in the wizard and the plan, e.g. what the user must do after
}

// MCP is a way of adding the gtix server to a harness's configuration.
type MCP interface {
	step(e Env, actor string) Step
	describe() string // for the table in docs/agents.md
}

func (h Harness) actor() string {
	if h.Actor != "" {
		return h.Actor
	}
	return h.Key
}

// HasMCP reports whether the harness speaks MCP at all.
func (h Harness) HasMCP() bool { return h.ProjectMCP != nil || h.UserMCP != nil }

var registry []Harness

// Register adds a harness; every harness file calls it from init.
func Register(h Harness) {
	if h.Key == "" || h.Name == "" || slices.ContainsFunc(registry, func(o Harness) bool { return o.Key == h.Key }) {
		panic("harness: bad or duplicate registration " + h.Key)
	}
	registry = append(registry, h)
	slices.SortFunc(registry, func(a, b Harness) int { return strings.Compare(a.Key, b.Key) })
}

// All returns the harnesses, by key.
func All() []Harness { return slices.Clone(registry) }

// ByKey finds a harness.
func ByKey(key string) (Harness, bool) {
	i := slices.IndexFunc(registry, func(h Harness) bool { return h.Key == key })
	if i < 0 {
		return Harness{}, false
	}
	return registry[i], true
}

// Keys lists the keys, for help texts and errors.
func Keys() string {
	var k []string
	for _, h := range registry {
		k = append(k, h.Key)
	}
	return strings.Join(k, ", ")
}

// Env is where installing happens; tests replace all of it.
type Env struct {
	Top, Home string // the project ("" outside one) and the home directory

	Run  func(out io.Writer, name string, args ...string) error // runs a harness's own command
	Look func(name string) bool                                 // whether a command is on PATH

	Skill       string // the SKILL.md to write
	SkillMarker string // text only a SKILL.md gtix wrote contains, to update it but not another
}

// RealEnv is the machine's.
func RealEnv(top, skill, marker string) Env {
	home, _ := os.UserHomeDir()
	return Env{
		Top: top, Home: home, Skill: skill, SkillMarker: marker,
		Run: func(out io.Writer, name string, args ...string) error {
			cmd := exec.Command(name, args...)
			cmd.Stdout, cmd.Stderr = out, out
			return cmd.Run()
		},
		Look: func(name string) bool { _, err := exec.LookPath(name); return err == nil },
	}
}

// path resolves a Harness path.
func (e Env) path(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(e.Home, rest)
	}
	return filepath.Join(e.Top, p)
}

// guard runs do only for a path Confined accepts.
func (e Env) guard(p string, do func(io.Writer) (string, error)) func(io.Writer) (string, error) {
	return func(out io.Writer) (string, error) {
		if err := safepath.Confined(e.Top, p); err != nil {
			return "", err
		}
		return do(out)
	}
}

// Found reports whether the harness is installed here.
func (h Harness) Found(e Env) bool {
	for _, b := range h.Bins {
		if e.Look(b) {
			return true
		}
	}
	for _, d := range h.Dirs {
		if _, err := os.Stat(e.path(d)); err == nil {
			return true
		}
	}
	return false
}

// How an agent reaches gtix.
const (
	ViaMCP   = "mcp"
	ViaSkill = "skill"
	ViaBoth  = "both"
)

// Step is one change, described before it is made.
type Step struct {
	What string
	path string // the file it writes, so a file shared by harnesses is done once
	do   func(out io.Writer) (string, error)
}

// Steps plans the changes for the harnesses chosen, each file once. A harness without MCP
// (or without it for this scope) gets its skill whatever via says, so it is never left out.
func Steps(e Env, chosen []Harness, user bool, via string) []Step {
	var out []Step
	seen := map[string]bool{}
	add := func(s Step) {
		if s.path != "" {
			if seen[s.path] {
				return
			}
			seen[s.path] = true
		}
		out = append(out, s)
	}
	for _, h := range chosen {
		mcp, skills := h.ProjectMCP, h.ProjectSkills
		if user {
			mcp, skills = h.UserMCP, h.UserSkills
		}
		if mcp != nil && via != ViaSkill {
			add(mcp.step(e, h.actor()))
		}
		if len(skills) > 0 && (mcp == nil || via != ViaMCP) {
			add(skillStep(e, skills[0]))
		}
	}
	return out
}

// Unserved lists the harnesses for which Steps has nothing to do with this choice (a
// harness without project configuration asked for --via mcp only, say), so that the caller
// says so instead of reporting success for nothing.
func Unserved(e Env, chosen []Harness, user bool, via string) []Harness {
	var out []Harness
	for _, h := range chosen {
		if len(Steps(e, []Harness{h}, user, via)) == 0 {
			out = append(out, h)
		}
	}
	return out
}

// Run carries the steps out, says what each did, and goes on after a failure: one
// harness's problem should not keep the others from being connected.
func Run(out io.Writer, steps []Step) error {
	failed := 0
	for _, s := range steps {
		how, err := s.do(out)
		if err != nil {
			failed++
			fmt.Fprintf(out, "  ✗ %s: %v\n", s.What, err)
			continue
		}
		fmt.Fprintf(out, "  ✓ %s: %s\n", s.What, how)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d steps failed (see above)", failed, len(steps))
	}
	return nil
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
