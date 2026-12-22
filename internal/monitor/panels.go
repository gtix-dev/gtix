// Package monitor is the gtix dashboard: a live TUI and a plain one-shot snapshot that share
// the same panels.
package monitor

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/render"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

var (
	cDim     = lipgloss.AdaptiveColor{Light: "245", Dark: "243"}
	cAccent  = lipgloss.AdaptiveColor{Light: "25", Dark: "75"}
	cOK      = lipgloss.AdaptiveColor{Light: "28", Dark: "78"}
	cWarn    = lipgloss.AdaptiveColor{Light: "130", Dark: "214"}
	cBad     = lipgloss.AdaptiveColor{Light: "160", Dark: "203"}
	cReview  = lipgloss.AdaptiveColor{Light: "90", Dark: "177"}
	sDim     = lipgloss.NewStyle().Foreground(cDim)
	sBold    = lipgloss.NewStyle().Bold(true)
	sTitle   = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	sWarn    = lipgloss.NewStyle().Foreground(cWarn)
	sBad     = lipgloss.NewStyle().Foreground(cBad)
	sOK      = lipgloss.NewStyle().Foreground(cOK)
	sReview  = lipgloss.NewStyle().Foreground(cReview)
	sRecent  = lipgloss.NewStyle().Bold(true).Underline(true)
	sCursor  = lipgloss.NewStyle().Reverse(true)
	sScope   = lipgloss.NewStyle().Foreground(cReview).Faint(true)
	boxStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(cDim)
	boxFocus = boxStyle.BorderForeground(cAccent)
)

// row is one selectable entry of a panel. The wide layout prints it on one line
// (lead title suffix, or lead suffix title when metaFirst); the compact layout prints a card:
// lead and suffix on the first line, the title word-wrapped below. id is the ticket it opens.
type row struct {
	id                  string
	lead, title, suffix string // styled
	metaFirst           bool
	act                 intent // what choosing it does; none: open the ticket id
	scope               string // the scope a scopes-panel row selects
	under               string // the ticket an expanded row is a child of ("" at the top)
	kids                bool   // the row's ticket has children: + expands it
	depth               int    // how deep under an expanded row (0 at the top)
	pre                 string // its place in the tree: the indent and ▸/▾ (tree)
	// grow renders lead, title and suffix again for w columns (without pre), when the row
	// has more to show on a wider line: longer bars, words for the marks
	grow func(w int) (lead, title, suffix string)
}

// fitted is the row as shown in w columns.
func (r row) fitted(w int) row {
	if r.grow != nil {
		r.lead, r.title, r.suffix = r.grow(w - lipgloss.Width(r.pre))
	}
	return r
}

// onMark says column x of the row's text is on its ▸/▾ marker, where a tap folds it.
func (r row) onMark(x int) bool { return r.kids && x >= 2*r.depth && x < 2*r.depth+2 }

func (r row) line() string {
	parts := []string{r.lead, r.title, r.suffix}
	if r.metaFirst {
		parts = []string{r.lead, r.suffix, r.title}
	}
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return r.pre + strings.Join(out, " ")
}

type panel struct {
	key   panelID
	title string // "In progress (8)"
	short string // tab label: "Now"
	n     int    // count for the tab label, -1 for none
	rows  []row
	empty string // shown when rows is empty
}

// data is one loaded state of the store with everything the panels need.
type data struct {
	at          storePlace // where the store is
	sn          *store.Snapshot
	a           *ticket.Analysis    // restricted to the scope worked in
	full        *ticket.Analysis    // the whole plan
	how         Origin              // the scope shown and where it comes from
	branchScope string              // the scope of the branch, even while another is viewed
	branchHow   coderepo.How        // how the branch's scope came (kept: from the branch before)
	branch      string              // the checked-out code branch; "" or HEAD when none
	bound       map[string][]string // local branches per scope
	last        map[string]time.Time
	sync        store.SyncStatus
	now         time.Time
	ins         *ticket.Insights            // computed on first use
	recent      []ticket.Entry              // the newest log entries, sorted on first use: every redraw needs them
	kids        map[string][]*ticket.Ticket // children by parent, open first: built on first use
	// hideFinished is Options.HideFinishedScopes: finished scopes idle longer leave the Scopes panel
	hideFinished time.Duration
}

func statusMark(st ticket.Status) string {
	switch st {
	case ticket.Open:
		return sDim.Render("○")
	case ticket.InProgress:
		return sWarn.Render("●")
	case ticket.InReview:
		return sReview.Render("◎")
	}
	return sOK.Render("✓")
}

func prio(t *ticket.Ticket) string {
	p := t.PriorityLabel()
	switch t.Priority {
	case 0:
		return sBad.Bold(true).Render(p)
	case 1:
		return sWarn.Render(p)
	case 2:
		return p
	}
	return sDim.Render(p)
}

// trow is a ticket row: "P1 ○ id" lead, the title, and a suffix; recently changed tickets
// are emphasized.
func (d *data) trow(t *ticket.Ticket, prefix, suffix string) row {
	id := sBold.Render(t.ID)
	if d.now.Sub(d.last[t.ID]) < 2*time.Minute {
		id = sRecent.Render(t.ID)
	}
	return row{id: t.ID, lead: prefix + fmt.Sprintf("%s %s %s", prio(t), statusMark(t.Status), id), title: t.Title, suffix: suffix}
}

// foreign reports whether t belongs to another scope than the one worked in.
func (d *data) foreign(t *ticket.Ticket) bool { return d.a.View.Active() && !d.a.View.Shows(t) }

// tag is the dimmed scope marker of a ticket from another scope, "" otherwise.
func (d *data) tag(t *ticket.Ticket) string {
	if !d.foreign(t) {
		return ""
	}
	return sScope.Render("◇" + ticket.ScopeLabel(t))
}

// ref is a ticket id as a reference, tagged when it belongs to another scope.
func (d *data) ref(t *ticket.Ticket) string {
	if d.foreign(t) {
		return sDim.Render(t.ID) + d.tag(t)
	}
	return t.ID
}

// match reports whether a ticket matches every word of the (lower-case) filter: "@who" the
// assignee, "#label" a label, "type:bug" the type, "p0".."p4" the priority, any other word
// the id, title, labels, assignee, branch or type.
func match(t *ticket.Ticket, f string) bool { return f == "" || ticket.Match(t, f) }

// panels are the board's panels for the search filter and the session's choices p.
func (d *data) panels(filter string, p prefs) panelList {
	f := strings.ToLower(filter)
	a := d.a

	active := panel{key: pActive, short: "Now", n: len(a.Active), title: fmt.Sprintf("In progress (%d)", len(a.Active)), empty: "nobody is working"}
	for _, t := range a.Active {
		if match(t, f) {
			active.rows = append(active.rows, d.trow(t, "", d.who(t)))
		}
	}

	review := panel{key: pReview, short: "Review", n: len(a.Review), title: fmt.Sprintf("In review (%d)", len(a.Review)), empty: "nothing awaits review"}
	for _, t := range a.Review {
		if match(t, f) {
			review.rows = append(review.rows, d.trow(t, "", d.who(t)))
		}
	}

	ready := panel{key: pReady, short: "Next", n: len(a.Ready), title: fmt.Sprintf("Ready (%d) · ▶ next", len(a.Ready)), empty: "nothing ready"}
	for i, t := range a.Ready {
		if !match(t, f) {
			continue
		}
		suffix := ""
		if u := a.Unblocks[t.ID]; u > 0 {
			suffix = sWarn.Render(fmt.Sprintf("unblocks %d", u))
		}
		if from := a.InheritedFrom[t.ID]; from != "" {
			suffix = strings.TrimSpace(sWarn.Render(fmt.Sprintf("P%d for %s", a.Effective[t.ID], from)) + " " + suffix)
		}
		switch {
		case a.Strays[t.ID]:
			suffix = strings.TrimSpace(suffix + " " + sBad.Render("parent closed"))
		case a.Later[t.ID]:
			suffix = strings.TrimSpace(suffix + " " + sDim.Render("later"))
		}
		mark := "  "
		if i == 0 {
			mark = sTitle.Render("▶ ")
		}
		ready.rows = append(ready.rows, d.trow(t, mark, suffix))
	}

	blocked := panel{key: pBlocked, short: "Blocked", n: len(a.Blocked), title: fmt.Sprintf("Blocked (%d)", len(a.Blocked)), empty: "nothing blocked"}
	for _, b := range a.Blocked {
		if !match(b.T, f) {
			continue
		}
		var by []string
		for _, t := range b.By {
			by = append(by, d.ref(t))
		}
		blocked.rows = append(blocked.rows, d.trow(b.T, "", sBad.Render("⟵ ")+strings.Join(by, " ")))
	}

	crit := panel{key: pCritical, short: "Critical", n: len(a.Critical), title: fmt.Sprintf("Critical path (%d)", len(a.Critical)), empty: "no dependency chains"}
	for i, t := range a.Critical {
		mark := ""
		switch {
		case a.Later[t.ID]:
			mark = " " + sBad.Render("later")
		case a.Strays[t.ID]:
			mark = " " + sBad.Render("parent closed")
		}
		r := d.trow(t, sDim.Render(fmt.Sprintf("%2d. ", i+1)), d.tag(t)+mark)
		if d.foreign(t) {
			r.title = sDim.Render(t.Title)
		}
		crit.rows = append(crit.rows, r)
	}
	if bs := ticket.Bottlenecks(a, 5); len(bs) > 0 {
		crit.rows = append(crit.rows, row{lead: sDim.Render("most unblocking:")})
		for _, id := range bs {
			crit.rows = append(crit.rows, d.trow(a.ByID[id], "", sWarn.Render(fmt.Sprintf("unblocks %d", a.Unblocks[id]))))
		}
	}

	epics := panel{key: pEpics, short: "Epics", n: len(a.Epics), title: fmt.Sprintf("Epics (%d)", len(a.Epics)), empty: "no open epics"}
	for _, e := range a.Epics {
		if !match(e.T, f) {
			continue
		}
		stats := sDim.Render(fmt.Sprintf("%d/%d", e.Closed, e.Total))
		if e.Active > 0 {
			stats += " " + sWarn.Render(fmt.Sprintf("●%d", e.Active))
		}
		if e.Rev > 0 {
			stats += " " + sReview.Render(fmt.Sprintf("◎%d", e.Rev))
		}
		lead := func(bar int) string {
			return fmt.Sprintf("%s %3d%% %s %s", progressBar(e.Pct(), bar), e.Pct(), stats, sBold.Render(e.T.ID))
		}
		title := e.T.Title
		epics.rows = append(epics.rows, row{id: e.T.ID, lead: lead(10), title: title,
			grow: func(w int) (string, string, string) { // a longer bar on a wider line, the same on every row
				return lead(max(10, min(20, w/8))), title, ""
			}})
	}

	activity := panel{key: pActivity, short: "Activity", n: -1, title: "Activity", empty: "no log entries"}
	if d.recent == nil {
		d.recent = d.sn.Recent(400)
	}
	for _, e := range d.recent {
		if f != "" && !strings.Contains(strings.ToLower(e.Ticket+" "+e.Actor+" "+e.Msg), f) {
			continue
		}
		if t := a.ByID[e.Ticket]; t != nil && !a.View.Shows(t) {
			continue
		}
		activity.rows = append(activity.rows, d.activityRow(e))
		if len(activity.rows) >= 50 {
			break
		}
	}

	ps := []panel{active, review, ready, blocked, crit, epics, activity, d.closedPanel(f)}
	if f != "" {
		ps = append([]panel{d.found(f)}, ps...)
	}
	if sc, ok := d.scopes(p.scopeFind); ok {
		ps = append(ps, sc)
	}
	if a.View.Active() {
		ps = append(ps, d.boundary(f))
	}
	if warn := append(append([]string{}, a.Warnings...), d.sn.Errors...); len(warn) > 0 {
		w := panel{key: pWarnings, short: "Warnings", n: len(warn), title: fmt.Sprintf("Warnings (%d)", len(warn))}
		for _, x := range warn {
			w.rows = append(w.rows, row{id: firstField(x), lead: sWarn.Render("!"), title: x})
		}
		ps = append(ps, w)
	}
	for i := range ps {
		if !panelSpecs[ps[i].key].flat {
			ps[i].rows = d.tree(ps[i].rows, f, p.expanded)
		}
	}
	return ps
}

// children are the children of id in the view, open ones first by priority, closed last.
func (d *data) children(id string) []*ticket.Ticket {
	if d.kids == nil {
		d.kids = map[string][]*ticket.Ticket{}
		for _, t := range d.a.ByID {
			if t.Parent != "" {
				d.kids[t.Parent] = append(d.kids[t.Parent], t)
			}
		}
		for _, ks := range d.kids {
			sortChildren(ks)
		}
	}
	return d.kids[id]
}

// visibleChildren are the children the board shows of id: those that match the search f
// (lower case), all without one. Children in other scopes are shown, marked with their scope, as in
// a ticket.
func (d *data) visibleChildren(id, f string) []*ticket.Ticket {
	if f == "" {
		return d.children(id)
	}
	var ks []*ticket.Ticket
	for _, k := range d.children(id) {
		if match(k, f) {
			ks = append(ks, k)
		}
	}
	return ks
}

// sortChildren puts open children first, by priority, and closed ones last.
func sortChildren(ts []*ticket.Ticket) {
	slices.SortFunc(ts, func(x, y *ticket.Ticket) int {
		if (x.Status == ticket.Closed) != (y.Status == ticket.Closed) {
			if x.Status == ticket.Closed {
				return 1
			}
			return -1
		}
		return ticket.ByPriority(x, y) // then creation, then id: stable
	})
}

// tree marks the rows whose ticket has children (▸, ▾ when expanded) and puts the children
// of expanded ones under them, indented; they expand in turn. A panel without such rows is
// left as it is.
func (d *data) tree(rows []row, f string, expanded map[string]bool) []row {
	if !slices.ContainsFunc(rows, func(r row) bool { return r.id != "" && len(d.visibleChildren(r.id, f)) > 0 }) {
		return rows
	}
	var out []row
	var add func(r row, depth int, seen map[string]bool)
	add = func(r row, depth int, seen map[string]bool) {
		ks := d.visibleChildren(r.id, f)
		mark := "  "
		if r.id != "" && len(ks) > 0 {
			r.kids, mark = true, sTitle.Render("▸ ")
			if expanded[r.id] {
				mark = sTitle.Render("▾ ")
			}
		}
		r.pre, r.depth = strings.Repeat("  ", depth)+mark, depth
		out = append(out, r)
		if !r.kids || !expanded[r.id] || seen[r.id] {
			return
		}
		seen[r.id] = true
		for _, k := range ks {
			if seen[k.ID] { // a parent cycle: not under itself again
				continue
			}
			c := d.trow(k, "", d.tag(k))
			c.under = r.id
			if k.Status == ticket.Closed {
				c.title = sDim.Render(k.Title)
			}
			add(c, depth+1, seen)
		}
		delete(seen, r.id)
	}
	for _, r := range rows {
		add(r, 0, map[string]bool{})
	}
	return out
}

// closedPanel lists the tickets of the view closed most recently, newest first.
func (d *data) closedPanel(f string) panel {
	var ts []*ticket.Ticket
	for _, t := range d.full.ByID {
		if t.Status == ticket.Closed && d.a.View.Shows(t) && match(t, f) {
			ts = append(ts, t)
		}
	}
	slices.SortFunc(ts, ticket.ByNewestClosed)
	p := panel{key: pClosed, short: "Closed", n: len(ts), title: fmt.Sprintf("Recently closed (%d) · O - reopen", len(ts)), empty: "nothing closed"}
	for _, t := range ts[:min(len(ts), 100)] {
		when := ""
		if !t.ClosedAt.IsZero() {
			when = sDim.Render(ticket.Age(d.now.Sub(t.ClosedAt)) + " ago")
		}
		if t.Reviewer != "" {
			when += sDim.Render(" ✓" + t.Reviewer)
		}
		p.rows = append(p.rows, d.trow(t, "", when))
	}
	return p
}

// found lists every ticket the filter matches, whatever its status or scope, so a search
// finds a ticket without visiting every panel: work in progress first, closed last.
func (d *data) found(f string) panel {
	var hits []*ticket.Ticket
	for _, t := range d.full.ByID {
		if match(t, f) {
			hits = append(hits, t)
		}
	}
	slices.SortFunc(hits, func(x, y *ticket.Ticket) int {
		return cmp.Or(cmp.Compare(x.Status.WorkRank(), y.Status.WorkRank()), cmp.Compare(x.Priority, y.Priority), cmp.Compare(x.ID, y.ID))
	})
	blocked := map[string]bool{}
	for _, b := range d.full.Blocked {
		blocked[b.T.ID] = true
	}
	p := panel{key: pFound, short: "Found", n: len(hits), empty: "no ticket matches",
		title: fmt.Sprintf("Found (%d) · every status and scope · esc - clear", len(hits))}
	for _, t := range hits {
		where := sDim.Render(t.Status.Label())
		switch {
		case blocked[t.ID]:
			where = sBad.Render("blocked")
		case d.full.Strays[t.ID]:
			where += " " + sBad.Render("parent closed")
		}
		p.rows = append(p.rows, d.trow(t, "", where+d.tag(t)))
	}
	return p
}

// scopes lists every scope like lazygit lists branches: the one in view first marked ▶,
// progress, status counts, ready and blocked work, dependencies with the scope in view and
// the local branches bound to it. Enter views a scope, b makes it the default of the branch
// (binds the branch to it). It is shown
// once any ticket has a scope or a scope is set.
func (d *data) scopes(find string) (panel, bool) {
	v := d.a.View
	cur := ""
	if v.Active() {
		cur = v.Scope
	}
	stats := ticket.ScopeStats(d.full, d.last, cur)
	// the scope in view and the branch's have a row even with no ticket (yet, or any more):
	// the ▶ and the cursor stand on it, and it can be chosen again
	added := false
	for _, want := range []string{cur, d.branchScope} {
		name := want
		if name == ticket.NoScope {
			name = ""
		}
		if want != "" && !slices.ContainsFunc(stats, func(s ticket.ScopeStat) bool { return s.Name == name }) {
			stats, added = append(stats, ticket.ScopeStat{Name: name, Counts: map[ticket.Status]int{}}), true
		}
	}
	if added {
		slices.SortFunc(stats, func(x, y ticket.ScopeStat) int { return ticket.CompareScopes(x.Name, y.Name) })
	}
	if len(stats) == 0 || (len(stats) == 1 && stats[0].Name == "" && d.branchScope == "" && v.Scope == "") {
		return panel{}, false
	}
	hidden := 0
	if find == "" && d.hideFinished > 0 { // finished a while ago: out of the way (/ finds them)
		stats = slices.DeleteFunc(stats, func(s ticket.ScopeStat) bool {
			keep := s.Name == "" || s.Name == cur || s.Name == d.branchScope || s.Total == 0 || s.Counts[ticket.Closed] < s.Total || s.Last.IsZero() || d.now.Sub(s.Last) < d.hideFinished
			if !keep {
				hidden++
			}
			return !keep
		})
	}
	on := "this branch"
	if d.branch != "" {
		on = "⎇" + d.branch
	}
	count := fmt.Sprint(len(stats))
	if hidden > 0 { // first: a narrow screen cuts the end of the title
		count += fmt.Sprintf(", %d finished hidden", hidden)
	}
	p := panel{key: pScopes, short: "Scopes", n: len(stats), title: fmt.Sprintf("Scopes (%s) · enter - view · b - set default for %s · / - find", count, on)}
	if f := strings.ToLower(find); f != "" { // only the matching scopes, nothing above them
		var hit []ticket.ScopeStat
		for _, s := range stats {
			if strings.Contains(strings.ToLower(ticket.ScopeTitle(s.Name)), f) {
				hit = append(hit, s)
			}
		}
		p.n, p.title, p.empty = len(hit), fmt.Sprintf("Scopes (%d of %d) · /%s · esc - clear", len(hit), len(stats), find), "no scope name contains "+find
		stats = hit
	} else { // every ticket first, then the scopes, the unscoped tickets last; ▶ the view
		mark := "  "
		if !v.Active() {
			mark = sTitle.Render("▶ ")
		}
		// b: the branch gets no default, every ticket (gtix scope --clear)
		p.rows = append(p.rows, row{lead: mark + sBold.Render("All tickets"), title: sDim.Render(fmt.Sprintf("%d tickets, every scope", d.full.Total)),
			act: intent{kind: doAllTickets, bind: true}, scope: allTickets})
	}
	nameW := 0
	// the widest marks, named and not, and rest of the rows: known once every row is made
	wordsW, countsW, maxRest, maxCore := new(int), new(int), 0, 0
	restW, coreW := &maxRest, &maxCore
	for _, s := range stats {
		nameW = max(nameW, lipgloss.Width(ticket.ScopeTitle(s.Name)))
	}
	for _, s := range stats {
		name := s.Name
		key := name
		if key == "" {
			key = ticket.NoScope
		}
		mark := "  "
		if v.Active() && key == v.Scope {
			mark = sTitle.Render("▶ ")
		}
		title := sBold.Render(fmt.Sprintf("%-*s", nameW, ticket.ScopeTitle(name)))
		lead := func(bar int) string {
			return mark + title + " " + progressBar(s.Pct(), bar) + fmt.Sprintf("%4d%%", s.Pct())
		}
		counts, words := statusCounts(s.Counts, false), statusCounts(s.Counts, true)
		*wordsW, *countsW = max(*wordsW, lipgloss.Width(words)), max(*countsW, lipgloss.Width(counts))
		var more []string
		if s.Ready > 0 {
			more = append(more, sTitle.Render(fmt.Sprintf("%d ready", s.Ready)))
		}
		if s.Blocked > 0 {
			more = append(more, sBad.Render(fmt.Sprintf("%d blocked", s.Blocked)))
		}
		if s.BlocksUs > 0 {
			more = append(more, sBad.Render(fmt.Sprintf("blocks us %d", s.BlocksUs)))
		}
		if s.WaitsOnUs > 0 {
			more = append(more, sWarn.Render(fmt.Sprintf("waits on us %d", s.WaitsOnUs)))
		}
		maxCore = max(maxCore, lipgloss.Width(strings.Join(more, " · "))+2) // what the bar never takes the room of
		if bs := d.bound[key]; len(bs) > 0 {                                // the unscoped tickets are bound as "-"; "" is no binding
			b := "⎇ " + bs[0]
			if len(bs) > 1 {
				b += fmt.Sprintf(" +%d", len(bs)-1)
			}
			more = append(more, sDim.Render(b))
		}
		if !s.Last.IsZero() {
			more = append(more, sDim.Render(ticket.Age(d.now.Sub(s.Last))))
		}
		rest := strings.Join(more, sDim.Render(" · "))
		maxRest = max(maxRest, lipgloss.Width(rest))
		if rest != "" {
			rest = sDim.Render("· ") + rest // after the counts
		}
		p.rows = append(p.rows, row{lead: lead(6), suffix: counts, title: rest, metaFirst: true,
			act: pickScopeOf(key), scope: key, // the unscoped tickets bind as "-", not as no scope
			grow: func(w int) (string, string, string) {
				// the room the widest row leaves after the name, the counts and the rest goes to
				// the marks' names and then to the bar, the same on every row so that they line up
				// the rest counts in full for ready, blocked and the dependencies, the branches and
				// the age up to 24 columns: a long branch name is cut rather than every bar kept short
				base := 2 + nameW + 1 + 5 + 1 + 3 + max(*coreW, min(*restW, 24)) // mark, name, bar, %, spaces, rest
				if bar := w - base - *wordsW; bar >= 12 {
					return lead(min(40, bar)), rest, words
				}
				return lead(max(0, min(40, w-base-*countsW))), rest, counts // too narrow: no bar before the rest goes
			}})
	}
	return p, true
}

// boundary lists the dependencies that cross the scope: other scopes' tickets we wait on,
// and other scopes' tickets waiting on ours. Each row opens the other scope's ticket.
func (d *data) boundary(f string) panel {
	a := d.a
	n := len(a.WaitsOn) + len(a.NeededBy)
	p := panel{key: pBoundary, short: "Boundary", n: n, title: fmt.Sprintf("Boundary (%d) · other scopes", n), empty: "no dependencies on other scopes"}
	// edges lists the edges matching the filter under heading, each row opening the ticket
	// in the other scope (other) and naming ours (ours) after arrow.
	edges := func(heading string, es []ticket.Edge, arrow string, other, ours func(ticket.Edge) *ticket.Ticket) {
		var rows []row
		for _, e := range es {
			if match(e.To, f) || match(e.From, f) {
				t := other(e)
				r := d.trow(t, "", d.tag(t)+" "+arrow+sDim.Render(ours(e).ID))
				r.title = sDim.Render(t.Title)
				rows = append(rows, r)
			}
		}
		if len(rows) > 0 {
			p.rows = append(p.rows, row{lead: sDim.Render(fmt.Sprintf("%s (%d):", heading, len(rows)))})
			p.rows = append(p.rows, rows...)
		}
	}
	to := func(e ticket.Edge) *ticket.Ticket { return e.To }
	from := func(e ticket.Edge) *ticket.Ticket { return e.From }
	edges("we wait on", a.WaitsOn, sBad.Render("⟵ "), to, from)
	edges("waiting on us", a.NeededBy, sWarn.Render("⟶ "), from, to)
	if n == 0 {
		p.rows = nil
	}
	return p
}

func (d *data) activityRow(e ticket.Entry) row {
	kind := string(e.Kind)
	switch e.Kind {
	case ticket.KindStatus, ticket.KindReview:
		kind = sWarn.Render(kind)
	case ticket.KindBlocker:
		kind = sBad.Render(kind)
	case ticket.KindDecision, ticket.KindHandoff:
		kind = sReview.Render(kind)
	case ticket.KindCreate:
		kind = sOK.Render(kind)
	}
	msg := render.EntryMsg(e)
	if t := d.a.ByID[e.Ticket]; t != nil && e.Kind != ticket.KindCreate && msg == "" {
		msg = sDim.Render(t.Title)
	}
	return row{id: e.Ticket, lead: sDim.Render(fmt.Sprintf("%4s", ticket.Age(d.now.Sub(e.TS)))) + " " + sBold.Render(e.Ticket),
		suffix: sDim.Render("@"+e.Actor) + " " + kind, title: msg, metaFirst: true}
}

func firstField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return strings.TrimSuffix(f[0], ":")
	}
	return ""
}

// who is "28h @actor ⎇ branch": the age first, as it matters most and the branch is long.
func (d *data) who(t *ticket.Ticket) string {
	var parts []string
	if last, ok := d.last[t.ID]; ok {
		parts = append(parts, sDim.Render(ticket.Age(d.now.Sub(last))))
	}
	if t.Assignee != "" {
		parts = append(parts, sDim.Render("@")+t.Assignee)
	}
	if t.Branch != "" {
		parts = append(parts, sDim.Render("⎇ "+t.Branch))
	}
	return strings.Join(parts, " ")
}

// scopeLabel shows the scope worked in: "◇ feature1 · 42 of 635", "◇ all scopes", or a hint
// when the branch has none.
func (d *data) scopeLabel(short bool) string {
	v := d.a.View
	switch {
	case v.Active():
		name := ticket.ScopeTitle(v.Scope)
		if short {
			return sScope.Faint(false).Bold(true).Render("◇" + name)
		}
		viewing := ""
		if d.how.How == howKept { // the branch checked out has none: the one before's, kept
			viewing = " · kept: branch has no scope (7 b binds it)"
			if d.how.Text == string(coderepo.HowDetached) { // nothing to bind
				viewing = " · kept: detached HEAD"
			}
		}
		if d.how.How == howPicked {
			// an unbound branch shows every ticket; "(unscoped)" would name the tickets without a scope
			viewing = " · viewing, branch: all tickets"
			if d.branchScope != "" {
				viewing = " · viewing, branch ◇" + ticket.ScopeTitle(d.branchScope)
			}
		}
		return sScope.Faint(false).Bold(true).Render("◇ "+name) + sDim.Render(fmt.Sprintf(" · %d of %d%s", d.a.Total, d.full.Total, viewing))
	case v.Scope != "":
		if short {
			return sWarn.Render("◇all")
		}
		return sWarn.Render("◇ all scopes")
	case short:
		return ""
	case d.how.unbound():
		return sDim.Render("◇ no scope · gtix scope <name>")
	}
	return ""
}

// uncommitted says how many changes wait for s to commit them, or that some do.
func (d *data) uncommitted() string {
	switch {
	case d.sync.Pending > 0:
		return sWarn.Render(fmt.Sprintf("✎ %d to commit (s)", d.sync.Pending))
	case d.sync.Dirty:
		return sWarn.Render("✎ uncommitted (s)")
	}
	return ""
}

// header renders the two summary lines.
func (d *data) header(width int, sy synced) string {
	line1 := withClock(d.fullTitle(sy), sDim.Render(d.now.Local().Format("15:04:05")), width)
	return trunc(line1, width) + "\n" + trunc(d.countsLine(width), width)
}

// fullTitle is the header's first line in full: the store, the scope, the sync state.
func (d *data) fullTitle(sy synced) string {
	where := "plain store " + d.at.Root
	if d.at.Git {
		repo := d.at.Repo
		if repo == "" { // GTIX_DIR: the checkout itself
			repo = d.at.Root
		}
		where = filepath.Base(repo)
		if d.branch != "" { // the branch checked out, which decides the scope
			where += " · ⎇ " + d.branch
		}
	}
	return sTitle.Render("gtix") + " " + sDim.Render(where) + "  " + d.scopeLabel(false) + "  " + d.syncState(false, sy) + d.ticketsAt()
}

// ticketsAt names where the tickets are kept, when not the usual gtix branch of this
// repository: the header's last part, the first a narrow screen cuts.
func (d *data) ticketsAt() string {
	if !d.at.Git || d.at.Branch == store.DefaultBranch && d.at.Central == "" {
		return ""
	}
	at := d.at.Branch
	if d.at.Central != "" {
		at += " of " + d.at.Central
	}
	return sDim.Render("  · tickets: " + at)
}

// syncState is how far the store is from its remote, what waits to be committed and the
// last sync's message; compact is the short form of the tabbed layout.
func (d *data) syncState(compact bool, sy synced) string {
	plain, unsynced, sep := "", "never synced", "  "
	if compact {
		plain, unsynced, sep = sDim.Render("plain"), "unsynced", " "
	}
	sync := ""
	switch {
	case !d.at.Git:
		sync = plain
	case !d.sync.Remote:
		sync = sDim.Render("no remote")
	case !d.sync.Tracking:
		sync = sWarn.Render(unsynced)
	default:
		sync = aheadBehind(d.sync.Ahead, d.sync.Behind, compact)
	}
	if !compact && !sy.at.IsZero() {
		sync += sDim.Render(" · synced " + ticket.Age(d.now.Sub(sy.at)) + " ago")
	}
	if u := d.uncommitted(); u != "" {
		sync += sep + u
	}
	if sy.msg != "" {
		sync += " " + sy.msg
	}
	return sync
}

// aheadBehind says how far the store is from its remote: "in sync", or what waits to be pushed
// and pulled ("↑2 to push · ↓1 to pull"; short: "↑2↓1").
func aheadBehind(ahead, behind int, short bool) string {
	if ahead+behind == 0 {
		return sDim.Render("in sync")
	}
	if short {
		return sWarn.Render(fmt.Sprintf("↑%d↓%d", ahead, behind))
	}
	var parts []string
	if ahead > 0 {
		parts = append(parts, fmt.Sprintf("↑%d to push", ahead))
	}
	if behind > 0 {
		parts = append(parts, fmt.Sprintf("↓%d to pull", behind))
	}
	return sWarn.Render(strings.Join(parts, " · "))
}

// countsLine counts the tickets by status, ready and blocked, with the share closed: with
// the names and the widest bar that fit width, down to marks only on a phone.
func (d *data) countsLine(width int) string {
	a := d.a
	closed := a.Counts[ticket.Closed]
	pct := ticket.Percent(closed, a.Total)
	// each status with its count, then ready, blocked and the progress bar: named in full
	// ("◌ open 3  ● in progress 1 ...") or short ("◌ 3 ● 1 ...", a mark drawn wide leaves
	// the digit clear)
	line := func(named bool, bar int) string {
		var parts []string
		for _, st := range ticket.Statuses {
			if named {
				parts = append(parts, fmt.Sprintf("%s %s %d", statusMark(st), st.Label(), a.Counts[st]))
			} else {
				parts = append(parts, fmt.Sprintf("%s %d", statusMark(st), a.Counts[st]))
			}
		}
		if named {
			return strings.Join(parts, "  ") + fmt.Sprintf("   %s ready %d  %s blocked %d   %s %d%%",
				sTitle.Render("▶"), len(a.Ready), sBad.Render("⟵"), len(a.Blocked), progressBar(pct, bar), pct)
		}
		return strings.Join(parts, " ") + fmt.Sprintf(" %s %d %s %d %s %d%%",
			sTitle.Render("▶"), len(a.Ready), sBad.Render("⟵"), len(a.Blocked), progressBar(pct, bar), pct)
	}
	// the bar takes the room left, up to 40 columns
	bar := min(40, width-lipgloss.Width(line(true, 0))-1)
	if bar >= 10 {
		return line(true, bar)
	}
	return line(false, max(6, min(20, width-lipgloss.Width(line(false, 0))-1)))
}

// box renders a panel into exactly w columns and h lines. sel < 0 means no cursor.
func box(p panel, w, h, sel, off int, focused bool) string {
	inner := w - 2
	lines := []string{trunc(sTitle.Render(p.title), inner)}
	body := h - boxChrome
	if len(p.rows) == 0 {
		lines = append(lines, trunc(sDim.Render(p.empty), inner))
	}
	for i := off; i < len(p.rows) && len(lines) <= body; i++ {
		text := p.rows[i].fitted(inner).line()
		if i == sel {
			text = cursorTrunc(text, inner)
		}
		if body > 1 && len(lines) == body && i < len(p.rows)-1 { // last visible line: say how much is hidden (with room for a row too)
			text = sDim.Render(fmt.Sprintf("… +%d more", len(p.rows)-i))
		}
		lines = append(lines, trunc(text, inner))
	}
	for len(lines) < h-2 {
		lines = append(lines, "")
	}
	st := boxStyle
	if focused {
		st = boxFocus
	}
	return st.Width(inner).Render(strings.Join(lines[:h-2], "\n"))
}

// want is the height a panel needs to show every row.
func want(p panel) int { return max(len(p.rows), 1) + boxChrome }

// fits is the height a panel takes while others want room too: Ready at most readyRows rows,
// so a long list of ready work scrolls instead of pushing the others aside.
func fits(p panel) int {
	if p.key == pReady {
		return min(want(p), readyRows+boxChrome)
	}
	return want(p)
}

// readyRows is as many rows as Ready shows while another panel next to it wants room.
const readyRows = 8

// share splits total lines among panels, round-robin, never below minimum and never above
// what a panel wants; Ready first up to readyRows, and up to all its rows only once the others
// have theirs.
func share(ps []panel, total, minimum int) []int {
	hs := make([]int, len(ps))
	left := total
	for i := range ps {
		hs[i] = min(minimum, want(ps[i]))
		left -= hs[i]
	}
	for _, wants := range []func(panel) int{fits, want} {
		for left > 0 {
			gave := false
			for i := range ps {
				if left > 0 && hs[i] < wants(ps[i]) {
					hs[i]++
					left--
					gave = true
				}
			}
			if !gave {
				break
			}
		}
	}
	return hs
}

// layout splits panels into columns for the given width.
type layout struct {
	cols   [][]int // panel indexes per column
	bottom []int   // full-width panels below the columns
}

func makeLayout(ps panelList, width int) layout {
	pick := func(keys ...panelID) []int {
		var out []int
		for _, k := range keys {
			if i := ps.index(k); i >= 0 {
				out = append(out, i)
			}
		}
		return out
	}
	// the digits' order, as on the small board: top down, then left to right
	if width < wideMinW {
		return layout{cols: [][]int{pick(narrowOrder...)}}
	}
	return layout{cols: [][]int{pick(wideCols[0]...), pick(wideCols[1]...)}, bottom: pick(wideBottom...)}
}

// order is the focus order of panels for tab navigation.
func (l layout) order() []int {
	var out []int
	for _, c := range l.cols {
		out = append(out, c...)
	}
	return append(out, l.bottom...)
}

// statusCounts is a scope's tickets by status, each after its mark: "○ 6 ● 0 ◎ 0 ✓ 2", or
// named, "○ 6 open · ● 0 in progress · …". A space follows each mark: fonts that draw it
// wider than its column would cover the digit.
func statusCounts(n map[ticket.Status]int, named bool) string {
	var parts []string
	for _, st := range ticket.Statuses {
		part := fmt.Sprintf("%s %d", statusMark(st), n[st])
		if named {
			part += " " + st.Label()
		}
		parts = append(parts, part)
	}
	if named {
		return strings.Join(parts, " · ")
	}
	return strings.Join(parts, " ")
}
