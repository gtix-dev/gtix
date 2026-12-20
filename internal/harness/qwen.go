package harness

// Qwen Code: https://qwenlm.github.io/qwen-code-docs/en/users/features/mcp/. It reads
// QWEN.md for instructions.
func init() {
	Register(Harness{
		Key: "qwen", Name: "Qwen Code",
		Bins: []string{"qwen"}, Dirs: []string{"~/.qwen"},
		ProjectMCP:    JSONFile{Path: ".qwen/settings.json", Keys: []string{"mcpServers"}},
		UserMCP:       Cmd("qwen", "mcp", "add", "-s", "user", "-e", "GTIX_ACTOR={actor}", Name, "gtix", "mcp"),
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
		Note:          "Qwen Code reads QWEN.md, not AGENTS.md",
	})
}
