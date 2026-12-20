package harness

// Devin Desktop (formerly Windsurf) and the devin CLI: https://docs.devin.ai/desktop/cascade/mcp.
// "devin mcp add" has no flag for the environment, so the agent acts under the git name.
func init() {
	Register(Harness{
		Key: "devin", Name: "Devin Desktop (formerly Windsurf)",
		Bins: []string{"devin", "devin-desktop", "windsurf"}, Dirs: []string{"~/.config/devin", "~/.codeium"},
		ProjectMCP:    JSONFile{Path: ".devin/mcp_config.json", Keys: []string{"mcpServers"}},
		UserMCP:       Cmd("devin", "mcp", "add", Name, "-s", "user", "--", "gtix", "mcp"),
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
	})
}
