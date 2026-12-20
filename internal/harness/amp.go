package harness

// Amp: https://ampcode.com/docs/customize/mcp. Servers are under the key "amp.mcpServers";
// a project's servers need "amp mcp approve" once.
func init() {
	Register(Harness{
		Key: "amp", Name: "Amp",
		Bins: []string{"amp"}, Dirs: []string{"~/.config/amp"},
		ProjectMCP:    JSONFile{Path: ".amp/settings.json", Keys: []string{"amp.mcpServers"}},
		UserMCP:       JSONFile{Path: "~/.config/amp/settings.json", Keys: []string{"amp.mcpServers"}},
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
		Note:          "Amp asks once to approve a project's servers: amp mcp approve gtix",
	})
}
