package harness

import "encoding/json"

// VS Code with GitHub Copilot in agent mode:
// https://code.visualstudio.com/docs/agents/reference/mcp-configuration, …/agent-skills-reference.
func init() {
	user, _ := json.Marshal(map[string]any{"name": Name, "type": "stdio", "command": "gtix", "args": []string{"mcp"},
		"env": map[string]string{"GTIX_ACTOR": "copilot"}})
	Register(Harness{
		Key: "vscode", Name: "VS Code (Copilot agent mode)", Actor: "copilot",
		Bins:          []string{"code"},
		ProjectMCP:    JSONFile{Path: ".vscode/mcp.json", Keys: []string{"servers"}, Entry: StdioEntry("type", "stdio")},
		UserMCP:       Cmd("code", "--add-mcp", string(user)),
		ProjectSkills: []string{".github/skills"},
		UserSkills:    []string{"~/.copilot/skills"},
	})
}
