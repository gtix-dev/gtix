package harness

// pi (@earendil-works/pi-coding-agent) has no MCP on purpose: it gets the skill, which tells
// it to run the gtix command.
func init() {
	Register(Harness{
		Key: "pi", Name: "pi (a skill: pi has no MCP)",
		Bins: []string{"pi"}, Dirs: []string{"~/.pi/agent"},
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
	})
}
