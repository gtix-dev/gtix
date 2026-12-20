package harness

import "regexp"

// Crush: https://crush.charm.land/integrations/mcps, /configuration/commands. crushrc is its
// preferred configuration (JSON is deprecated): one "mcp add" line.
var crushHas = regexp.MustCompile(`(?m)^\s*mcp\s+add\s+gtix\b`)

func init() {
	line := func(actor string) string {
		return "mcp add gtix --command gtix --args mcp --env GTIX_ACTOR " + actor + "\n"
	}
	has := func(s string) bool { return crushHas.MatchString(s) }
	Register(Harness{
		Key: "crush", Name: "Crush",
		Bins: []string{"crush"}, Dirs: []string{"~/.config/crush"},
		ProjectMCP:    Block{Path: ".crushrc", Block: line, Has: has},
		UserMCP:       Block{Path: "~/.config/crush/crushrc", Block: line, Has: has},
		ProjectSkills: []string{".agents/skills"},
		UserSkills:    []string{"~/.agents/skills"},
	})
}
