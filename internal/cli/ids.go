package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// IDsState is what gtix ids --json prints.
type IDsState struct {
	Short   bool   `json:"short"`
	Prefix  string `json:"prefix"`
	Digits  int    `json:"digits"` // of the next new id
	Tickets int    `json:"tickets"`
}

func idsCmd() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "ids [short|long]",
		Short: "Show or switch how long new ticket ids are; short shortens the store's ids",
		Long: `ids says how new ticket ids are made in this store.

Long ids (the default) have as many hex digits as most of the store's (at least 6), else 10.

gtix ids short switches short ids on for the store, for every clone (the switch is on the
ticket branch): new ids get 4 hex digits, one more each time the tickets reach 1/100 of the
ids of that length (5 from 655 tickets, 6 from 10485), and never one the history has had. It
also shortens the ids the store has, at once, to the fewest digits (at least 4) at which no
two tickets, nor a ticket and an id the history has had, are the same: gt-1a2b3c4d5e becomes
gt-1a2b. Ids of another form stay. It syncs first and after, shows what it will do and asks
(--yes does not ask; --dry-run only
shows, for the store as it is here, without a sync). An old id keeps meaning its ticket in every
command (gtix says what it was renamed to); text that mentions it is left as it is. Other
clones need this gtix version or a newer one to sync afterwards: the store's format becomes
2.

gtix ids long switches short ids off: new ids are long again. Nothing is renamed back.`,
		Example: `  gtix ids
  gtix ids short --dry-run
  gtix ids short --yes`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			if len(args) == 0 {
				return showIDs(c.OutOrStdout(), s, asJSON)
			}
			if asJSON {
				return errors.New("--json is for gtix ids alone, which says how ids are made")
			}
			switch args[0] {
			case "long":
				if s.Git && s.Repo == "" && s.ShortIDs() {
					return errors.New("the switch is the store's for every clone: run it in a repository whose store gtix keeps, not in a GTIX_DIR one")
				}
				if !s.ShortIDs() {
					fmt.Fprintln(c.OutOrStdout(), "short ids are off already")
					return nil
				}
				if err := s.Mutate(commitMsg("ids", "long"), func() error { return s.SetShortIDs(false) }); err != nil {
					return err
				}
				return showIDs(c.OutOrStdout(), s, false)
			case "short":
				yes, _ := c.Flags().GetBool("yes")
				dry, _ := c.Flags().GetBool("dry-run")
				return shortenIDs(c, s, yes, dry)
			}
			return fmt.Errorf("gtix ids takes short or long, not %q", args[0])
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print as JSON (without short or long)")
	c.Flags().Bool("yes", false, "short: do not ask")
	c.Flags().Bool("dry-run", false, "short: only show what it would do")
	return c
}

func showIDs(w io.Writer, s *store.Store, asJSON bool) error {
	ids, err := s.IDs()
	if err != nil {
		return err
	}
	prefix, digits := s.IDShape()
	st := IDsState{Short: s.ShortIDs(), Prefix: prefix, Digits: digits, Tickets: len(ids)}
	if asJSON {
		e := json.NewEncoder(w)
		e.SetIndent("", "  ")
		return e.Encode(st)
	}
	if st.Short {
		fmt.Fprintf(w, "short ids: on (this store): new ids get %d hex digits (%s-%s), more as the store grows\n", digits, prefix, strings.Repeat("x", digits))
		return nil
	}
	how := "gtix ids short switches them on"
	if s.Repo == "" {
		how = "short ones need a store gtix keeps in git, not a GTIX_DIR or plain one"
	}
	fmt.Fprintf(w, "short ids: off: new ids get %d hex digits (%s-%s); %s\n", digits, prefix, strings.Repeat("x", digits), how)
	return nil
}

// synced syncs a store that has a remote; what it says goes to stderr.
func synced(s *store.Store) error {
	if !s.Git || s.Repo == "" || !s.HasRemote() {
		return nil
	}
	res, err := s.Sync()
	if err != nil {
		return err
	}
	if res.Pulled > 0 || res.Pushed > 0 {
		fmt.Fprintf(os.Stderr, "gtix: synced: pulled %d, pushed %d changes\n", res.Pulled, res.Pushed)
	}
	return nil
}

func shortenIDs(c *cobra.Command, s *store.Store, yes, dry bool) error {
	w := c.OutOrStdout()
	if s.Repo == "" {
		return errors.New("short ids need a store gtix keeps in git, not a GTIX_DIR or plain one")
	}
	if !dry {
		if err := synced(s); err != nil {
			return fmt.Errorf("syncing first: %w", err)
		}
	}
	plan, n, err := s.ShortPlan()
	if err != nil {
		return err
	}
	ids, _ := s.IDs()
	if len(plan) == 0 && s.ShortIDs() {
		fmt.Fprintln(w, "short ids are on, and no id can be shorter")
		return nil
	}
	if len(plan) == 0 {
		fmt.Fprintf(w, "No id gets shorter (%d tickets). New ids get %d hex digits.\n", len(ids), store.ShortDigits(len(ids)))
	} else {
		fmt.Fprintf(w, "%d of %s get ids of %d hex digits, for example:\n", len(plan), store.Plural(len(ids), "ticket"), n)
		olds := make([]string, 0, len(plan))
		for old := range plan {
			olds = append(olds, old)
		}
		sort.Strings(olds)
		for _, old := range olds[:min(3, len(olds))] {
			fmt.Fprintf(w, "  %s → %s\n", old, plan[old])
		}
		fmt.Fprintf(w, "New ids get %d hex digits, more as the store grows. Old ids keep working.\n", store.ShortDigits(len(ids)))
	}
	fmt.Fprintln(w, "Other clones need this gtix version or a newer one to sync afterwards (store format 2).")
	if dry {
		return nil
	}
	if !yes {
		if !interactive() {
			return errors.New("not on a terminal: gtix ids short --yes switches without asking")
		}
		fmt.Fprint(w, "Switch short ids on and rename the tickets? [y/N] ")
		answer, _ := bufio.NewReader(c.InOrStdin()).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			fmt.Fprintln(w, "nothing changed")
			return nil
		}
	}
	done, err := s.ShortenIDs(coderepo.Actor(), func(old, new string) ticket.Entry {
		return entry(new, ticket.KindUpdate, "renamed from "+old)
	})
	if err != nil {
		return err
	}
	if err := synced(s); err != nil {
		return fmt.Errorf("short ids are on here, %s renamed; syncing failed: %w (gtix sync shares them)", store.Plural(len(done), "ticket"), err)
	}
	fmt.Fprintf(w, "short ids: on, %s renamed\n", store.Plural(len(done), "ticket"))
	return nil
}
