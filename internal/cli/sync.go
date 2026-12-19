package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

func initCmd() *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "init",
		Short: "Create the store: the gtix.dev branch in a hidden worktree (or a plain --dir)",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			_, msg, err := store.Init(dir)
			if err != nil {
				return err
			}
			fmt.Println(msg)
			return nil
		},
	}
	c.Flags().StringVar(&dir, "dir", "", "create a plain store in this directory instead (no git, no sync)")
	return c
}

func syncCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "sync",
		Short: "Pull and push the gtix.dev branch through origin, resolving ticket conflicts",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			res, err := s.Sync()
			if err != nil {
				return err
			}
			fmt.Println(res)
			return nil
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
	c := &cobra.Command{
		Use:   "import <file.json>",
		Short: "Import tickets with their logs from a JSON array (as query --json prints them, plus log)",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			data, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			var in []ImportTicket
			if err := json.Unmarshal(data, &in); err != nil {
				return err
			}
			s, err := open()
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
			err = s.Mutate(fmt.Sprintf("gtix: import %d ticket(s) by %s", len(todo), store.Actor()), func() error {
				for _, it := range todo {
					t := &it.Ticket
					if t.Created.IsZero() {
						t.Created = now()
					}
					if t.Updated.IsZero() {
						t.Updated = t.Created
					}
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
				return err
			}
			fmt.Printf("imported %d, skipped %d\n", added, skipped)
			return nil
		},
	}
	c.Flags().BoolVar(&skip, "skip-existing", false, "skip tickets whose id exists")
	return c
}

// validateImport checks what the store relies on: valid ids, statuses, types, priorities,
// scopes and plausible times.
func validateImport(it *ImportTicket) error {
	t := &it.Ticket
	if err := store.ValidateID(t.ID); err != nil {
		return err
	}
	if _, err := ticket.ParseStatus(string(t.Status)); err != nil {
		return err
	}
	if t.Type == "" {
		t.Type = "task"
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
	for _, ref := range append([]string{t.Parent}, t.Deps...) {
		if ref == "" {
			continue
		}
		if err := store.ValidateID(ref); err != nil {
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
	}
	return nil
}
