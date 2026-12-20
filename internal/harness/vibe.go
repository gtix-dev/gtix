package harness

import "regexp"

// Mistral Vibe: https://docs.mistral.ai/vibe/code/cli/mcp-servers. Servers are an array of
// tables in config.toml; a project's .vibe/config.toml is read in trusted folders.
var vibeHas = regexp.MustCompile(`(?m)^\s*name\s*=\s*"gtix"\s*$`)

func init() {
	block := func(actor string) string {
		return "[[mcp_servers]]\nname = \"gtix\"\ntransport = \"stdio\"\ncommand = \"gtix\"\nargs = [\"mcp\"]\nenv = { \"GTIX_ACTOR\" = \"" + actor + "\" }\n"
	}
	has := func(s string) bool { return vibeHas.MatchString(s) }
	Register(Harness{
		Key: "vibe", Name: "Mistral Vibe",
		Bins: []string{"vibe"}, Dirs: []string{"~/.vibe"},
		ProjectMCP:    Block{Path: ".vibe/config.toml", Block: block, Has: has},
		UserMCP:       Block{Path: "~/.vibe/config.toml", Block: block, Has: has},
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.vibe/skills"},
		Note:          "Vibe reads a project's .vibe/config.toml in folders you trust",
	})
}
