package harness

// Goose: https://goose-docs.ai/docs/getting-started/using-extensions. Servers are
// extensions in the user's config.yaml; there is no project configuration.
func init() {
	Register(Harness{
		Key: "goose", Name: "Goose",
		Bins: []string{"goose"}, Dirs: []string{"~/.config/goose"},
		UserMCP: YAMLFile{Path: "~/.config/goose/config.yaml", Keys: []string{"extensions"},
			Entry: func(actor string) any {
				return map[string]any{"name": Name, "type": "stdio", "cmd": "gtix", "args": []string{"mcp"},
					"envs": map[string]string{"GTIX_ACTOR": actor}, "enabled": true, "timeout": 300}
			}},
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
		Note:          "Goose has no project MCP configuration: for the project it gets the skill",
	})
}
