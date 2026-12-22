package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/digest"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// digestMax caps each list of the sync digest: a sync after a holiday must not scroll the
// summary off the screen. --json has everything.
const digestMax = 10

// printSync prints a sync result: the summary line (scripts read it, keep it first), then
// what came in, for the user first, the current scope first within each group.
func printSync(res store.SyncResult) error {
	if jsonOut {
		for _, l := range []*[]string{&res.Resolved, &res.Renamed, &res.Kept} {
			if *l == nil {
				*l = []string{}
			}
		}
		if res.Changes == nil {
			res.Changes = []digest.Change{}
		}
		return printJSON(res)
	}
	fmt.Println(res)
	printDigest(res, os.Stdout)
	return nil
}

// printDigest prints what a sync brought in, without the summary line.
func printDigest(res store.SyncResult, w io.Writer) {
	if len(res.Changes) == 0 {
		return
	}
	v, _, err := currentView()
	if err != nil {
		v = ticket.View{}
	}
	for _, l := range digest.Lines(digest.InViewFirst(res.ForMe(), v), digest.InViewFirst(res.Others(), v), digestMax) {
		fmt.Fprintln(w, l)
	}
}

// statusJSON is what `gtix status --json` prints. Ahead and behind count commits against the
// last fetch (tracking is false before the first one); pending lists the changes written but
// not committed, dirty is true when the store has uncommitted files at all; last_sync is null
// when this clone never synced; counts are over every ticket, in_scope over the scope's.
type statusJSON struct {
	Where    string                `json:"where"`
	Root     string                `json:"root"`
	Git      bool                  `json:"git"`
	Branch   string                `json:"branch"`
	Central  string                `json:"central"`
	Remote   bool                  `json:"remote"`
	Tracking bool                  `json:"tracking"`
	Ahead    int                   `json:"ahead"`
	Behind   int                   `json:"behind"`
	Dirty    bool                  `json:"dirty"`
	Pending  []string              `json:"pending"`
	LastSync *time.Time            `json:"last_sync"`
	Scope    coderepo.ScopeInfo    `json:"scope"`
	Counts   map[ticket.Status]int `json:"counts"`
	InScope  map[ticket.Status]int `json:"in_scope,omitempty"`
}

func statusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Where the tickets live, how far this clone is from the remote, what waits to be committed",
		Long: `status says where the tickets live (a branch of this repository or of a central one), how
many commits this clone is ahead of and behind the remote as of the last fetch (it does not
contact the remote: gtix sync does), the changes not committed yet, when this clone last
synced, the scope in effect, and how many tickets there are in each status.`,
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
			sn, err := load(s) // warns about files it could not read, as every command
			if err != nil {
				return err
			}
			st := s.Status()
			out := statusJSON{Where: s.Where(), Root: s.Root, Git: s.Git, Central: s.Central, Remote: st.Remote,
				Tracking: st.Tracking, Ahead: st.Ahead, Behind: st.Behind, Dirty: st.Dirty, Pending: s.Pending(),
				Scope: info, Counts: map[ticket.Status]int{}}
			if s.Git {
				out.Branch = s.Branch
				if out.Branch == "" {
					out.Branch = store.DefaultBranch
				}
			}
			if out.Pending == nil {
				out.Pending = []string{}
			}
			if t := s.LastSync(); !t.IsZero() {
				out.LastSync = &t
			}
			for _, st := range ticket.Statuses {
				out.Counts[st] = 0
			}
			if v.Active() {
				out.InScope = map[ticket.Status]int{}
				for _, st := range ticket.Statuses {
					out.InScope[st] = 0
				}
			}
			for _, t := range sn.Tickets {
				out.Counts[t.Status]++
				if out.InScope != nil && v.Shows(t) {
					out.InScope[t.Status]++
				}
			}
			if jsonOut {
				return printJSON(out)
			}
			printStatus(out, v)
			return nil
		},
	}
}

func printStatus(o statusJSON, v ticket.View) {
	row := func(k, val string) { fmt.Printf("%-8s %s\n", k, val) }
	row("tickets", o.Where)
	row("store", o.Root)
	if !o.Git {
		row("remote", "none: a plain store does not sync")
	} else {
		switch {
		case !o.Remote:
			row("remote", "none: add "+store.Remote+" to the repository to sync")
		case !o.Tracking:
			row("remote", store.Remote+" has no branch "+o.Branch+" yet: gtix sync pushes it")
		case o.Ahead == 0 && o.Behind == 0:
			row("remote", fmt.Sprintf("%s/%s, up to date as of the last fetch", store.Remote, o.Branch))
		default:
			row("remote", fmt.Sprintf("%s/%s, %d ahead, %d behind as of the last fetch: gtix sync", store.Remote, o.Branch, o.Ahead, o.Behind))
		}
		switch {
		case len(o.Pending) > 0:
			row("changes", fmt.Sprintf("%d not committed yet, the next change or sync commits them (oldest: %s)", len(o.Pending), o.Pending[0]))
		case o.Dirty:
			row("changes", "uncommitted files in the store: the next change or sync commits them")
		default:
			row("changes", "all committed")
		}
		if o.LastSync == nil {
			row("synced", "never from this clone")
		} else {
			row("synced", fmt.Sprintf("%s ago (%s)", ticket.Age(time.Since(*o.LastSync)), o.LastSync.Local().Format(ticket.TimeLayout)))
		}
	}
	scope := "none: every ticket"
	if o.Scope.Name != "" {
		scope = ticket.ScopeTitle(o.Scope.Name)
		switch {
		case o.Scope.How == coderepo.HowInherited:
			scope += " (inherited from " + o.Scope.From + ")"
		case o.Scope.Branch != "":
			scope += " (" + string(o.Scope.How) + ", branch " + o.Scope.Branch + ")"
		default:
			scope += " (" + string(o.Scope.How) + ")"
		}
		if v.All {
			scope += ", showing all scopes"
		}
	}
	row("scope", scope)
	row("count", counts(o.Counts))
	if o.InScope != nil {
		row("", "in scope: "+counts(o.InScope))
	}
}

func counts(m map[ticket.Status]int) string {
	var parts []string
	for _, st := range ticket.Statuses {
		parts = append(parts, fmt.Sprintf("%d %s", m[st], st.Label()))
	}
	return strings.Join(parts, " · ")
}

// noteDigest prints a digest on stderr, where it does not mix with a command's own output:
// for a sync that failed after pulling, or the sync that claim runs first.
func noteDigest(res store.SyncResult) { printDigest(res, os.Stderr) }
