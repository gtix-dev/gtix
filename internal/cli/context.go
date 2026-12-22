package cli

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/render"
	"gtix.dev/internal/ticket"
)

// mine is a ticket in progress of the actor, with what a new session needs to resume it.
type mine struct {
	ticket.JSON
	StartedAt   string        `json:"started_commit"`
	Commits     int           `json:"commits_since_start"` // -1: not on this branch
	LastHandoff *ticket.Entry `json:"last_handoff"`
	HandoffDue  bool          `json:"handoff_due"` // worked on since the last handoff
}

func contextCmd() *cobra.Command {
	var checkHandoff bool
	c := &cobra.Command{
		Use:   "context",
		Short: "Where you are, for the start of a session: your work in progress, what awaits your review, what is next",
		Long: `Prints what a new session (or agent) needs first: who you act as, the branch and scope, your
work in progress with its last handoff and the commits since you started it, the tickets in
review you can approve, the next ready tickets, and how many issues check reports.

--check-handoff exits with 1 when a ticket of yours was worked on since its last handoff:
run it before ending a session, and write the handoff it asks for.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			sc, err := gatherContext()
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				if err := printJSON(sc); err != nil {
					return err
				}
			case !checkHandoff:
				sc.print()
			}
			if checkHandoff {
				return sc.checkHandoff()
			}
			return nil
		},
	}
	c.Flags().BoolVar(&checkHandoff, "check-handoff", false, "exit 1 when a ticket of yours was worked on since its last handoff")
	return c
}

// sessionContext is what gtix context reports; the JSON is what --json prints.
type sessionContext struct {
	Actor  string        `json:"actor"`
	Branch string        `json:"branch"`
	Scope  string        `json:"scope"`
	Work   []mine        `json:"in_progress"`
	Review []ticket.JSON `json:"to_review"`
	Next   []ticket.JSON `json:"next"`
	Issues int           `json:"issues"`

	byID         map[string]*ticket.Ticket
	review, next []*ticket.Ticket
	ready        int // ready tickets in the scope, of which next are the first
}

func gatherContext() (*sessionContext, error) {
	s, err := open()
	if err != nil {
		return nil, err
	}
	v, info, err := currentView()
	if err != nil {
		return nil, err
	}
	sn, err := load(s)
	if err != nil {
		return nil, err
	}
	// the stale window of check, whose issues this counts
	full := ticket.Analyze(sn.Tickets, sn.LastActivity(), ticket.DefaultStale, time.Now())
	a := full.In(v)
	me := coderepo.Actor()
	sc := &sessionContext{Actor: me, Branch: coderepo.Branch(), Scope: info.Name, Work: []mine{},
		Issues: len(a.Issues) + len(sn.Errors), byID: full.ByID, ready: len(a.Ready)}
	for _, t := range full.Active {
		if t.Assignee != me {
			continue
		}
		m := mine{JSON: t.JSON(), Commits: -1}
		log := sn.Logs[t.ID]
		m.LastHandoff = ticket.LastHandoff(log)
		if e := ticket.Started(log); e != nil && e.Commit != "" {
			m.StartedAt, m.Commits = e.Commit, coderepo.CommitsSince(e.Commit)
		}
		m.HandoffDue = handoffDue(log, me)
		sc.Work = append(sc.Work, m)
	}
	approvable, _ := a.Approvable()
	for _, t := range approvable {
		if t.Assignee != me {
			sc.review = append(sc.review, t)
		}
	}
	sc.next = a.Ready[:min(3, len(a.Ready))]
	sc.Review, sc.Next = jsonOf(sc.review), jsonOf(sc.next)
	return sc, nil
}

// jsonOf is ts as JSON, an empty list for none.
func jsonOf(ts []*ticket.Ticket) []ticket.JSON {
	out := []ticket.JSON{}
	for _, t := range ts {
		out = append(out, t.JSON())
	}
	return out
}

func (sc *sessionContext) print() {
	scope := "no scope"
	if sc.Scope != "" {
		scope = "scope " + sc.Scope
	}
	fmt.Printf("you are %s on %s (%s)\n", sc.Actor, sc.Branch, scope)
	fmt.Printf("\nYour work in progress (%d):\n", len(sc.Work))
	if len(sc.Work) == 0 {
		fmt.Println("  none: take the next ticket with gtix claim <id>")
	}
	for _, w := range sc.Work {
		t := sc.byID[w.ID]
		fmt.Println("  " + render.Line(t))
		var notes []string
		if w.StartedAt != "" {
			n := w.StartedAt[:12]
			if w.Commits >= 0 {
				n += fmt.Sprintf(", %d commit(s) since", w.Commits)
			}
			notes = append(notes, "started at "+n)
		}
		if h := w.LastHandoff; h != nil {
			notes = append(notes, fmt.Sprintf("last handoff %s ago (%d remaining)", ticket.Age(time.Since(h.TS)), len(h.Handoff.Remaining)))
		} else {
			notes = append(notes, "no handoff yet")
		}
		if w.HandoffDue {
			notes = append(notes, "handoff due")
		}
		fmt.Printf("    %s · gtix show %s\n", strings.Join(notes, " · "), t.ID)
	}
	fmt.Printf("\nIn review, ready for you to approve (%d):\n", len(sc.review))
	for _, t := range sc.review {
		fmt.Println("  " + render.Line(t))
	}
	fmt.Printf("\nNext (%d ready):\n", sc.ready)
	for _, t := range sc.next {
		fmt.Println("  " + render.Line(t))
	}
	if sc.Issues > 0 {
		fmt.Printf("\n%d issue(s) to look at: gtix check\n", sc.Issues)
	}
}

// checkHandoff is --check-handoff: errFound when a ticket of mine needs a handoff, after
// saying which (not with --json, which has handoff_due).
func (sc *sessionContext) checkHandoff() error {
	due := 0
	for _, w := range sc.Work {
		if w.HandoffDue {
			due++
			if !jsonOut {
				fmt.Printf("handoff due: %s %s\n  gtix handoff %s --done ... --remaining ...\n", w.ID, w.Title, w.ID)
			}
		}
	}
	if due == 0 {
		if !jsonOut {
			fmt.Println("no handoff due")
		}
		return nil
	}
	return errFound
}

// handoffDue reports whether actor worked on a ticket after its last handoff: any entry of
// theirs but the one that started it.
func handoffDue(log []ticket.Entry, actor string) bool {
	for _, e := range slices.Backward(log) {
		switch {
		case e.Kind == ticket.KindHandoff:
			return false
		case e.Actor != actor:
		case e.Kind == ticket.KindStatus && e.To == ticket.InProgress:
			return false // nothing done since it was started
		default:
			return true
		}
	}
	return false
}
