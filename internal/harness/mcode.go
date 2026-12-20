package harness

// MiniMax Code (mcode). Read from its release 0.8.5 (README and runtime): it loads project
// servers from .mcp.json with the same rules as Claude Code, the user's from
// ~/.minimax/mcp.json, and skills from .minimax/skills and .agents/skills in a project and
// ~/.minimax/skills, ~/.agents/skills for the user. It has no command to add a server.
func init() {
	Register(Harness{
		Key: "mcode", Name: "MiniMax Code",
		Bins: []string{"mcode"}, Dirs: []string{"~/.minimax"},
		ProjectMCP:    JSONFile{Path: ".mcp.json", Keys: []string{"mcpServers"}},
		UserMCP:       JSONFile{Path: "~/.minimax/mcp.json", Keys: []string{"mcpServers"}},
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
	})
}
