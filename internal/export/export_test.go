package export

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"gtix.dev/internal/ticket"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// fixture is a small plan: an epic with a closed child, work in progress and in review, a
// ready ticket, one blocked by the work in progress, and a closed one.
func fixture() Data {
	at := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	ts := []*ticket.Ticket{
		{ID: "gt-epic", Title: "Parser epic", Status: ticket.Open, Type: "epic", Priority: 1, Created: at(0), Updated: at(0)},
		{ID: "gt-done", Title: "Lexer", Status: ticket.Closed, Type: "task", Priority: 1, Parent: "gt-epic", Created: at(1), Updated: at(5), ClosedAt: at(5)},
		{ID: "gt-wip", Title: "Grammar", Status: ticket.InProgress, Type: "feature", Priority: 1, Parent: "gt-epic", Assignee: "ana",
			Labels: []string{"parser", "m1"}, Created: at(2), Updated: at(6), Description: "Write the grammar.\n\n# Notes\nkeep it small",
			Acceptance: "- parses the examples"},
		{ID: "gt-rev", Title: "Errors", Status: ticket.InReview, Type: "task", Priority: 2, Assignee: "bo", Created: at(3), Updated: at(7)},
		{ID: "gt-ready", Title: "Docs", Status: ticket.Open, Type: "task", Priority: 3, Created: at(4), Updated: at(4)},
		{ID: "gt-blocked", Title: "Codegen", Status: ticket.Open, Type: "task", Priority: 1, Parent: "gt-epic", Deps: []string{"gt-wip"}, Created: at(5), Updated: at(5)},
	}
	logs := map[string][]ticket.Entry{
		"gt-wip": {
			{TS: at(2), Ticket: "gt-wip", Actor: "ana", Kind: ticket.KindCreate},
			{TS: at(3), Ticket: "gt-wip", Actor: "ana", Kind: ticket.KindStatus, From: ticket.Open, To: ticket.InProgress},
			{TS: at(6), Ticket: "gt-wip", Actor: "ana", Kind: "progress", Msg: "half the rules done"},
		},
	}
	return Data{Project: "demo", Generated: at(8), Tickets: ts, Logs: logs}
}

func export(t *testing.T, format string, d Data) string {
	t.Helper()
	var b bytes.Buffer
	if err := Write(&b, format, d); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// The JSON export is an array of every field plus the whole log (empty, never null), oldest
// ticket first: the shape gtix import reads.
func TestJSONHasEveryFieldAndTheLog(t *testing.T) {
	out := export(t, "json", fixture())
	var recs []map[string]any
	if err := json.Unmarshal([]byte(out), &recs); err != nil {
		t.Fatal(err)
	}
	if len(recs) != 6 || recs[0]["id"] != "gt-epic" || recs[5]["id"] != "gt-blocked" {
		t.Fatalf("want 6 tickets oldest first, got %v", recs)
	}
	for _, r := range recs {
		for _, k := range []string{"id", "title", "status", "labels", "deps", "closed_at", "description", "acceptance", "log"} {
			if _, ok := r[k]; !ok {
				t.Fatalf("%v lacks %q", r["id"], k)
			}
		}
		if r["log"] == nil {
			t.Fatalf("%v has a null log", r["id"])
		}
	}
	if log := recs[2]["log"].([]any); len(log) != 3 || log[2].(map[string]any)["msg"] != "half the rules done" {
		t.Fatalf("log of gt-wip: %v", recs[2]["log"])
	}
	var back []Record
	if err := json.Unmarshal([]byte(out), &back); err != nil || back[2].Acceptance != "- parses the examples" {
		t.Fatalf("does not read back: %v %+v", err, back)
	}
}

// The Markdown document has the summary, then every section in a fixed order with each
// ticket once; descriptions are quoted so their headings cannot break the outline, and
// markup in a title is escaped.
func TestMarkdownSummaryAndSections(t *testing.T) {
	d := fixture()
	d.Tickets[3].Title = "Errors *bold* <b>"
	out := export(t, "md", d)
	for _, want := range []string{
		"# demo tickets\n",
		"Generated 2026-12-01 17:00 UTC by gtix, all scopes, 6 ticket(s) listed.",
		"| In progress | 1 |", "| In review | 1 |", "| Open | 2 |", "| Blocked | 1 |", "| Closed | 1 |", "| **Total** | **6** |",
		"### gt-wip: Grammar\n\n**P1** · feature · @ana · `parser` `m1` · parent gt-epic",
		"> Write the grammar.\n>\n> # Notes\n",
		"**Acceptance criteria**\n\n> - parses the examples",
		"Waits on: gt-wip (in_progress)",
		"Errors \\*bold\\* &lt;b&gt;",
		"### gt-ready: Docs\n\n**P3** · task · ready",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	order := []string{"## In progress (1)", "## In review (1)", "## Open (2)", "## Blocked (1)", "## Closed (1)"}
	last := -1
	for _, h := range order {
		i := strings.Index(out, h)
		if i < last {
			t.Fatalf("%q out of order in:\n%s", h, out)
		}
		last = i
	}
	// the ready ticket comes before the epic, which is open but not ready
	if strings.Index(out, "gt-ready:") > strings.Index(out, "gt-epic:") {
		t.Fatalf("ready work is not first in Open:\n%s", out)
	}
}

// The HTML page is self-contained (no scripts, links or loads from elsewhere), escapes a
// title that holds a script, and shows the sections, the critical path, the epic progress
// and the newest log entries in expandable tickets.
func TestHTMLIsSelfContainedAndEscaped(t *testing.T) {
	clean := export(t, "html", fixture())
	for _, bad := range []string{"<script", "<link", "<img", "src=", "@import", "url(", "http"} {
		if strings.Contains(clean, bad) {
			t.Fatalf("page loads or runs something: %q", bad)
		}
	}
	d := fixture()
	d.Tickets[4].Title = `<script>alert("x")</script>`
	d.Tickets[4].Description = `<img src=x onerror=alert(1)>`
	d.Project = "demo <i>"
	out := export(t, "html", d)
	for _, bad := range []string{"<script", "<img", "<i>"} {
		if strings.Contains(out, bad) {
			t.Fatalf("unescaped %q", bad)
		}
	}
	for _, want := range []string{
		"&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;",
		"&lt;img src=x onerror=alert(1)&gt;",
		"<title>demo &lt;i&gt; tickets</title>",
		"prefers-color-scheme:dark",
		`<details id="t-gt-wip">`,
		`<div class="col blocked">`,
		"half the rules done",                    // the newest log entry
		"open → in_progress",                     // a status move as render.EntryMsg puts it
		"(3 newest of 3)",                        // how much of the log is shown
		`style="width:33%"`,                      // the epic: 1 of its 3 children closed
		`<a href="#t-gt-wip">gt-wip</a> Grammar`, // the critical path links to the ticket
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	checkAnchors(t, out)
	i, j := strings.Index(out, "Critical path"), strings.Index(out, "Epics")
	if path := out[i:j]; !strings.Contains(path, "gt-wip") || !strings.Contains(path, "gt-blocked") {
		t.Fatalf("critical path: %s", path)
	}
}

// An unknown format is refused with the list of the known ones.
func TestUnknownFormat(t *testing.T) {
	if err := Write(&bytes.Buffer{}, "xml", fixture()); err == nil || !strings.Contains(err.Error(), "json, md, html") {
		t.Fatalf("got %v", err)
	}
}

var hrefRE = regexp.MustCompile(`href="#(t-[^"]+)"`)

// checkAnchors fails when a link of the page points at a ticket the page does not have.
func checkAnchors(t *testing.T, page string) {
	t.Helper()
	for _, m := range hrefRE.FindAllStringSubmatch(page, -1) {
		if !strings.Contains(page, `id="`+m[1]+`"`) {
			t.Fatalf("link to %s, which is not on the page", m[1])
		}
	}
}

// Closed tickets left out of the export (no -c) still count in the summary and their
// section says how many are not listed; links go only to tickets on the page.
func TestUnlistedClosedTicketsStillCount(t *testing.T) {
	d := fixture()
	d.Analysis = ticket.Analyze(d.Tickets, nil, 0, d.Generated)
	d.Tickets = slices.DeleteFunc(slices.Clone(d.Tickets), func(t *ticket.Ticket) bool { return t.Status == ticket.Closed })
	out := export(t, "md", d)
	for _, want := range []string{"5 ticket(s) listed", "| Closed | 1 |", "| **Total** | **6** |", "## Closed (1)\n\n_1 not listed in this export"} {
		if !strings.Contains(out, want) {
			t.Errorf("md misses %q:\n%s", want, out)
		}
	}
	page := export(t, "html", d)
	if !strings.Contains(page, `<b>1</b>Closed`) || !strings.Contains(page, "1 not listed in this export") || strings.Contains(page, "gt-done") {
		t.Fatalf("html counts:\n%s", page)
	}
	checkAnchors(t, page)
}
