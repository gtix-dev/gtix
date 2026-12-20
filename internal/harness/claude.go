package harness

// Claude Code: https://code.claude.com/docs/en/mcp, /skills. Its user configuration
// (~/.claude.json) is a large file of app state: only "claude mcp add" changes it.
func init() {
	Register(Harness{
		Key: "claude", Name: "Claude Code",
		Bins: []string{"claude"}, Dirs: []string{"~/.claude"},
		ProjectMCP:    JSONFile{Path: ".mcp.json", Keys: []string{"mcpServers"}},
		UserMCP:       Cmd("claude", "mcp", "add", "--scope", "user", "--transport", "stdio", "--env", "GTIX_ACTOR={actor}", Name, "--", "gtix", "mcp"),
		ProjectSkills: []string{".claude/skills"},
		UserSkills:    []string{"~/.claude/skills"},
	})
}
