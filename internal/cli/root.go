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

var jsonOut bool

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

Environment: RRPLAN_ACTOR (who acts, default git user.name), RRPLAN_DIR (plain store
directory instead of the git branch), RRPLAN_PREFIX (id prefix, default rp).`,
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().BoolVar(&jsonOut, "json", false, "JSON output")
	root.AddCommand(initCmd(), syncCmd(), importCmd(), monCmd())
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

func printList(ts []*ticket.Ticket) error {
	if jsonOut {
		if ts == nil {
			ts = []*ticket.Ticket{}
		}
		return printJSON(ts)
	}
	for _, t := range ts {
		fmt.Println(render.Line(t))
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
