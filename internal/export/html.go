package export

import (
	"html/template"
	"io"
	"slices"
	"strings"
	"time"

	"gtix.dev/internal/render"
	"gtix.dev/internal/ticket"
)

// htmlLogN is how many of the newest log entries each ticket of the page shows.
const htmlLogN = 5

type htmlRef struct {
	ID, Title, Status, Priority string
	OnPage                      bool   // the page has the ticket: link to it
	Elsewhere                   string // the scope of a ticket outside the view
	Later                       bool   // put off
}

type htmlEntry struct{ TS, Actor, Kind, Msg string }

type htmlTicket struct {
	htmlRef
	Type, Assignee, Reviewer, Scope, Branch string
	Labels                                  []string
	Parent                                  *htmlRef
	Deps                                    []htmlRef
	Ready                                   bool
	Description, Acceptance                 string
	Created, Updated, ClosedAt              string
	Log                                     []htmlEntry
	LogTotal                                int
}

type htmlGroup struct {
	Key, Title      string
	Tickets         []htmlTicket
	Count, Unlisted int
}

type htmlEpic struct {
	Ref                                htmlRef
	Pct, Closed, Total, Active, Review int
}

type htmlPage struct {
	Project, Generated, View string
	Total, Listed, Ready     int
	Groups                   []htmlGroup
	Critical                 []htmlRef
	Epics                    []htmlEpic
}

// HTML writes one self-contained page (inline CSS, no script, nothing loaded from
// elsewhere): the summary, the tickets by section, each expandable, the critical path and
// the epics with their progress. html/template escapes every value taken from a ticket.
func HTML(w io.Writer, d Data) error {
	a := d.analysis()
	onPage := map[string]bool{}
	for _, t := range d.Tickets {
		onPage[t.ID] = true
	}
	ref := func(t *ticket.Ticket) htmlRef {
		r := htmlRef{ID: t.ID, Title: t.Title, Status: string(t.Status), Priority: t.PriorityLabel(),
			OnPage: onPage[t.ID], Later: a.Later[t.ID]}
		if a.View.Active() && !a.View.Shows(t) {
			r.Elsewhere = ticket.ScopeLabel(t)
		}
		return r
	}
	stamp := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(ticket.TimeLayout + " UTC")
	}
	p := htmlPage{Project: d.Project, Generated: d.Generated.Format(ticket.TimeLayout + " MST"),
		View: viewName(a), Listed: len(d.Tickets)}
	if p.Project == "" {
		p.Project = "gtix"
	}
	gs := groups(&d)
	p.Total = total(gs)
	for _, g := range gs {
		hg := htmlGroup{Key: g.Key, Title: g.Title, Count: g.Count, Unlisted: g.Unlisted()}
		for _, t := range g.Tickets {
			ht := htmlTicket{htmlRef: ref(t), Type: string(t.Type), Assignee: t.Assignee, Reviewer: t.Reviewer,
				Scope: t.Scope, Branch: t.Branch, Labels: t.Labels, Description: t.Description,
				Acceptance: t.Acceptance, Created: stamp(t.Created), Updated: stamp(t.Updated),
				ClosedAt: stamp(t.ClosedAt), Ready: t.Status == ticket.Open && isReady(a, t)}
			if ht.Ready {
				p.Ready++
			}
			if t.Parent != "" {
				r := htmlRef{ID: t.Parent}
				if pt := a.ByID[t.Parent]; pt != nil {
					r = ref(pt)
				}
				ht.Parent = &r
			}
			for _, id := range t.Deps {
				r := htmlRef{ID: id, Status: "missing"}
				if dt := a.ByID[id]; dt != nil {
					r = ref(dt)
				}
				ht.Deps = append(ht.Deps, r)
			}
			log := d.Logs[t.ID]
			ht.LogTotal = len(log)
			for _, e := range slices.Backward(log[max(0, len(log)-htmlLogN):]) {
				ht.Log = append(ht.Log, htmlEntry{TS: stamp(e.TS), Actor: e.Actor, Kind: string(e.Kind), Msg: render.EntryMsg(e)})
			}
			hg.Tickets = append(hg.Tickets, ht)
		}
		p.Groups = append(p.Groups, hg)
	}
	for _, t := range a.Critical {
		p.Critical = append(p.Critical, ref(t))
	}
	for _, e := range a.Epics {
		p.Epics = append(p.Epics, htmlEpic{Ref: ref(e.T), Pct: e.Pct(), Closed: e.Closed,
			Total: e.Total, Active: e.Active, Review: e.Rev})
	}
	var b strings.Builder
	if err := page.Execute(&b, p); err != nil {
		return err
	}
	_, err := io.WriteString(w, b.String())
	return err
}

var page = template.Must(template.New("page").Parse(pageHTML))

const pageHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="generator" content="gtix">
<title>{{.Project}} tickets</title>
<style>
:root{--bg:#fafaf9;--fg:#1c1917;--muted:#78716c;--card:#fff;--line:#e7e5e4;--accent:#2563eb;
--open:#0891b2;--in_progress:#d97706;--in_review:#7c3aed;--blocked:#dc2626;--closed:#16a34a;color-scheme:light dark}
@media (prefers-color-scheme:dark){:root{--bg:#1c1917;--fg:#e7e5e4;--muted:#a8a29e;--card:#292524;--line:#44403c;--accent:#60a5fa;
--open:#22d3ee;--in_progress:#fbbf24;--in_review:#a78bfa;--blocked:#f87171;--closed:#4ade80}}
*{box-sizing:border-box}
body{margin:0;padding:1rem;background:var(--bg);color:var(--fg);font:15px/1.45 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:90rem;margin:0 auto}
h1{margin:0 0 .2rem;font-size:1.5rem}
h2{font-size:1.1rem;margin:1.6rem 0 .6rem}
a{color:var(--accent)}
.muted{color:var(--muted)}
.id{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:.85em;color:var(--muted)}
.cards{display:flex;flex-wrap:wrap;gap:.5rem;margin-top:1rem}
.card{background:var(--card);border:1px solid var(--line);border-radius:.5rem;padding:.5rem .8rem;min-width:7rem}
.card b{display:block;font-size:1.4rem}
.board{display:grid;grid-template-columns:repeat(auto-fit,minmax(17rem,1fr));gap:1rem;align-items:start}
.col{background:var(--card);border:1px solid var(--line);border-top:4px solid var(--c,var(--line));border-radius:.5rem;padding:.6rem}
.col h2{margin:0 0 .5rem}
.in_progress{--c:var(--in_progress)}.in_review{--c:var(--in_review)}.open{--c:var(--open)}.blocked{--c:var(--blocked)}.closed{--c:var(--closed)}
details:target{outline:2px solid var(--accent);outline-offset:2px}
details{border-top:1px solid var(--line);padding:.4rem 0}
summary{cursor:pointer;list-style-position:outside;margin-left:1rem}
summary .t{font-weight:600}
.badge{display:inline-block;border:1px solid var(--line);border-radius:.3rem;padding:0 .3rem;font-size:.8em;margin-right:.2rem;white-space:nowrap}
.badge.st{border-color:var(--c,var(--line));color:var(--c,var(--fg))}
.p0,.p1{font-weight:700}
.text{white-space:pre-wrap;overflow-wrap:anywhere;background:var(--bg);border-radius:.3rem;padding:.4rem .6rem;margin:.3rem 0}
dl{display:grid;grid-template-columns:max-content 1fr;gap:.1rem .7rem;margin:.4rem 0}
dt{color:var(--muted)}dd{margin:0;overflow-wrap:anywhere}
ol.path{padding-left:1.6rem}
.bar{height:.5rem;background:var(--line);border-radius:.25rem;overflow:hidden;margin:.2rem 0}
.bar span{display:block;height:100%;background:var(--closed)}
ul.log{list-style:none;padding:0;margin:.3rem 0;font-size:.9em}
ul.log li{border-left:2px solid var(--line);padding-left:.5rem;margin:.2rem 0;overflow-wrap:anywhere}
@media (max-width:40rem){body{padding:.6rem}.board{grid-template-columns:1fr}}
</style>
</head>
<body>
<main>
<header>
<h1>{{.Project}} tickets</h1>
<div class="muted">Generated {{.Generated}} by gtix · {{.View}} · {{.Listed}} ticket(s) listed · read-only snapshot</div>
<div class="cards">
<div class="card"><b>{{.Total}}</b>tickets</div>
{{range .Groups}}<div class="card {{.Key}}"><b>{{.Count}}</b>{{.Title}}</div>
{{end}}<div class="card"><b>{{.Ready}}</b>ready</div>
</div>
</header>

<section>
<h2>Critical path</h2>
{{if .Critical}}<p class="muted">The longest chain of unfinished work, first to do first.</p>
<ol class="path">{{range .Critical}}<li>{{template "ref" .}}</li>
{{end}}</ol>{{else}}<p class="muted">No unfinished ticket waits on another.</p>{{end}}
</section>

{{if .Epics}}<section>
<h2>Epics</h2>
{{range .Epics}}<div>{{template "ref" .Ref}} <span class="muted">{{.Closed}}/{{.Total}} closed{{if .Active}}, {{.Active}} in progress{{end}}{{if .Review}}, {{.Review}} in review{{end}} · {{.Pct}}%</span>
<div class="bar"><span style="width:{{.Pct}}%"></span></div></div>
{{end}}</section>{{end}}

<section>
<h2>Tickets</h2>
<div class="board">
{{range .Groups}}<div class="col {{.Key}}">
<h2>{{.Title}} <span class="muted">({{.Count}})</span></h2>
{{if .Unlisted}}<p class="muted">{{.Unlisted}} not listed in this export (-c lists closed tickets).</p>
{{end}}{{range .Tickets}}<details id="t-{{.ID}}">
<summary><span class="badge {{if or (eq .Priority "P0") (eq .Priority "P1")}}p1{{end}}">{{.Priority}}</span><span class="t">{{.Title}}</span> <span class="id">{{.ID}}</span>{{if .Ready}} <span class="badge st open">ready</span>{{end}}{{if .Assignee}} <span class="muted">@{{.Assignee}}</span>{{end}}</summary>
<dl>
<dt>Status</dt><dd>{{.Status}}</dd>
<dt>Type</dt><dd>{{.Type}}</dd>
{{if .Labels}}<dt>Labels</dt><dd>{{range .Labels}}<span class="badge">{{.}}</span>{{end}}</dd>{{end}}
{{if .Scope}}<dt>Scope</dt><dd>{{.Scope}}</dd>{{end}}
{{if .Reviewer}}<dt>Reviewer</dt><dd>@{{.Reviewer}}</dd>{{end}}
{{if .Branch}}<dt>Branch</dt><dd><span class="id">{{.Branch}}</span></dd>{{end}}
{{with .Parent}}<dt>Parent</dt><dd>{{template "ref" .}}</dd>{{end}}
{{if .Deps}}<dt>Depends on</dt><dd>{{range .Deps}}<div>{{template "ref" .}}</div>{{end}}</dd>{{end}}
<dt>Created</dt><dd>{{.Created}}</dd>
<dt>Updated</dt><dd>{{.Updated}}</dd>
{{if .ClosedAt}}<dt>Closed</dt><dd>{{.ClosedAt}}</dd>{{end}}
</dl>
{{if .Description}}<div class="text">{{.Description}}</div>{{end}}
{{if .Acceptance}}<strong>Acceptance criteria</strong><div class="text">{{.Acceptance}}</div>{{end}}
{{if .Log}}<strong>Log</strong> <span class="muted">({{len .Log}} newest of {{.LogTotal}})</span>
<ul class="log">{{range .Log}}<li><span class="muted">{{.TS}} {{.Actor}} · {{.Kind}}</span> {{.Msg}}</li>
{{end}}</ul>{{end}}
</details>
{{else}}{{if not .Unlisted}}<p class="muted">None</p>{{end}}
{{end}}</div>
{{end}}</div>
</section>
</main>
</body>
</html>
{{define "ref"}}<span class="badge st {{.Status}}">{{if .Status}}{{.Status}}{{else}}?{{end}}</span>{{if .OnPage}}<a href="#t-{{.ID}}">{{.ID}}</a>{{else}}<span class="id">{{.ID}}</span>{{end}} {{.Title}}{{if .Elsewhere}} <span class="muted">◇{{.Elsewhere}}</span>{{end}}{{if .Later}} <span class="muted">(put off)</span>{{end}}{{end}}
`
