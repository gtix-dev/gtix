package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rrusinov/rrplan/internal/store"
	"github.com/rrusinov/rrplan/internal/ticket"
)

func scopeCmd() *cobra.Command {
	var clear bool
	c := &cobra.Command{
		Use:   "scope [name]",
		Short: "Show the scope, or bind the current branch to one",
		Long: `A scope is a feature: a name on tickets that a team works in. Bind the feature's base
branch once and every branch created from it inherits the binding:

  git switch -c rr.master.feature1-base
  rrplan scope feature1             bind this branch (the scope exists once tickets use it)
  git switch -c rr.master.feature1-parser
  rrplan ready                      feature1's tickets; the branch joined feature1

The binding lives in this clone's git config (branch.<name>.rrplanScope): it is never
committed, pushed or merged, follows "git branch -m" and goes with "git branch -d".
Teammates bind their own clones to the same name; "rrplan scope" lists the names in use.

In a scope, list, ready, next, blocked, critical-path, query and mon show its tickets only,
new tickets join it (children join their parent's), and dependencies on other scopes are
shown with their scope (◇name). -A/--all shows every ticket, unscoped ones included;
--scope or RRPLAN_SCOPE work in another scope without changing the binding.

  rrplan scope              the scope in effect, and the scopes of the plan
  rrplan scope <name>       bind the current branch
  rrplan scope --clear      bind it to no scope: everything is shown, nothing inherited
  rrplan update <id> --set-scope <name>   move a ticket`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if clear || len(args) == 1 {
				info, err := store.CurrentScope()
				if err != nil {
					return err
				}
				if info.Branch == "" {
					info.Branch, _ = codeBranchName()
				}
				name := ""
				if !clear {
					if name = args[0]; ticket.ValidateScope(name) != nil {
						return ticket.ValidateScope(name)
					}
				}
				if err := store.BindScope(info.Branch, name); err != nil {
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
							if sc.Name == name {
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
				fmt.Printf("%s: scope %s · %s\n", info.Branch, name, used)
				return nil
			}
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
					store.ScopeInfo
					All    bool                `json:"all"`
					Scopes []ticket.ScopeCount `json:"scopes"`
				}{info, v.All, scopes})
			}
			switch {
			case info.Name == "":
				fmt.Printf("no scope (%s): every ticket is shown\n", describe(info))
			default:
				fmt.Printf("scope %s (%s)\n", info.Name, describe(info))
			}
			if len(scopes) > 0 {
				fmt.Println()
			}
			for _, sc := range scopes {
				mark := "  "
				if sc.Name == info.Name && sc.Name != "" {
					mark = "▶ "
				}
				name := sc.Name
				if name == "" {
					name = "(unscoped)"
				}
				fmt.Printf("%s%-24s %4d open %5d total\n", mark, name, sc.Open, sc.Total)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&clear, "clear", false, "bind the current branch to no scope (stops inheritance)")
	return c
}

func describe(info store.ScopeInfo) string {
	switch info.How {
	case "bound":
		return "branch " + info.Branch
	case "inherited":
		return "branch " + info.Branch + ", inherited from " + info.From
	case "none":
		return "branch " + info.Branch + " is bound to no scope"
	case "unbound":
		return "branch " + info.Branch + " is not bound: rrplan scope <name>"
	case "detached":
		return "detached HEAD"
	}
	return info.How
}

func codeBranchName() (string, error) {
	b := store.CodeBranch()
	if b == "" || b == "HEAD" {
		return "", fmt.Errorf("not on a branch")
	}
	return b, nil
}
