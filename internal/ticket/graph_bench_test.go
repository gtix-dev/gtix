package ticket

import (
	"fmt"
	"math/rand"
	"sync"
	"testing"
	"time"
)

// benchNow is the fixed "now" of the generated plans, so runs are comparable.
var benchNow = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

type benchPlan struct {
	ts   []*Ticket
	logs map[string][]Entry
	last map[string]time.Time
}

var (
	plansMu sync.Mutex
	plans   = map[int]*benchPlan{}
)

// plan returns a generated plan of n tickets, built once per size and only when a benchmark
// asks for it (plain test runs never pay for it).
func plan(n int) *benchPlan {
	plansMu.Lock()
	defer plansMu.Unlock()
	if p := plans[n]; p != nil {
		return p
	}
	p := genPlan(n, 1)
	plans[n] = p
	return p
}

// genPlan builds a realistic plan: one epic per ~40 tickets (some under a parent epic),
// tasks grouped under epics, dependency chains inside an epic and some across epics (deps
// only point at earlier tickets, so the graph is acyclic), milestone and "later" labels,
// a dozen scopes, a third closed, some in progress and in review, and a short log each.
func genPlan(n int, seed int64) *benchPlan {
	r := rand.New(rand.NewSource(seed))
	p := &benchPlan{logs: make(map[string][]Entry, n), last: make(map[string]time.Time, n)}
	var epics []*Ticket
	var prevInEpic = map[string]string{}
	statuses := func() Status {
		switch x := r.Intn(100); {
		case x < 35:
			return Closed
		case x < 40:
			return InProgress
		case x < 43:
			return InReview
		}
		return Open
	}
	for i := 0; i < n; i++ {
		created := benchNow.Add(-time.Duration(n-i) * 7 * time.Minute)
		t := &Ticket{ID: fmt.Sprintf("gt-%06x", i), Title: fmt.Sprintf("Ticket %d", i), Type: "task",
			Priority: r.Intn(5), Created: created, Updated: created.Add(time.Duration(r.Intn(600)) * time.Minute)}
		if i%40 == 0 {
			t.Type, t.Title = "epic", fmt.Sprintf("Epic %d", i/40)
			if len(epics) > 0 && r.Intn(4) == 0 {
				t.Parent = epics[r.Intn(len(epics))].ID
			}
			epics = append(epics, t)
		} else {
			e := epics[len(epics)-1]
			if r.Intn(5) == 0 {
				e = epics[r.Intn(len(epics))]
			}
			t.Parent = e.ID
			if prev := prevInEpic[e.ID]; prev != "" && r.Intn(3) > 0 {
				t.Deps = append(t.Deps, prev) // a chain inside the epic
			}
			if i > 100 && r.Intn(10) == 0 {
				t.Deps = append(t.Deps, fmt.Sprintf("gt-%06x", r.Intn(i))) // across epics
			}
			prevInEpic[e.ID] = t.ID
			t.Type = []string{"task", "task", "task", "bug", "feature", "chore"}[r.Intn(6)]
		}
		t.Scope = fmt.Sprintf("feature-%d", (i/400)%12)
		if r.Intn(5) == 0 {
			t.Scope = ""
		}
		t.Labels = append(t.Labels, fmt.Sprintf("m%d", 1+r.Intn(5)))
		if r.Intn(25) == 0 {
			t.Labels = append(t.Labels, "deferred")
		}
		if r.Intn(3) == 0 {
			t.Labels = append(t.Labels, []string{"backend", "ui", "docs", "perf"}[r.Intn(4)])
		}
		t.Status = statuses()
		log := []Entry{{TS: created, Ticket: t.ID, Actor: "alice", Kind: KindCreate, Msg: t.Title}}
		if t.Status != Open {
			t.Assignee = []string{"alice", "bob", "agent-1", "agent-2"}[r.Intn(4)]
			started := created.Add(time.Duration(1+r.Intn(48)) * time.Hour)
			log = append(log, Entry{TS: started, Ticket: t.ID, Actor: t.Assignee, Kind: KindStatus, From: Open, To: InProgress})
			log = append(log, Entry{TS: started.Add(time.Hour), Ticket: t.ID, Actor: t.Assignee, Kind: "progress", Msg: "halfway"})
			if t.Status == InReview || t.Status == Closed {
				log = append(log, Entry{TS: started.Add(3 * time.Hour), Ticket: t.ID, Actor: t.Assignee, Kind: KindStatus, From: InProgress, To: InReview})
			}
			if t.Status == Closed {
				t.ClosedAt = started.Add(time.Duration(4+r.Intn(72)) * time.Hour)
				t.Reviewer = "bob"
				log = append(log, Entry{TS: t.ClosedAt, Ticket: t.ID, Actor: "bob", Kind: KindReview, From: InReview, To: Closed})
				t.Updated = t.ClosedAt
			}
		}
		p.ts = append(p.ts, t)
		p.logs[t.ID] = log
		p.last[t.ID] = log[len(log)-1].TS
	}
	return p
}

var benchSizes = []int{1_000, 10_000, 50_000}

// BenchmarkAnalyze is what every reading command and every monitor refresh does first:
// ready, next, blocked, effective priorities, critical path, epics and issues.
func BenchmarkAnalyze(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			p := plan(n)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				a := Analyze(p.ts, p.last, 72*time.Hour, benchNow)
				if a.Next() == nil {
					b.Fatal("nothing ready")
				}
			}
		})
	}
}

// BenchmarkAnalysisIn restricts a full analysis to one scope, as scoped commands do.
func BenchmarkAnalysisIn(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			a := Analyze(plan(n).ts, plan(n).last, 72*time.Hour, benchNow)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				_ = a.In(View{Scope: "feature-1"})
			}
		})
	}
}

// BenchmarkApprovable is the approvable list (and the to_review part of context).
func BenchmarkApprovable(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			a := Analyze(plan(n).ts, plan(n).last, 72*time.Hour, benchNow)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				_, _ = a.Approvable()
			}
		})
	}
}

// BenchmarkComputeInsights is the monitor's insights page: throughput, cycle times, aging
// and the forecast, from the logs.
func BenchmarkComputeInsights(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			p := plan(n)
			a := Analyze(p.ts, p.last, 72*time.Hour, benchNow)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				_ = ComputeInsights(p.ts, p.logs, a, 14, 8, benchNow)
			}
		})
	}
}

// BenchmarkSearch is gtix search over titles, text and logs.
func BenchmarkSearch(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			p := plan(n)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				_ = Search(p.ts, p.logs, "epic halfway")
			}
		})
	}
}
