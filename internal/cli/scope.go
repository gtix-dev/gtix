package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/ticket"
)

func scopeCmd() *cobra.Command {
	var clear bool
	c := &cobra.Command{
		Use:   "scope [name]",
		Short: "Show the scope, or bind the current branch to one",
		Long: `A scope is a feature: a name on tickets that a team works in. Bind the feature's base
branch once and every branch created from it inherits the binding:

  git switch -c rr.master.feature1-base
  gtix scope feature1             bind this branch (the scope exists once tickets use it)
  git switch -c rr.master.feature1-parser
  gtix ready                      feature1's tickets; the branch joined feature1

The binding lives in this clone's git config (branch.<name>.gtixScope): it is never
committed, pushed or merged, follows "git branch -m" and goes with "git branch -d".
Teammates bind their own clones to the same name; "gtix scope" lists the names in use.

In a scope, list, ready, next, blocked, critical-path, query and mon show its tickets only,
new tickets join it (children join their parent's), and dependencies on other scopes are
shown with their scope (◇name). -A/--all shows every ticket, unscoped ones included;
--scope or GTIX_SCOPE work in another scope without changing the binding.

  gtix scope              the scope in effect, and the scopes of the plan
  gtix scope <name>       bind the current branch
  gtix scope -            bind it to the unscoped tickets
  gtix scope --clear      bind it to no scope: everything is shown, nothing inherited
  gtix update <id> --set-scope <name>   move a ticket`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			switch {
			case clear:
				return bindScope("")
			case len(args) == 1:
				if args[0] == ticket.NoScope { // the unscoped tickets
					return bindScope(args[0])
				}
				if err := ticket.ValidateScope(args[0]); err != nil {
					return err
				}
				return bindScope(args[0])
			}
			return showScope()
		},
	}
	c.Flags().BoolVar(&clear, "clear", false, "bind the current branch to no scope (stops inheritance)")
	return c
}

// bindScope binds the current branch to the scope name, "" for none, and says what it holds.
func bindScope(name string) error {
	info, err := coderepo.CurrentScope()
	if err != nil {
		return err
	}
	if info.Branch == "" {
		if b := coderepo.Branch(); b != "HEAD" {
			info.Branch = b
		}
	}
	if err := coderepo.BindScope(info.Branch, name); err != nil {
		return err
	}
	if name == "" {
		fmt.Printf("%s: no scope, every ticket is shown\n", info.Branch)
		return nil
	}
	used := ""
	if s, err := open(); err == nil {
		if sn, _, err := loadAll(s); err == nil {
			used = "new scope: no tickets use it yet"
			var names []string
			for _, sc := range ticket.Scopes(sn.Tickets) {
				if sameScope(sc.Name, name) {
					used = fmt.Sprintf("%d open of %d tickets", sc.Open, sc.Total)
				}
				if sc.Name != "" {
					names = append(names, sc.Name)
				}
			}
			if strings.HasPrefix(used, "new") && len(names) > 0 {
				used += " (in use: " + strings.Join(names, ", ") + ")"
			}
		}
	}
	fmt.Printf("%s: scope %s · %s\n", info.Branch, ticket.ScopeTitle(name), used)
	return nil
}

// sameScope says a plan's scope name (where "" holds the unscoped tickets) is the scope name
// of a binding or a view (where they are "-").
func sameScope(plan, name string) bool {
	return plan == name || plan == "" && name == ticket.NoScope
}

// showScope says which scope is in effect and lists the scopes of the plan.
func showScope() error {
	v, info, err := currentView()
	if err != nil {
		return err
	}
	var scopes []ticket.ScopeCount
	if s, err := open(); err == nil {
		if sn, _, err := loadAll(s); err == nil {
			scopes = ticket.Scopes(sn.Tickets)
		}
	}
	if jsonOut {
		if scopes == nil {
			scopes = []ticket.ScopeCount{}
		}
		return printJSON(struct {
			coderepo.ScopeInfo
			All    bool                `json:"all"`
			Scopes []ticket.ScopeCount `json:"scopes"`
		}{info, v.All, scopes})
	}
	switch {
	case info.Name == "":
		fmt.Printf("no scope (%s): every ticket is shown\n", describe(info))
	default:
		fmt.Printf("scope %s (%s)\n", ticket.ScopeTitle(info.Name), describe(info))
	}
	if len(scopes) > 0 {
		fmt.Println()
	}
	for _, sc := range scopes {
		mark := "  "
		if info.Name != "" && sameScope(sc.Name, info.Name) {
			mark = "▶ "
		}
		name := sc.Name
		if name == "" {
			name = "(unscoped)"
		}
		fmt.Printf("%s%-24s %4d open %5d total\n", mark, name, sc.Open, sc.Total)
	}
	return nil
}

func describe(info coderepo.ScopeInfo) string {
	switch info.How {
	case coderepo.HowBound:
		return "branch " + info.Branch
	case coderepo.HowInherited:
		return "branch " + info.Branch + ", inherited from " + info.From
	case coderepo.HowNone:
		return "branch " + info.Branch + " is bound to no scope"
	case coderepo.HowUnbound:
		return "branch " + info.Branch + " is not bound: gtix scope <name>"
	case coderepo.HowDetached:
		return "detached HEAD"
	}
	return info.How
}
