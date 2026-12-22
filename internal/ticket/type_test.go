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

// The labels and log kinds gtix writes itself pass its checks, so its exports import again;
// a space of any kind, a comma or a control character makes a label invalid.
func TestOwnLabelsAndKindsPass(t *testing.T) {
	for _, k := range []Kind{KindCreate, KindStatus, KindHandoff, KindReview, KindUpdate, KindLink, KindDecision, KindBlocker, "progress", "result", "comment"} {
		if err := ValidateKind(k); err != nil {
			t.Errorf("kind %q: %v", k, err)
		}
	}
	for _, l := range append([]string{"m1", "good-first-issue", "lumen-m2", "search-later"}, laterLabels...) {
		if err := ValidateLabel(l); err != nil {
			t.Errorf("label %q: %v", l, err)
		}
	}
	for _, l := range []string{"", "a b", "a\u00a0b", "a,b", "a\tb", "a\x01b", strings.Repeat("x", 101)} {
		if ValidateLabel(l) == nil {
			t.Errorf("label %q passed", l)
		}
	}
}
