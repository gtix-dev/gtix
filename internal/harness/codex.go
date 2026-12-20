package harness

import "strings"

// Codex CLI: https://learn.chatgpt.com/docs/extend/mcp?surface=cli, …/docs/build-skills.
// A project's .codex/config.toml is read only in projects the user trusts.
func init() {
	Register(Harness{
		Key: "codex", Name: "Codex CLI",
		Bins: []string{"codex"}, Dirs: []string{"~/.codex"},
		ProjectMCP: Block{Path: ".codex/config.toml",
			Block: func(actor string) string {
				return "[mcp_servers.gtix]\ncommand = \"gtix\"\nargs = [\"mcp\"]\n\n[mcp_servers.gtix.env]\nGTIX_ACTOR = \"" + actor + "\"\n"
			},
			Has: func(s string) bool { return strings.Contains(s, "[mcp_servers.gtix]") }},
		UserMCP:       Cmd("codex", "mcp", "add", Name, "--env", "GTIX_ACTOR={actor}", "--", "gtix", "mcp"),
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
		Note:          "Codex reads a project's .codex/config.toml once you trust the project",
	})
}
