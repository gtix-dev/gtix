package harness

// Augment's CLI, Auggie: https://docs.augmentcode.com/cli/integrations.
func init() {
	Register(Harness{
		Key: "auggie", Name: "Auggie (Augment CLI)",
		Bins: []string{"auggie"}, Dirs: []string{"~/.augment"},
		ProjectMCP:    JSONFile{Path: ".augment/settings.json", Keys: []string{"mcpServers"}},
		UserMCP:       Cmd("auggie", "mcp", "add", Name, "--command", "gtix", "--args", "mcp", "--env", "GTIX_ACTOR={actor}"),
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
	})
}
