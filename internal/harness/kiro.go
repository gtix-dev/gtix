package harness

// Kiro (IDE and kiro-cli): https://kiro.dev/docs/mcp/configuration/, /docs/skills/. Only the
// CLI (3.7.1+) is documented to read .agents/skills, so the skill goes into Kiro's own.
func init() {
	Register(Harness{
		Key: "kiro", Name: "Kiro",
		Bins: []string{"kiro-cli", "kiro"}, Dirs: []string{"~/.kiro"},
		ProjectMCP:    JSONFile{Path: ".kiro/settings/mcp.json", Keys: []string{"mcpServers"}},
		UserMCP:       JSONFile{Path: "~/.kiro/settings/mcp.json", Keys: []string{"mcpServers"}},
		ProjectSkills: []string{".kiro/skills"},
		UserSkills:    []string{"~/.kiro/skills"},
	})
}
