// Package cli implements the gtix command line.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/render"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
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
		Use:   "gtix",
		Short: "Git-distributed ticket tracker for humans and AI agents, with a live monitor",
		Long: `gtix keeps tickets as markdown files on a dedicated git branch (gtix), checked out in a
hidden directory, .git/gtix. Every change is a commit; "gtix sync" exchanges them through
origin, so every clone and every branch of the code sees the same tickets. The branch can
also live in a central repository of its own (gtix init --repo), outside the code.

Workflow:  create -> start -> log/handoff -> review -> approve (or reject)
Queries:   ready, next, blocked, critical-path, list, show, query (JSON)
Monitor:   gtix mon            (live TUI)   gtix mon --once   (plain snapshot)

Scopes:    a scope is a feature. "gtix scope feature1" binds the current code branch to
           it; branches created from a bound branch inherit the binding. In a scope, lists,
           queries and the monitor show its tickets only (-A/--all shows every ticket), new
           tickets join it, and dependencies on other scopes stay visible as the boundary.

Environment: GTIX_ACTOR (who acts, default git user.name), GTIX_DIR (plain store
directory instead of the git branch), GTIX_PREFIX (id prefix, default gt),
GTIX_SCOPE (scope, overrides the branch binding).`,
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().BoolVar(&jsonOut, "json", false, "JSON output")
	root.PersistentFlags().StringVar(&scopeFlag, "scope", "", "work in this scope instead of the one bound to the branch (- for unscoped tickets)")
	root.PersistentFlags().BoolVarP(&allScopes, "all", "A", false, "show every ticket: all scopes and unscoped ones")
	root.AddCommand(initCmd(), syncCmd(), statusCmd(), importCmd(), exportCmd(), monCmd(), mcpCmd(), scopeCmd(), agentsCmd())
	root.AddCommand(createCmd(), updateCmd(), editCmd(), renameCmd(), deleteCmd(), restoreCmd(), depCmd(), idsCmd())
	root.AddCommand(workflowCmds()...)
	root.AddCommand(deferCmds()...)
	root.AddCommand(showCmd(), listCmd(), readyCmd(), nextCmd(), blockedCmd(), criticalCmd(), queryCmd())
	root.AddCommand(checkCmd(), linkCmd(), approvableCmd(), searchCmd(), contextCmd())
	root.AddCommand(upgradeCmd(), upgradeCheckCmd())
	return root
}

// Main runs the CLI and returns the process exit code.
func Main() int {
	cmd, err := Root().ExecuteC()
	code := 0
	if err != nil {
		code = 1
		if !errors.Is(err, errFound) {
			fmt.Fprintln(os.Stderr, "gtix:", err)
		}
	}
	if newer := afterCommand(cmd); newer != "" { // the update check: last, after the output
		fmt.Fprintln(os.Stderr, notice(newer))
	}
	return code
}

func open() (*store.Store, error) { return store.Open() }

func now() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }

// atHead records the checked-out commit in an entry.
func atHead(e ticket.Entry) ticket.Entry {
	e.Commit, e.Dirty = coderepo.HeadCommit()
	return e
}

// commitMsg is the message of the commit a change makes: "gtix: close gt-1 by alice".
func commitMsg(verb, what string) string {
	return fmt.Sprintf("gtix: %s %s by %s", verb, what, coderepo.Actor())
}

func entry(id string, kind ticket.Kind, msg string) ticket.Entry {
	return ticket.Entry{TS: now(), Ticket: id, Actor: coderepo.Actor(), Branch: coderepo.Branch(), Kind: kind, Msg: msg}
}

// change loads a ticket, applies fn, and saves it with the given log entries in one commit.
// fn returns the log entries to append.
func change(s *store.Store, partial, verb string, fn func(t *ticket.Ticket) ([]ticket.Entry, error)) (*ticket.Ticket, error) {
	ts, err := changeMany(s, []string{partial}, verb, fn)
	if err != nil {
		return nil, err
	}
	return ts[0], nil
}

// changeMany is change for several tickets in one commit: fn is applied to all of them
// first, and nothing is written unless it succeeds for every one.
func changeMany(s *store.Store, partials []string, verb string, fn func(t *ticket.Ticket) ([]ticket.Entry, error)) ([]*ticket.Ticket, error) {
	var ts []*ticket.Ticket
	err := s.MutateAs(func() (string, error) {
		var ids []string // under the lock: another gtix may be renaming tickets
		for _, p := range partials {
			id, err := s.Resolve(p)
			if err != nil {
				return "", err
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		what := ids[0]
		if len(ids) > 1 {
			what = fmt.Sprintf("%d tickets", len(ids))
		}
		var entries []ticket.Entry
		for _, id := range ids {
			t, err := s.Get(id)
			if err != nil {
				return "", err
			}
			es, err := fn(t)
			if err != nil {
				if len(ids) > 1 {
					err = fmt.Errorf("%s: %w (nothing was changed)", id, err)
				}
				return "", err
			}
			t.Updated = now()
			ts, entries = append(ts, t), append(entries, es...)
		}
		for _, t := range ts {
			if err := s.Put(t); err != nil {
				return "", err
			}
		}
		for _, e := range entries {
			if err := s.Append(e); err != nil {
				return "", err
			}
		}
		return commitMsg(verb, what), nil
	})
	return ts, err
}

// resolveScope says which scope is in effect and why: --scope, else the branch's
// (coderepo.CurrentScope, which binds a branch that inherits one).
func resolveScope() (coderepo.ScopeInfo, error) {
	if scopeFlag != "" {
		return coderepo.ScopeInfo{Name: scopeFlag, How: coderepo.HowFlag}, nil
	}
	return coderepo.CurrentScope()
}

// currentView is the scope the command works in: --scope, else GTIX_SCOPE or the branch
// binding (inheriting it from the parent branch, which is reported once); -A shows all.
func currentView() (ticket.View, coderepo.ScopeInfo, error) {
	info, err := resolveScope()
	if err != nil {
		return ticket.View{}, info, err
	}
	if scopeFlag == "" {
		if info.How == coderepo.HowInherited {
			fmt.Fprintf(os.Stderr, "gtix: branch %s joins scope %s (inherited from %s)\n", info.Branch, info.Name, info.From)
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
	sn, err := load(s)
	if err != nil {
		return nil, nil, err
	}
	return sn, ticket.Analyze(sn.Tickets, sn.LastActivity(), 0, time.Now()), nil
}

// load reads the store, warning on stderr about the files it could not read.
func load(s *store.Store) (*store.Snapshot, error) {
	sn, err := (&store.Loader{S: s}).Load()
	if err != nil {
		return nil, err
	}
	for _, e := range sn.Errors {
		fmt.Fprintln(os.Stderr, "gtix: warning:", e)
	}
	return sn, nil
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
		for p := range strings.SplitSeq(v, ",") {
			if p = strings.TrimSpace(p); p != "" && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// validateLabels checks labels given to a ticket (removing one is never refused, so that a
// label made before the check can go).
func validateLabels(ls []string) error {
	for _, l := range ls {
		if err := ticket.ValidateLabel(l); err != nil {
			return err
		}
	}
	return nil
}
