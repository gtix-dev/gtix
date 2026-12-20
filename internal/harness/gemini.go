package harness

// Gemini CLI: https://geminicli.com/docs/tools/mcp-server/, /docs/cli/skills/. It reads
// GEMINI.md, not AGENTS.md, unless context.fileName says so.
func init() {
	Register(Harness{
		Key: "gemini", Name: "Gemini CLI",
		Bins: []string{"gemini"}, Dirs: []string{"~/.gemini"},
		ProjectMCP:    JSONFile{Path: ".gemini/settings.json", Keys: []string{"mcpServers"}},
		UserMCP:       Cmd("gemini", "mcp", "add", "-s", "user", "-e", "GTIX_ACTOR={actor}", Name, "gtix", "mcp"),
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
	})
}
