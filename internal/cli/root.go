// Package cli implements the rrplan command line.
package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/rrusinov/rrplan/internal/render"
	"github.com/rrusinov/rrplan/internal/store"
	"github.com/rrusinov/rrplan/internal/ticket"
)

// Version is set at build time.
var Version = "dev"

var (
	jsonOut   bool
	scopeFlag string // --scope: work in this scope instead of the branch's
	allScopes bool   // -A/--all: every ticket, scoped or not
)

// Root builds the command tree.
func Root() *cobra.Command {
	root := &cobra.Command{
		Use:   "rrplan",
		Short: "Git-distributed ticket tracker for humans and AI agents, with a live monitor",
		Long: `rrplan keeps tickets as markdown files on a dedicated git branch (rrplan), checked out
in a hidden worktree under .git/rrplan. Every change is a commit; "rrplan sync" exchanges
them through origin, so every clone and every branch of the code sees the same tickets.

Workflow:  create -> start -> log/handoff -> review -> approve (or reject)
Queries:   ready, next, blocked, critical-path, list, show, query (JSON)
Monitor:   rrplan mon          (live TUI)   rrplan mon --once   (plain snapshot)

Scopes:    a scope is a feature. "rrplan scope feature1" binds the current code branch to
           it; branches created from a bound branch inherit the binding. In a scope, lists,
           queries and the monitor show its tickets only (-A/--all shows every ticket), new
           tickets join it, and dependencies on other scopes stay visible as the boundary.

Environment: RRPLAN_ACTOR (who acts, default git user.name), RRPLAN_DIR (plain store
directory instead of the git branch), RRPLAN_PREFIX (id prefix, default rp),
RRPLAN_SCOPE (scope, overrides the branch binding).`,
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().BoolVar(&jsonOut, "json", false, "JSON output")
	root.PersistentFlags().StringVar(&scopeFlag, "scope", "", "work in this scope instead of the one bound to the branch (- for unscoped tickets)")
	root.PersistentFlags().BoolVarP(&allScopes, "all", "A", false, "show every ticket: all scopes and unscoped ones")
	root.AddCommand(initCmd(), syncCmd(), importCmd(), monCmd(), scopeCmd())
	root.AddCommand(createCmd(), updateCmd(), editCmd(), depCmd())
	root.AddCommand(workflowCmds()...)
	root.AddCommand(showCmd(), listCmd(), readyCmd(), nextCmd(), blockedCmd(), criticalCmd(), queryCmd())
	return root
}

// Main runs the CLI and returns the process exit code.
func Main() int {
	if err := Root().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "rrplan:", err)
		return 1
	}
	return 0
}

func open() (*store.Store, error) { return store.Open() }

func now() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }

func entry(id, kind, msg string) ticket.Entry {
	return ticket.Entry{TS: now(), Ticket: id, Actor: store.Actor(), Branch: store.CodeBranch(), Kind: kind, Msg: msg}
}

// change loads a ticket, applies fn, and saves it with the given log entries in one commit.
// fn returns the log entries to append.
func change(s *store.Store, partial, verb string, fn func(t *ticket.Ticket) ([]ticket.Entry, error)) (*ticket.Ticket, error) {
	id, err := s.Resolve(partial)
	if err != nil {
		return nil, err
	}
	var t *ticket.Ticket
	err = s.Mutate(fmt.Sprintf("rrplan: %s %s by %s", verb, id, store.Actor()), func() error {
		if t, err = s.Get(id); err != nil {
			return err
		}
		entries, err := fn(t)
		if err != nil {
			return err
		}
		t.Updated = now()
		if err := s.Put(t); err != nil {
			return err
		}
		for _, e := range entries {
			if err := s.Append(e); err != nil {
				return err
			}
		}
		return nil
	})
	return t, err
}

// currentView is the scope the command works in: --scope, else RRPLAN_SCOPE or the branch
// binding (inheriting it from the parent branch, which is reported once); -A shows all.
func currentView() (ticket.View, store.ScopeInfo, error) {
	info := store.ScopeInfo{Name: scopeFlag, How: "--scope"}
	if scopeFlag == "" {
		var err error
		if info, err = store.CurrentScope(); err != nil {
			return ticket.View{}, info, err
		}
		if info.How == "inherited" {
			fmt.Fprintf(os.Stderr, "rrplan: branch %s joins scope %s (inherited from %s)\n", info.Branch, info.Name, info.From)
		}
	} else if err := ticket.ValidateScope(scopeFlag); err != nil && scopeFlag != ticket.NoScope {
		return ticket.View{}, info, err
	}
	return ticket.View{Scope: info.Name, All: allScopes}, info, nil
}

// loadView loads every ticket and the analysis restricted to the current view.
func loadView(s *store.Store) (*store.Snapshot, *ticket.Analysis, error) {
	v, _, err := currentView()
	if err != nil {
		return nil, nil, err
	}
	sn, a, err := loadAll(s)
	if err != nil {
		return nil, nil, err
	}
	return sn, a.In(v), nil
}

func loadAll(s *store.Store) (*store.Snapshot, *ticket.Analysis, error) {
	sn, err := (&store.Loader{S: s}).Load()
	if err != nil {
		return nil, nil, err
	}
	for _, e := range sn.Errors {
		fmt.Fprintln(os.Stderr, "rrplan: warning:", e)
	}
	return sn, ticket.Analyze(sn.Tickets, sn.LastActivity(), 0, time.Now()), nil
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func printList(ts []*ticket.Ticket, v ticket.View) error {
	if jsonOut {
		if ts == nil {
			ts = []*ticket.Ticket{}
		}
		return printJSON(ts)
	}
	for _, t := range ts {
		fmt.Println(render.Line(t) + render.ScopeTag(t, v))
	}
	return nil
}

func splitList(vals []string) []string {
	var out []string
	for _, v := range vals {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}
