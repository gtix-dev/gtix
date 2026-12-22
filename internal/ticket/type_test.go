package ticket

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// A typed Type reads and writes as the plain string it was: in the YAML files and in --json.
func TestTypeEncoding(t *testing.T) {
	tk := Ticket{ID: "a", Title: "x", Status: Open, Type: TypeBug}
	y, err := yaml.Marshal(tk)
	if err != nil || !strings.Contains(string(y), "\ntype: bug\n") {
		t.Fatalf("yaml: %v\n%s", err, y)
	}
	var back Ticket
	if err := yaml.Unmarshal([]byte("id: a\ntype: chore\n"), &back); err != nil || back.Type != TypeChore {
		t.Fatalf("yaml back: %v %q", err, back.Type)
	}
	j, err := json.Marshal(JSON{ID: "a", Type: TypeEpic})
	if err != nil || !strings.Contains(string(j), `"type":"epic"`) {
		t.Fatalf("json: %v\n%s", err, j)
	}
	if err := json.Unmarshal([]byte(`{"type":"feature"}`), &back); err != nil || back.Type != TypeFeature {
		t.Fatalf("json back: %v %q", err, back.Type)
	}
	if err := ValidateType("story"); err == nil || err.Error() != `invalid type "story" (want one of task, bug, feature, epic, chore)` {
		t.Fatalf("validate: %v", err)
	}
}
