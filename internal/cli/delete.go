package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"gtix.dev/internal/render"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

func deleteCmd() *cobra.Command {
	var reason string
	var force bool
	c := &cobra.Command{
		Use:   "delete <id>...",
		Short: "Remove tickets in one commit; the history of the ticket branch keeps them",
		Long: `delete removes the files of the tickets (each ticket and its log) in one commit whose
message names them and the reason. The history of the ticket branch keeps them: delete is
for tickets that are done with, to keep the store small and the lists quiet.

It refuses, and deletes nothing, when another ticket has one of them as its parent or waits
on it, or when one is in progress or in review. --force deletes them anyway: it removes
those references and logs that on each ticket that had one.

The monitor and the MCP server do not offer delete: an agent cannot delete tickets.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if strings.TrimSpace(reason) == "" {
				return errors.New("delete needs a reason (--reason): it is what the history keeps")
			}
			s, err := open()
			if err != nil {
				return err
			}
			var ids []string
			for _, a := range args {
				id, err := s.Resolve(a)
				if err != nil {
					return err
				}
				if !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
			var unlinked []string
			err = s.Mutate(commitMsg("delete", strings.Join(ids, ", "))+": "+oneLine(reason), func() error {
				var err error
				unlinked, err = deleteTickets(s, ids, reason, force)
				return err
			})
			if err != nil {
				return err
			}
			for _, id := range ids {
				fmt.Println("deleted", id)
			}
			for _, u := range unlinked {
				fmt.Println(u)
			}
			if !s.Git {
				fmt.Fprintln(os.Stderr, "gtix: note: this store keeps no history: the deleted tickets cannot be restored")
			}
			return nil
		},
	}
	c.Flags().StringVarP(&reason, "reason", "r", "", "why (in the commit message, and logged on tickets that referred to them)")
	c.Flags().BoolVar(&force, "force", false, "delete tickets in progress, in review or referred to, removing the references")
	return c
}

// deleteTickets removes the tickets ids, under Mutate. Without force it refuses, changing
// nothing, when one is in progress or in review or another ticket refers to one (parent,
// dependency), or when a ticket file cannot be read, so neither can be told; with force it
// removes those references and logs it on each referring ticket, and says what it removed.
// Everything is checked before the first file is written.
func deleteTickets(s *store.Store, ids []string, reason string, force bool) ([]string, error) {
	sn, err := (&store.Loader{S: s}).Load()
	if err != nil {
		return nil, err
	}
	files, err := s.IDs()
	if err != nil {
		return nil, err
	}
	gone := func(id string) bool { return slices.Contains(ids, id) }
	read := map[string]bool{}
	for _, t := range sn.Tickets {
		read[t.ID] = true
	}
	var problems, unlinked []string
	for _, id := range ids {
		if !slices.Contains(files, id) {
			return nil, fmt.Errorf("%s no longer exists (nothing was deleted)", id)
		}
	}
	for _, id := range files {
		switch {
		case read[id]:
		case gone(id):
			problems = append(problems, fmt.Sprintf("%s cannot be read: whether it is being worked on is unknown", id))
		default:
			problems = append(problems, fmt.Sprintf("%s cannot be read: whether it refers to them is unknown", id))
			unlinked = append(unlinked, fmt.Sprintf("%s: cannot be read, not checked for references", id))
		}
	}
	for _, t := range sn.Tickets {
		if gone(t.ID) && (t.Status == ticket.InProgress || t.Status == ticket.InReview) {
			problems = append(problems, fmt.Sprintf("%s is %s", t.ID, t.Status.Label()))
		}
	}
	var changed []*ticket.Ticket
	var entries []ticket.Entry
	for _, o := range sn.Tickets {
		if gone(o.ID) {
			continue
		}
		var notes []string
		if gone(o.Parent) {
			problems = append(problems, fmt.Sprintf("%s has %s as its parent", o.ID, o.Parent))
			notes = append(notes, "parent "+o.Parent)
			entries = append(entries, entry(o.ID, ticket.KindUpdate, fmt.Sprintf("parent %s deleted: %s", o.Parent, reason)))
			o.Parent = ""
		}
		for i, d := range o.Deps {
			if gone(d) && !slices.Contains(o.Deps[:i], d) { // a dependency listed twice: once
				problems = append(problems, fmt.Sprintf("%s waits on %s", o.ID, d))
				notes = append(notes, "dependency "+d)
				entries = append(entries, entry(o.ID, ticket.KindUpdate, fmt.Sprintf("dependency %s deleted: %s", d, reason)))
			}
		}
		if notes != nil {
			o.Deps = slices.DeleteFunc(o.Deps, gone)
			o.Updated = now()
			changed = append(changed, o)
			unlinked = append(unlinked, fmt.Sprintf("%s: removed %s", o.ID, strings.Join(notes, ", ")))
		}
	}
	if len(problems) > 0 && !force {
		return nil, fmt.Errorf("nothing was deleted (--force deletes anyway, removing the references):\n  %s", strings.Join(problems, "\n  "))
	}
	for _, o := range changed {
		if err := s.Put(o); err != nil {
			return nil, err
		}
	}
	for _, e := range entries {
		if err := s.Append(e); err != nil {
			return nil, err
		}
	}
	for _, id := range ids {
		if err := s.Delete(id); err != nil {
			return nil, err
		}
	}
	return unlinked, nil
}

// oneLine is text on one line, for a commit message's subject.
func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

func restoreCmd() *cobra.Command {
	var reason string
	var force bool
	c := &cobra.Command{
		Use:   "restore <id>",
		Short: "Bring a deleted ticket back from the history of the ticket branch",
		Long: `restore writes a deleted ticket and its log back as they were before the commit that
deleted it, and logs that it was restored, in one commit. As elsewhere, a unique prefix or
suffix of the id will do; gtix show <id> of a deleted ticket says when and by whom it was
deleted.

References other tickets had to it, removed by delete --force, are not restored: add them
again with gtix update --parent or gtix dep add. gtix check lists the parent and dependencies
of the restored ticket that are gone meanwhile. When a live ticket was renamed from the id
(its log says so), restore refuses, as it would copy that ticket; --force restores anyway,
and takes the exact id given also when live ids start with it.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			id, err := s.ResolveDeleted(args[0])
			if _, ok := s.Deleted(args[0]); err != nil && force && ok {
				id, err = args[0], nil // the exact id, also when live ones start with it
			}
			if err != nil {
				return err
			}
			if to := s.RenamedTo(id); len(to) > 0 && !force {
				return fmt.Errorf("%s was renamed to %s (its log says so): restoring %s would copy it; --force restores the deleted %s anyway",
					id, strings.Join(to, ", "), id, id)
			}
			var t *ticket.Ticket
			err = s.Mutate(commitMsg("restore", id), func() error {
				d, err := s.Restore(id)
				if err != nil {
					return err
				}
				msg := fmt.Sprintf("restored: deleted in %.7s by %s on %s", d.Commit, d.Author, d.When.UTC().Format("2006-01-02"))
				if d.Pending {
					msg = "restored: deleted here before it was committed"
				}
				if r := strings.TrimSpace(reason); r != "" {
					msg += ": " + r
				}
				if t, err = s.Get(id); err != nil {
					return err
				}
				return s.Append(entry(id, ticket.KindUpdate, msg))
			})
			if err != nil {
				return err
			}
			fmt.Println(render.Line(t))
			for _, ref := range append([]string{t.Parent}, t.Deps...) {
				if ref != "" && !s.Exists(ref) {
					fmt.Fprintf(os.Stderr, "gtix: note: %s refers to %s, which is gone: gtix check lists the fix\n", id, ref)
				}
			}
			return nil
		},
	}
	c.Flags().StringVarP(&reason, "reason", "r", "", "why (recorded in the log)")
	c.Flags().BoolVar(&force, "force", false, "restore even when a live ticket says it was renamed from this id")
	return c
}

// deletedError says that ticket id was deleted, when and by whom, and how to bring it back.
func deletedError(id string, d store.Deletion) error {
	if d.Pending {
		return fmt.Errorf("ticket %s was deleted here, not committed yet; gtix restore %s brings it back", id, id)
	}
	return fmt.Errorf("ticket %s was deleted by %s on %s (%.7s: %s); gtix restore %s brings it back",
		id, d.Author, d.When.UTC().Format("2006-01-02"), d.Commit, d.Subject, id)
}
