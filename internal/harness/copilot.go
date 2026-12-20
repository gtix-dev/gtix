package harness

// GitHub Copilot CLI: https://docs.github.com/en/copilot/how-tos/copilot-cli/customize-copilot/add-mcp-servers.
func init() {
	Register(Harness{
		Key: "copilot", Name: "GitHub Copilot CLI",
		Bins: []string{"copilot"}, Dirs: []string{"~/.copilot"},
		ProjectMCP:    JSONFile{Path: ".github/mcp.json", Keys: []string{"mcpServers"}, Entry: StdioEntry("type", "local")},
		UserMCP:       Cmd("copilot", "mcp", "add", Name, "--env", "GTIX_ACTOR={actor}", "--", "gtix", "mcp"),
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
	})
}
