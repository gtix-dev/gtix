package ticket

import "testing"

func TestDependsOn(t *testing.T) {
	ts := []*Ticket{{ID: "a", Deps: []string{"b"}}, {ID: "b", Deps: []string{"c", "gone"}}, {ID: "c"}, {ID: "x", Deps: []string{"x"}}}
	for _, c := range []struct {
		from, to string
		want     bool
	}{
		{"a", "c", true}, {"a", "b", true}, {"c", "a", false}, {"a", "gone", true},
		{"b", "a", false}, {"x", "a", false}, {"a", "a", true},
	} {
		if got := DependsOn(ts, c.from, c.to); got != c.want {
			t.Errorf("DependsOn(%s, %s) = %v", c.from, c.to, got)
		}
	}
}

func TestParentCycle(t *testing.T) {
	by := map[string]*Ticket{"a": {ID: "a"}, "b": {ID: "b", Parent: "a"}, "c": {ID: "c", Parent: "b"},
		"loop1": {ID: "loop1", Parent: "loop2"}, "loop2": {ID: "loop2", Parent: "loop1"}}
	get := func(id string) *Ticket { return by[id] }
	for _, c := range []struct {
		id, parent string
		want       bool
	}{
		{"a", "a", true}, {"a", "c", true}, {"c", "a", false}, {"b", "gone", false}, {"a", "loop1", false},
	} {
		if got := ParentCycle(c.id, c.parent, get); got != c.want {
			t.Errorf("ParentCycle(%s, %s) = %v", c.id, c.parent, got)
		}
	}
}
