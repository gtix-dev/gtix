package harness

// Kilo (CLI and VS Code extension): https://kilo.ai/docs/automate/mcp/using-in-cli. Servers
// are under mcp in kilo.jsonc; a file with comments is left alone (gtix shows the entry).
func init() {
	entry := func(actor string) any {
		return map[string]any{"type": "local", "command": []string{"gtix", "mcp"}, "environment": map[string]string{"GTIX_ACTOR": actor}, "enabled": true}
	}
	Register(Harness{
		Key: "kilo", Name: "Kilo",
		Bins: []string{"kilo"}, Dirs: []string{"~/.config/kilo"},
		ProjectMCP:    JSONFile{Path: "kilo.jsonc", Keys: []string{"mcp"}, Entry: entry},
		UserMCP:       JSONFile{Path: "~/.config/kilo/kilo.jsonc", Keys: []string{"mcp"}, Entry: entry},
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
	})
}
