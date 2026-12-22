package cli

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// errFound makes the command exit with 1 without an error message: it found something.
var errFound = errors.New("found issues")

func checkCmd() *cobra.Command {
	var stale time.Duration
	c := &cobra.Command{
		Use:   "check",
		Short: "Issues to fix: tickets left under closed parents, priority inversions, stale work, broken references, damaged files",
		Long: `Lists what wants fixing in the tickets of the scope (-A: all), each with the tickets it is
about and commands that would fix it (alternatives: one is enough; <...> is to be filled in).
Exits with 1 when it found something, 0 when not.

Kinds: closed-parent (unfinished work directly under a closed epic or parent: re-parent or close
it, or reopen the parent),
priority-inversion (work waits on lower-priority work), waits-on-later (wanted work waits on
work put off), stale (in progress without activity), missing-dep, missing-parent, cycle,
store (a file of the store that could not be read).

"safe" issues can be fixed without asking (references to tickets that do not exist). The
others are decisions: an agent proposes the fix to the owner of the work rather than
closing, re-prioritizing or re-parenting on its own.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			v, _, err := currentView()
			if err != nil {
				return err
			}
			sn, err := (&store.Loader{S: s}).Load()
			if err != nil {
				return err
			}
			issues := ticket.Analyze(sn.Tickets, sn.LastActivity(), stale, time.Now()).In(v).Issues
			for _, e := range sn.Errors {
				issues = append(issues, ticket.Issue{Kind: "store", Tickets: []string{}, Message: e,
					Fixes: []string{"look at the file in " + s.Root + "/tickets: repair it, or remove it with git rm there and commit"}})
			}
			if jsonOut {
				if issues == nil {
					issues = []ticket.Issue{}
				}
				if err := printJSON(issues); err != nil {
					return err
				}
			} else {
				printIssues(issues)
			}
			if len(issues) > 0 {
				return errFound
			}
			return nil
		},
	}
	c.Flags().DurationVar(&stale, "stale", ticket.DefaultStale, "report in-progress tickets idle for longer")
	return c
}

func printIssues(issues []ticket.Issue) {
	if len(issues) == 0 {
		fmt.Println("no issues")
		return
	}
	safe := 0
	for _, is := range issues {
		if is.Safe {
			safe++
		}
	}
	fmt.Printf("%d issue(s), %d safe to fix without asking\n", len(issues), safe)
	for _, is := range issues {
		tag := is.Kind
		if is.Safe {
			tag += ", safe"
		}
		fmt.Printf("\n[%s] %s\n", tag, is.Message)
		if is.Kind == ticket.IssueClosedParent {
			fmt.Println("  directly under it:", strings.Join(is.Tickets[1:], " "))
			fmt.Println("  reopen it, or close or re-parent each of them (<ticket>)")
		}
		for i, f := range is.Fixes {
			if i == 0 && len(is.Fixes) > 1 {
				fmt.Println("  fix with one of:")
			} else if i == 0 {
				fmt.Println("  fix:")
			}
			fmt.Println("    " + f)
		}
	}
}
