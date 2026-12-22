package cli

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/render"
	"gtix.dev/internal/ticket"
)

func showCmd() *cobra.Command {
	var o render.DetailOpts
	c := &cobra.Command{
		Use:   "show <id>",
		Short: "Show a ticket with its dependencies, children and log",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			id, err := s.Resolve(args[0])
			if err != nil {
				if to := s.RenamedTo(args[0]); len(to) > 0 {
					return fmt.Errorf("ticket %s was renamed to %s", args[0], strings.Join(to, ", "))
				}
				if gone, rerr := s.ResolveDeleted(args[0]); rerr == nil {
					d, _ := s.Deleted(gone)
					return deletedError(gone, d)
				}
				return err
			}
			sn, a, err := loadView(s)
			if err != nil {
				return err
			}
			t := a.ByID[id]
			if t == nil { // the file exists but does not parse
				_, err := s.Get(id)
				return err
			}
			log := sn.Logs[id]
			if jsonOut {
				if log == nil {
					log = []ticket.Entry{}
				}
				return printJSON(struct {
					ticket.JSON
					Log []ticket.Entry `json:"log"`
				}{t.JSON(), log})
			}
			if w, _, err := term.GetSize(os.Stdout.Fd()); err == nil {
				o.Width = w
			}
			o.Since = coderepo.CommitsSince
			fmt.Print(render.Detail(t, a, log, o))
			return nil
		},
	}
	c.Flags().IntVarP(&o.LogN, "log", "n", 10, "newest log entries to show (0 = all)")
	c.Flags().BoolVar(&o.Full, "full", false, "show long log entries whole")
	return c
}

func listCmd() *cobra.Command {
	var statuses, labels []string
	var typ, parent string
	var closed bool
	c := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the tickets of the scope (default: not closed), by priority",
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			sn, a, err := loadView(s)
			if err != nil {
				return err
			}
			if parent != "" {
				if parent, err = s.Resolve(parent); err != nil {
					return err
				}
			}
			want := map[ticket.Status]bool{}
			for _, st := range splitList(statuses) {
				p, err := ticket.ParseStatus(st)
				if err != nil {
					return err
				}
				want[p] = true
			}
			var out []*ticket.Ticket
			for _, t := range sn.Tickets {
				switch {
				case !a.View.Shows(t):
				case len(want) > 0 && !want[t.Status]:
				case len(want) == 0 && !closed && t.Status == ticket.Closed:
				case typ != "" && t.Type != ticket.Type(typ):
				case parent != "" && t.Parent != parent:
				case slices.ContainsFunc(splitList(labels), func(l string) bool { return !t.HasLabel(l) }):
				default:
					out = append(out, t)
				}
			}
			sortList(out)
			if err := printList(out, a.View); err != nil || jsonOut {
				return err
			}
			if a.View.Scope == "" && !a.View.All && len(out) > scopeHintAt {
				scopeHint(sn.Tickets, len(out))
			}
			return nil
		},
	}
	c.Flags().StringSliceVarP(&statuses, "status", "s", nil, "only these statuses")
	c.Flags().StringSliceVarP(&labels, "label", "l", nil, "only tickets with all these labels")
	c.Flags().StringVarP(&typ, "type", "t", "", "only this type")
	c.Flags().StringVar(&parent, "parent", "", "only children of this ticket")
	c.Flags().BoolVarP(&closed, "closed", "c", false, "include closed tickets")
	return c
}

func analysisCmd(use, short string, run func(a *ticket.Analysis) error) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			_, a, err := loadView(s)
			if err != nil {
				return err
			}
			return run(a)
		},
	}
}

func readyCmd() *cobra.Command {
	return analysisCmd("ready", "Open tickets whose dependencies are all closed, best first", func(a *ticket.Analysis) error {
		return printList(a.Ready, a.View)
	})
}

func nextCmd() *cobra.Command {
	return analysisCmd("next", "The single best ticket to start: highest priority, then most unblocked", func(a *ticket.Analysis) error {
		n := a.Next()
		if n == nil {
			if jsonOut {
				return printJSON(nil)
			}
			fmt.Println("nothing ready")
			return nil
		}
		if jsonOut {
			return printJSON(n)
		}
		fmt.Println(render.Line(n) + render.ScopeTag(n, a.View))
		if from := a.InheritedFrom[n.ID]; from != "" {
			fmt.Printf("  ranked as P%d: %s waits on it\n", a.Effective[n.ID], from)
		}
		if a.Strays[n.ID] {
			fmt.Println("  nothing else is ready, and a ticket above it (epic or parent) is closed: check that it is still wanted")
		} else if a.Later[n.ID] {
			fmt.Println("  nothing else is ready; it is labelled for later")
		}
		if u := a.Unblocks[n.ID]; u > 0 {
			fmt.Printf("  finishing it unblocks %d ticket(s)\n", u)
		}
		return nil
	})
}

// scopeHintAt is how long a list without a scope gets before list suggests binding one.
const scopeHintAt = 50

// scopeHint suggests binding the branch to a scope, naming the scopes there are, or how to
// start one.
func scopeHint(ts []*ticket.Ticket, n int) {
	var names []string
	for _, sc := range ticket.Scopes(ts) {
		if sc.Name != "" && sc.Open > 0 {
			names = append(names, fmt.Sprintf("%s (%d open)", sc.Name, sc.Open))
		}
	}
	msg := fmt.Sprintf("gtix: %d tickets shown: no scope is bound to this branch. ", n)
	if len(names) > 0 {
		msg += "Bind one with `gtix scope <name>`; there are " + strings.Join(names, ", ")
	} else {
		msg += "To see one feature only, give its tickets a scope (`gtix update --set-scope <name> <id>...`) and bind the branch (`gtix scope <name>`)"
	}
	fmt.Fprintln(os.Stderr, msg)
}

func approvableCmd() *cobra.Command {
	short := "Tickets in review that can be approved now: every ticket below them is closed; deepest first"
	return analysisCmd("approvable", short, func(a *ticket.Analysis) error {
		ready, waiting := a.Approvable()
		if err := printList(ready, a.View); err != nil || jsonOut {
			return err
		}
		if len(ready) == 0 {
			fmt.Println("nothing to approve")
		}
		if len(waiting) > 0 {
			fmt.Printf("(%d more in review wait for unfinished tickets below them)\n", len(waiting))
		}
		return nil
	})
}

func blockedCmd() *cobra.Command {
	return analysisCmd("blocked", "Tickets waiting on unresolved dependencies", func(a *ticket.Analysis) error {
		if jsonOut {
			type row struct {
				ticket.JSON
				BlockedBy []string `json:"blocked_by"`
			}
			out := []row{}
			for _, b := range a.Blocked {
				r := row{JSON: b.T.JSON()}
				for _, d := range b.By {
					r.BlockedBy = append(r.BlockedBy, d.ID)
				}
				out = append(out, r)
			}
			return printJSON(out)
		}
		for _, b := range a.Blocked {
			fmt.Println(render.Line(b.T) + render.ScopeTag(b.T, a.View))
			for _, d := range b.By {
				fmt.Printf("    waits on %s [%s] %s%s\n", d.ID, d.Status, d.Title, render.ScopeTag(d, a.View))
			}
		}
		if a.View.Active() && len(a.NeededBy) > 0 {
			fmt.Printf("\nwaiting on scope %s:\n", ticket.ScopeTitle(a.View.Scope))
			for _, e := range a.NeededBy {
				fmt.Printf("  %s%s waits on %s\n", render.Line(e.From), render.ScopeTag(e.From, a.View), e.To.ID)
			}
		}
		return nil
	})
}

func criticalCmd() *cobra.Command {
	return analysisCmd("critical-path", "Longest chain of unresolved dependencies, first step first", func(a *ticket.Analysis) error {
		if jsonOut {
			if a.Critical == nil {
				return printJSON([]*ticket.Ticket{})
			}
			return printJSON(a.Critical)
		}
		if len(a.Critical) == 0 {
			fmt.Println("no dependency chains among unresolved tickets")
			return nil
		}
		for i, t := range a.Critical {
			note := ""
			switch {
			case a.Later[t.ID]:
				note = "  (put off, but wanted work waits on it)"
			case a.Strays[t.ID]:
				note = "  (its epic is closed)"
			}
			fmt.Printf("%2d. %s%s%s\n", i+1, render.Line(t), render.ScopeTag(t, a.View), note)
		}
		var top []string
		for _, id := range ticket.Bottlenecks(a, 5) {
			top = append(top, fmt.Sprintf("%s (%d)", id, a.Unblocks[id]))
		}
		if len(top) > 0 {
			fmt.Println("most unblocking:", strings.Join(top, ", "))
		}
		return nil
	})
}

func queryCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "query",
		Short: "Dump the tickets of the scope as JSON (pipe to jq; -A for all)",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			sn, a, err := loadView(s)
			if err != nil {
				return err
			}
			out := []*ticket.Ticket{}
			for _, t := range sn.Tickets {
				if a.View.Shows(t) {
					out = append(out, t)
				}
			}
			return printJSON(out)
		},
	}
}

// sortList orders list's tickets: by priority, then the oldest first, then by id, so that
// equal ones come in the same order every run, whatever order they were read in.
func sortList(ts []*ticket.Ticket) { slices.SortFunc(ts, ticket.ByPriority) }
