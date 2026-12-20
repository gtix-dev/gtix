package harness

// Zed's agent panel: https://zed.dev/docs/ai/mcp. Servers are context_servers in the user's
// settings.json, which usually has comments: gtix then shows the entry to add rather than
// rewriting the file. A project file is not documented.
func init() {
	Register(Harness{
		Key: "zed", Name: "Zed",
		Bins: []string{"zed", "zeditor"}, Dirs: []string{"~/.config/zed"},
		UserMCP:       JSONFile{Path: "~/.config/zed/settings.json", Keys: []string{"context_servers"}},
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
		Note:          "Zed has no project MCP configuration: for the project it gets the skill",
	})
}
