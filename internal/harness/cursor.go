package harness

// Cursor, now Grok Build: https://docs.grok.com/build/agents-window/mcp. Its mcp.json is a
// plain file of servers, so gtix adds to it for the user too.
func init() {
	Register(Harness{
		Key: "cursor", Name: "Cursor / Grok Build",
		Bins: []string{"cursor", "cursor-agent", "grok"}, Dirs: []string{"~/.cursor"},
		ProjectMCP:    JSONFile{Path: ".cursor/mcp.json", Keys: []string{"mcpServers"}, Entry: StdioEntry("type", "stdio")},
		UserMCP:       JSONFile{Path: "~/.cursor/mcp.json", Keys: []string{"mcpServers"}, Entry: StdioEntry("type", "stdio")},
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
	})
}
