package ticket

import "testing"

func TestViewRestrictsListsButNotReadiness(t *testing.T) {
	cache := tk("cache", Open, 1) // feature2
	cache.Scope = "feature2"
	parser := tk("parser", Open, 2, "cache")
	lexer := tk("lexer", Open, 2)
	wire := tk("wire", Open, 2, "parser", "lexer")
	for _, x := range []*Ticket{parser, lexer, wire} {
		x.Scope = "feature1"
	}
	evict := tk("evict", Open, 2, "parser")
	evict.Scope = "feature2"
	chore := tk("chore", Open, 0) // unscoped
	a := Analyze([]*Ticket{cache, parser, lexer, wire, evict, chore}, nil, 0, t0)

	v := a.In(View{Scope: "feature1"})
	if ids(v.Ready) != "lexer" {
		t.Errorf("ready %s: parser waits on feature2 and must not be ready; unscoped chore is hidden", ids(v.Ready))
	}
	if v.Total != 3 || v.Hidden != 3 || v.Counts[Open] != 3 {
		t.Errorf("counts total=%d hidden=%d", v.Total, v.Hidden)
	}
	if ids(v.Critical) != "cache,parser,wire" {
		t.Errorf("critical %s: the chain ending in scope runs through feature2's cache", ids(v.Critical))
	}
	if len(v.WaitsOn) != 1 || v.WaitsOn[0].From != parser || v.WaitsOn[0].To != cache {
		t.Errorf("waits on %+v", v.WaitsOn)
	}
	if len(v.NeededBy) != 1 || v.NeededBy[0].From != evict || v.NeededBy[0].To != parser {
		t.Errorf("needed by %+v", v.NeededBy)
	}
	if len(v.Blocked) != 2 || v.Blocked[0].By[0] != cache {
		t.Errorf("blocked %+v", v.Blocked)
	}

	all := a.In(View{Scope: "feature1", All: true})
	if all.Total != 6 || ids(all.Ready) != "chore,cache,lexer" || len(all.WaitsOn)+len(all.NeededBy) != 0 {
		t.Errorf("all: total=%d ready=%s", all.Total, ids(all.Ready))
	}
	if none := a.In(View{}); none.Total != 6 || none.View.Shows(chore) != true {
		t.Error("no scope must show everything")
	}
	if got := Scopes(a.sorted); len(got) != 3 || got[0].Name != "feature1" || got[2].Name != "" || got[1].Open != 2 {
		t.Errorf("scopes %+v", got)
	}
}

func TestScopeStatsCountsAndDependenciesRelativeToTheCurrentScope(t *testing.T) {
	api := tk("api", InProgress, 1)
	api.Scope = "f2"
	evict := tk("evict", Open, 2, "parser")
	evict.Scope = "f2"
	parser := tk("parser", Open, 2, "api")
	parser.Scope = "f1"
	done := tk("done", Closed, 2)
	done.Scope = "f1"
	chore := tk("chore", Open, 2)
	a := Analyze([]*Ticket{api, evict, parser, done, chore}, nil, 0, t0)
	st := ScopeStats(a, nil, "f1")
	if len(st) != 3 || st[0].Name != "f1" || st[1].Name != "f2" || st[2].Name != "" {
		t.Fatalf("order %+v", st)
	}
	if st[0].Total != 2 || st[0].Pct() != 50 || st[0].Blocked != 1 || st[0].Ready != 0 {
		t.Errorf("f1 %+v", st[0])
	}
	if st[1].BlocksUs != 1 || st[1].WaitsOnUs != 1 || st[1].Counts[InProgress] != 1 {
		t.Errorf("f2 relative to f1 %+v", st[1])
	}
	if st[2].Ready != 1 || st[2].BlocksUs+st[2].WaitsOnUs != 0 {
		t.Errorf("unscoped %+v", st[2])
	}
	if v := a.In(View{Scope: NoScope}); ids(v.Ready) != "chore" || v.View.Name() != "" || ScopeTitle(NoScope) != "(unscoped)" {
		t.Errorf("NoScope view shows the unscoped tickets: %s", ids(v.Ready))
	}
}
