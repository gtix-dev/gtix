package render

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

var update = flag.Bool("update", false, "write the golden files anew")

// detailCase is a ticket with every part Detail writes: fields, relations both ways and in
// another scope, a missing dependency, description and acceptance, a start at a commit, links,
// a handoff, and a log long enough to be cut by LogN and with an entry cut unless Full.
func detailCase() (*ticket.Ticket, *ticket.Analysis, []ticket.Entry) {
	at := now.Add(-50 * time.Hour)
	mk := func(id, title string, st ticket.Status) *ticket.Ticket {
		return &ticket.Ticket{ID: id, Title: title, Status: st, Type: "task", Priority: 2, Created: at, Updated: at}
	}
	t := mk("gt-1", "Render the detail", ticket.InProgress)
	t.Assignee, t.Branch, t.Reviewer, t.Scope, t.Labels = "agent-7", "feature/detail", "ruth", "f1", []string{"render", "golden"}
	t.Parent, t.Deps = "gt-ep", []string{"gt-dep", "gt-gone"}
	t.Description = "Describe the ticket.\n\nTwo paragraphs of it."
	t.Acceptance = "- every part is shown\n- the log is cut\n"
	ep := mk("gt-ep", "The epic", ticket.Open)
	ep.Type, ep.Scope = "epic", "f1"
	dep := mk("gt-dep", "Done before", ticket.Closed)
	dep.Scope, dep.ClosedAt = "f2", at.Add(time.Hour)
	waits := mk("gt-w", "Waits on it", ticket.Open)
	waits.Scope, waits.Deps = "f1", []string{"gt-1"}
	kid := mk("gt-k", "A child of it", ticket.Open)
	kid.Scope, kid.Parent = "f1", "gt-1"
	ts := []*ticket.Ticket{t, ep, dep, waits, kid}
	a := ticket.Analyze(ts, nil, 0, now).In(ticket.View{Scope: "f1"})
	commit := "0123456789abcdef0123"
	long := strings.Repeat("a long progress message that wraps over several lines ", 12)
	log := []ticket.Entry{
		{TS: at, Ticket: "gt-1", Actor: "ruth", Kind: "create", Msg: "Render the detail"},
		{TS: at.Add(time.Hour), Ticket: "gt-1", Actor: "agent-7", Kind: ticket.KindStatus, From: ticket.Open, To: ticket.InProgress, Commit: commit, Dirty: 2},
		{TS: at.Add(2 * time.Hour), Ticket: "gt-1", Actor: "agent-7", Kind: "progress", Msg: long},
		{TS: at.Add(3 * time.Hour), Ticket: "gt-1", Actor: "agent-7", Kind: ticket.KindLink, Msg: "#42"},
		{TS: at.Add(4 * time.Hour), Ticket: "gt-1", Actor: "agent-7", Kind: ticket.KindDecision, Msg: "golden files, not asserts"},
		{TS: at.Add(5 * time.Hour), Ticket: "gt-1", Actor: "agent-7", Kind: ticket.KindHandoff, Commit: commit, Handoff: &ticket.Handoff{
			Done: []string{"the header", "the relations"}, Remaining: []string{"the log, " + long}, Decisions: []string{"pin the clock"}, Uncertain: []string{"widths"}}},
		{TS: now.Add(-10 * time.Minute), Ticket: "gt-1", Actor: "agent-7", Kind: ticket.KindLink, Msg: "1a2b3c4d5e6f"},
	}
	return t, a, log
}

func TestDetailGolden(t *testing.T) {
	defer func(loc *time.Location) { time.Local = loc }(time.Local)
	time.Local = time.UTC
	detail := func(tk *ticket.Ticket, a *ticket.Analysis, log []ticket.Entry, o DetailOpts) string {
		o.Now = now // the ages count from it
		return Detail(tk, a, log, o)
	}
	tk, a, log := detailCase()
	since := func(sha string) int { return 3 }
	cases := []struct {
		name string
		o    DetailOpts
	}{
		{"default", DetailOpts{}},
		{"full", DetailOpts{Full: true}},
		{"lastn", DetailOpts{LogN: 3}},
		{"narrow-since", DetailOpts{Width: 50, Since: since}},
		{"wide-full-since", DetailOpts{Width: 160, Full: true, LogN: 2, Since: since}},
		{"since-one", DetailOpts{Since: func(string) int { return 1 }}},
		{"since-off-branch", DetailOpts{Since: func(string) int { return -1 }}},
	}
	var b strings.Builder
	for _, c := range cases {
		b.WriteString("=== " + c.name + "\n" + detail(tk, a, log, c.o) + "\n")
	}
	handoffOnly := append(log[:3:3], log[5]) // a handoff, no links
	b.WriteString("=== handoff-no-links\n" + detail(tk, a, handoffOnly, DetailOpts{}) + "\n")
	linksOnly := append(log[:4:4], log[6]) // links, no handoff
	b.WriteString("=== links-no-handoff\n" + detail(tk, a, linksOnly, DetailOpts{}) + "\n")
	plain := log[:3:3] // a log with no handoff and no links
	b.WriteString("=== no-handoff-no-links\n" + detail(tk, a, plain, DetailOpts{}) + "\n")
	bare := &ticket.Ticket{ID: "gt-b", Title: "Bare", Status: ticket.Open, Type: "bug", Priority: 0, Created: now, Updated: now}
	b.WriteString("=== bare\n" + detail(bare, ticket.Analyze([]*ticket.Ticket{bare}, nil, 0, now), nil, DetailOpts{}) + "\n")
	path := filepath.Join("testdata", "detail.golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wl, gl := strings.Split(string(want), "\n"), strings.Split(b.String(), "\n")
	name := ""
	for i := range max(len(wl), len(gl)) {
		w, g := "", ""
		if i < len(wl) {
			w = wl[i]
		}
		if i < len(gl) {
			g = gl[i]
		}
		if strings.HasPrefix(w, "=== ") {
			name = w[4:]
		}
		if w != g {
			t.Fatalf("%s, case %s, line %d (go test -run DetailGolden -update writes it anew):\nwant %q\ngot  %q", path, name, i+1, w, g)
		}
	}
}
