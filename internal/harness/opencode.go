package harness

// OpenCode: https://opencode.ai/docs/mcp-servers/, /skills/. Servers live under mcp.servers
// (directly under mcp is deprecated); a local server's command is one list.
func init() {
	Register(Harness{
		Key: "opencode", Name: "OpenCode",
		Bins: []string{"opencode"}, Dirs: []string{"~/.config/opencode"},
		ProjectMCP: JSONFile{Path: "opencode.json", Keys: []string{"mcp", "servers"},
			New: map[string]any{"$schema": "https://opencode.ai/config.json"},
			Entry: func(actor string) any {
				return map[string]any{"type": "local", "command": []string{"gtix", "mcp"}, "environment": map[string]string{"GTIX_ACTOR": actor}}
			}},
		UserMCP:       Cmd("opencode", "mcp", "add", Name, "--global", "--env", "GTIX_ACTOR={actor}", "--", "gtix", "mcp"),
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
	})
}
