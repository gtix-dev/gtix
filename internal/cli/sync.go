package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

func initCmd() *cobra.Command {
	var o store.InitOptions
	var ask bool
	c := &cobra.Command{
		Use:   "init",
		Short: "Create the store: a ticket branch of this repository or of a central one (or a plain --dir)",
		Long: `init sets up where this clone keeps its tickets.

By default they live on the branch gtix of this repository, checked out in a hidden worktree
(.git/gtix) and exchanged through origin. A store an earlier version made on the branch
gtix.dev keeps working as it is.

With --repo the tickets live in another repository instead, for instance a private one for an
open-source project: .git/gtix becomes a clone of it of its own, so nothing in this repository
(git push --all, --mirror) can publish them. --branch names the branch there, so several
projects can share one ticket repository, a branch each.

init saves what it used to this clone's git config (gtix.repo, gtix.branch). --shared also
writes them to .gtix at the top of the repository: commit it, and teammates' gtix init uses
the same. gtix reads .gtix only on init, and says so when it changes later; it never follows
it on its own: gtix init --adopt switches this clone to what .gtix says, once nothing of the
current store is unsynced (the tickets there stay where they are). GTIX_REPO and GTIX_BRANCH give the same for one init.

On a terminal, the first init in a clone (no flags given) asks instead: where the tickets
live, whether to add the gtix section to AGENTS.md, and which agent harnesses found on this
machine to connect (an MCP server entry or a skill, for the project or for you). It shows
what it will do and asks before doing it. --wizard asks again later; gtix agents --install
connects harnesses without questions.`,
		Example: `  gtix init
  gtix init --repo git@github.com:acme/tickets.git --branch web --shared
  gtix init --dir ~/notes/tickets`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if o.Dir != "" && (o.Shared || o.Repo != "" || o.Branch != "" || o.Adopt) {
				return errors.New("--dir makes a plain store: no --repo, --branch, --shared or --adopt with it")
			}
			flags := c.Flags().NFlag() > 0
			if ask && c.Flags().NFlag() > 1 {
				return errors.New("--wizard asks for what the other flags give: use one or the other")
			}
			asked := !flags && interactive()
			if ask || asked {
				if setup := store.Inspect(); ask || !setup.Store {
					return runWizard(c, setup)
				}
			}
			_, msg, err := store.InitWith(o)
			if err != nil {
				return err
			}
			fmt.Println(msg)
			if asked { // the store is there already, set up by an earlier init or on first use
				fmt.Fprintln(c.ErrOrStderr(), "gtix init --wizard asks again about AGENTS.md and the agent harnesses to connect")
			}
			return nil
		},
	}
	c.Flags().BoolVar(&ask, "wizard", false, "ask where the tickets live and which agents to connect (the default the first time, on a terminal)")
	c.Flags().StringVar(&o.Dir, "dir", "", "create a plain store in this directory instead (no git, no sync)")
	c.Flags().StringVar(&o.Repo, "repo", "", "keep the tickets in this repository (URL or path) instead of this one")
	c.Flags().StringVar(&o.Branch, "branch", "", "the ticket branch (default gtix)")
	c.Flags().BoolVar(&o.Shared, "shared", false, "also write .gtix for teammates (commit it)")
	c.Flags().BoolVar(&o.Adopt, "adopt", false, "switch this clone to where .gtix says, once everything here is synced")
	return c
}

func syncCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "sync",
		Short: "Pull and push the ticket branch through origin, resolving ticket conflicts",
		Long: `sync pulls and pushes the ticket branch, then says what came in from the others: first
what is for you (your tickets changed by someone else, work waiting for a reviewer, a
rejection, a handoff, a ticket of yours whose dependencies all closed), then the rest,
the current scope first. --json prints the whole result.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			res, err := s.Sync()
			if err != nil {
				noteDigest(res) // a push that failed after pulling: say what came in
				return err
			}
			return printSync(res)
		},
	}
}

// ImportTicket is the import format: a ticket with its log.
type ImportTicket struct {
	ticket.Ticket
	Log []ticket.Entry `json:"log"`
}

func importCmd() *cobra.Command {
	var skip bool
	var from string
	c := &cobra.Command{
		Use:   "import <file>",
		Short: "Import tickets with their logs: gtix JSON (as query --json prints them, plus log) or GitHub issues",
		Long: `Imports tickets from a file. The whole file is checked first, and nothing is written when
something is wrong; the tickets are added in one commit. The importers read files only:

  --from gtix     a JSON array of tickets as query --json prints them, each with a log array
  --from github   issues as gh prints them, for example (one issue: gh issue view N --json ...)
                    gh issue list --state all --limit 10000 \
                      --json number,title,body,state,labels,assignees,author,createdAt,updatedAt,closedAt,milestone,comments,url
                  issue N becomes <prefix>-ghN; a re-import finds the issues it imported before by
                  their URL, so with --skip-existing it adds only the new ones`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			data, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			s, err := open()
			if err != nil {
				return err
			}
			in, err := decodeImport(from, data, s)
			if err != nil {
				return err
			}
			// check everything before writing anything: a bad ticket must not leave half an
			// import behind for the next command to commit
			var todo []*ImportTicket
			skipped := 0
			seen := map[string]bool{}
			for i := range in {
				t := &in[i].Ticket
				if err := validateImport(&in[i]); err != nil {
					return fmt.Errorf("ticket %d (%s): %w", i+1, t.ID, err)
				}
				if seen[t.ID] {
					return fmt.Errorf("ticket %s is in the file twice", t.ID)
				}
				seen[t.ID] = true
				if s.Exists(t.ID) {
					if skip {
						skipped++
						continue
					}
					return fmt.Errorf("ticket %s exists (use --skip-existing)", t.ID)
				}
				todo = append(todo, &in[i])
			}
			var written []string // new tickets' files, taken away again when the import fails halfway
			err = s.Mutate(commitMsg("import", fmt.Sprintf("%d ticket(s)", len(todo))), func() error {
				for _, it := range todo {
					written = append(written, it.Ticket.ID)
					t := &it.Ticket
					t.Clean()
					if err := s.Put(t); err != nil {
						return err
					}
					for _, e := range it.Log {
						e.Ticket = t.ID
						e.Clean()
						if err := s.Append(e); err != nil {
							return err
						}
					}
				}
				return nil
			})
			added := len(todo)
			if err != nil {
				for _, id := range written { // they did not exist before: nothing of the import stays for the next commit
					for _, ext := range []string{".md", ".jsonl"} {
						_ = os.Remove(filepath.Join(s.Root, "tickets", id+ext))
					}
				}
				return err
			}
			fmt.Printf("imported %d, skipped %d\n", added, skipped)
			return nil
		},
	}
	c.Flags().BoolVar(&skip, "skip-existing", false, "skip tickets whose id exists")
	c.Flags().StringVar(&from, "from", "gtix", "format of the file: gtix or github")
	return c
}

// validateImport checks what the store relies on: valid ids, statuses, types, priorities,
// scopes, labels, log entry kinds and plausible times.
func validateImport(it *ImportTicket) error {
	t := &it.Ticket
	if err := ticket.ValidateID(t.ID); err != nil {
		return err
	}
	if t.Origin != "" {
		if err := ticket.ValidateID(t.Origin); err != nil {
			return fmt.Errorf("origin: %w", err)
		}
	}
	if _, err := ticket.ParseStatus(string(t.Status)); err != nil {
		return err
	}
	if strings.TrimSpace(t.Title) == "" {
		return errors.New("no title")
	}
	if t.Created.IsZero() {
		t.Created = now()
	}
	if t.Updated.IsZero() {
		t.Updated = t.Created
	}
	switch { // closed_at goes with the closed status, as gtix itself keeps them
	case t.Status == ticket.Closed && t.ClosedAt.IsZero():
		t.ClosedAt = t.Updated
	case t.Status != ticket.Closed:
		t.ClosedAt = time.Time{}
	}
	if err := store.CheckSize(t); err != nil { // Put would refuse it halfway through the import
		return err
	}
	if t.Type == "" {
		t.Type = ticket.TypeTask
	}
	if err := ticket.ValidateType(t.Type); err != nil {
		return err
	}
	if t.Priority < 0 || t.Priority > 4 {
		return fmt.Errorf("invalid priority %d (want 0..4)", t.Priority)
	}
	if t.Scope != "" {
		if err := ticket.ValidateScope(t.Scope); err != nil {
			return err
		}
	}
	if err := validateLabels(t.Labels); err != nil {
		return err
	}
	for _, ref := range append([]string{t.Parent}, t.Deps...) {
		if ref == "" {
			continue
		}
		if err := ticket.ValidateID(ref); err != nil {
			return err
		}
		if ref == t.ID {
			return errors.New("a ticket cannot depend on or be the parent of itself")
		}
	}
	latest := now().Add(24 * time.Hour)
	for _, ts := range []time.Time{t.Created, t.Updated, t.ClosedAt} {
		if ts.After(latest) {
			return fmt.Errorf("time %s is in the future", ts.Format(time.RFC3339))
		}
	}
	for _, e := range it.Log {
		if e.TS.IsZero() || e.TS.After(latest) {
			return fmt.Errorf("log entry %q has no or a future time", e.Kind)
		}
		if e.Kind == "" {
			return errors.New("log entry without a kind")
		}
		if err := ticket.ValidateKind(e.Kind); err != nil {
			return fmt.Errorf("log entry: %w", err)
		}
	}
	return nil
}
