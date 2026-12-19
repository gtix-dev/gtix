package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"gtix.dev/internal/render"
	"gtix.dev/internal/store"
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
			s, err := open()
			if err != nil {
				return err
			}
			v, info, err := currentView()
			if err != nil {
				return err
			}
			sn, err := (&store.Loader{S: s}).Load()
			if err != nil {
				return err
			}
			full := ticket.Analyze(sn.Tickets, sn.LastActivity(), 72*time.Hour, time.Now())
			a := full.In(v)
			me := store.Actor()

			var work []mine
			for _, t := range full.Active {
				if t.Assignee != me {
					continue
				}
				m := mine{JSON: t.JSON(), Commits: -1}
				log := sn.Logs[t.ID]
				m.LastHandoff = render.LastHandoff(log)
				for i := len(log) - 1; i >= 0; i-- {
					if e := log[i]; e.Kind == ticket.KindStatus && e.To == ticket.InProgress && e.From == ticket.Open {
						if e.Commit != "" {
							m.StartedAt, m.Commits = e.Commit, store.CommitsSince(e.Commit)
						}
						break
					}
				}
				m.HandoffDue = handoffDue(log, me)
				work = append(work, m)
			}
			ready, _ := a.Approvable()
			var review []*ticket.Ticket
			for _, t := range ready {
				if t.Assignee != me {
					review = append(review, t)
				}
			}
			next := a.Ready[:min(3, len(a.Ready))]
			due := 0
			for _, w := range work {
				if w.HandoffDue {
					due++
				}
			}

			if jsonOut {
				if work == nil {
					work = []mine{}
				}
				js := func(ts []*ticket.Ticket) []ticket.JSON {
					out := []ticket.JSON{}
					for _, t := range ts {
						out = append(out, t.JSON())
					}
					return out
				}
				if err := printJSON(struct {
					Actor  string        `json:"actor"`
					Branch string        `json:"branch"`
					Scope  string        `json:"scope"`
					Work   []mine        `json:"in_progress"`
					Review []ticket.JSON `json:"to_review"`
					Next   []ticket.JSON `json:"next"`
					Issues int           `json:"issues"`
				}{me, store.CodeBranch(), info.Name, work, js(review), js(next), len(a.Issues)}); err != nil {
					return err
				}
			} else if !checkHandoff {
				scope := "no scope"
				if info.Name != "" {
					scope = "scope " + info.Name
				}
				fmt.Printf("you are %s on %s (%s)\n", me, store.CodeBranch(), scope)
				fmt.Printf("\nYour work in progress (%d):\n", len(work))
				if len(work) == 0 {
					fmt.Println("  none: take the next ticket with gtix.dev claim <id>")
				}
				for _, w := range work {
					t := full.ByID[w.ID]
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
					fmt.Printf("    %s · gtix.dev show %s\n", joinDot(notes), t.ID)
				}
				fmt.Printf("\nIn review, ready for you to approve (%d):\n", len(review))
				for _, t := range review {
					fmt.Println("  " + render.Line(t))
				}
				fmt.Printf("\nNext (%d ready):\n", len(a.Ready))
				for _, t := range next {
					fmt.Println("  " + render.Line(t))
				}
				if n := len(a.Issues); n > 0 {
					fmt.Printf("\n%d issue(s) to look at: gtix.dev check\n", n)
				}
			}
			if checkHandoff {
				if due == 0 {
					if !jsonOut {
						fmt.Println("no handoff due")
					}
					return nil
				}
				if !jsonOut {
					for _, w := range work {
						if w.HandoffDue {
							fmt.Printf("handoff due: %s %s\n  gtix.dev handoff %s --done ... --remaining ...\n", w.ID, w.Title, w.ID)
						}
					}
				}
				return errFound
			}
			return nil
		},
	}
	c.Flags().BoolVar(&checkHandoff, "check-handoff", false, "exit 1 when a ticket of yours was worked on since its last handoff")
	return c
}

// handoffDue reports whether actor worked on a ticket after its last handoff: any entry of
// theirs but the one that started it.
func handoffDue(log []ticket.Entry, actor string) bool {
	for i := len(log) - 1; i >= 0; i-- {
		e := log[i]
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

func joinDot(xs []string) string {
	out := ""
	for i, x := range xs {
		if i > 0 {
			out += " · "
		}
		out += x
	}
	return out
}
