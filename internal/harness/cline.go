package harness

// Cline: https://docs.cline.bot/mcp/configuring-mcp-servers. The CLI keeps the user's servers
// in a plain JSON file ("cline mcp add" cannot set GTIX_ACTOR); there is no project file.
func init() {
	Register(Harness{
		Key: "cline", Name: "Cline",
		Bins: []string{"cline"}, Dirs: []string{"~/.cline"},
		UserMCP: JSONFile{Path: "~/.cline/data/settings/cline_mcp_settings.json", Keys: []string{"mcpServers"},
			Entry: func(actor string) any {
				return map[string]any{"command": "gtix", "args": []string{"mcp"}, "env": map[string]string{"GTIX_ACTOR": actor},
					"disabled": false, "autoApprove": []string{}}
			}},
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
		Note:          "Cline has no project MCP configuration: for the project it gets the skill",
	})
}
