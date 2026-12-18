package cli

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/rrusinov/rrplan/internal/store"
	"github.com/rrusinov/rrplan/internal/ticket"
)

func initCmd() *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "init",
		Short: "Create the store: the rrplan branch in a hidden worktree (or a plain --dir)",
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
		Short: "Pull and push the rrplan branch through origin, resolving ticket conflicts",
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
		Short: "Import tickets with their logs from a JSON array (see tools/td2rrplan.py)",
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
			var added, skipped int
			err = s.Mutate(fmt.Sprintf("rrplan: import %d ticket(s) by %s", len(in), store.Actor()), func() error {
				for i := range in {
					t := &in[i].Ticket
					if err := store.ValidateID(t.ID); err != nil {
						return err
					}
					if _, err := ticket.ParseStatus(string(t.Status)); err != nil {
						return fmt.Errorf("%s: %w", t.ID, err)
					}
					if _, err := s.Get(t.ID); err == nil {
						if skip {
							skipped++
							continue
						}
						return fmt.Errorf("ticket %s exists (use --skip-existing)", t.ID)
					}
					if t.Created.IsZero() {
						t.Created = now()
					}
					if t.Updated.IsZero() {
						t.Updated = t.Created
					}
					if err := s.Put(t); err != nil {
						return err
					}
					for _, e := range in[i].Log {
						e.Ticket = t.ID
						if err := s.Append(e); err != nil {
							return err
						}
					}
					added++
				}
				return nil
			})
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
