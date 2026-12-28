package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"gtix.dev/internal/render"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

func deleteCmd() *cobra.Command {
	var reason, before string
	var labels []string
	var force, dry bool
	c := &cobra.Command{
		Use:   "delete <id>... | --closed-before <age> [-l label]",
		Short: "Remove tickets in one commit; the history of the ticket branch keeps them",
		Long: `delete removes the files of the tickets (each ticket and its log) in one commit whose
message names them and the reason. The history of the ticket branch keeps them: delete is
for tickets that are done with, to keep the store small and the lists quiet; gtix restore
brings one back.

--closed-before 90d selects instead the closed tickets of the scope (-A: of every scope)
closed longer ago than that (d, w, or Go's h, m, s), -l only those with all these labels;
one whose close time is not known is skipped. --dry-run lists what would go and what would
refuse, and changes nothing; it alone needs no --reason.

It refuses, and deletes nothing, when another ticket has one of them as its parent or waits
on it, or when one is in progress or in review. --force deletes them anyway: it removes
those references and logs that on each ticket that had one.

The monitor and the MCP server do not offer delete: an agent cannot delete tickets.`,
		RunE: func(c *cobra.Command, args []string) error {
			switch {
			case len(args) > 0 && before != "":
				return errors.New("give ids or --closed-before, not both")
			case len(args) == 0 && before == "":
				return errors.New("delete needs ids, or --closed-before <age> for the closed tickets closed before then")
			case c.Flags().Changed("label") && before == "":
				return errors.New("-l narrows --closed-before; ids name the tickets themselves")
			case slices.ContainsFunc(labels, func(l string) bool { // -l "" would select every label
				return slices.ContainsFunc(strings.Split(l, ","), func(p string) bool { return strings.TrimSpace(p) == "" })
			}):
				return errors.New("-l: an empty label")
			case !dry && strings.TrimSpace(reason) == "":
				return errors.New("delete needs a reason (--reason): it is what the history keeps")
			}
			s, err := open()
			if err != nil {
				return err
			}
			var ids []string
			what := ""
			find := func() error {
				if before == "" {
					for _, a := range args {
						id, err := s.Resolve(a)
						if err != nil {
							return err
						}
						if !slices.Contains(ids, id) {
							ids = append(ids, id)
							if dry {
								fmt.Println("would delete", id)
							}
						}
					}
					what = strings.Join(ids, ", ")
					return nil
				}
				if err := validateLabels(splitList(labels)); err != nil {
					return err
				}
				var titles map[string]string
				var err error
				ids, titles, what, err = closedBefore(s, before, splitList(labels))
				if err != nil {
					return err
				}
				if len(ids) == 0 {
					return errNoneClosed
				}
				if dry {
					for _, id := range ids {
						fmt.Println("would delete", id, " "+titles[id])
					}
				}
				return nil
			}
			if dry { // the checks, nothing written
				if err := find(); errors.Is(err, errNoneClosed) {
					return nil
				} else if err != nil {
					return err
				}
				unlinked, err := deleteTickets(s, ids, reason, force, true)
				for _, u := range unlinked {
					if strings.Contains(u, ": removed ") {
						u = "would unlink " + u
					}
					fmt.Println(u)
				}
				if err != nil {
					return err
				}
				fmt.Printf("dry run: %d ticket(s) would be deleted; nothing changed\n", len(ids))
				return nil
			}
			var unlinked []string
			err = s.MutateAs(func() (string, error) { // found under the lock: another gtix may be renaming tickets
				if err := find(); err != nil {
					return "", err
				}
				msg := commitMsg("delete", what) + ": " + oneLine(reason)
				if before != "" { // the subject counts them; the body names them, as many as git takes in one argument
					body := ids
					if len(body) > maxNamed {
						body = append(slices.Clone(ids[:maxNamed]), fmt.Sprintf("and %d more", len(ids)-maxNamed))
					}
					msg += "\n\n" + strings.Join(body, "\n")
				}
				var err error
				unlinked, err = deleteTickets(s, ids, reason, force, false)
				return msg, err
			})
			if errors.Is(err, errNoneClosed) {
				return nil
			}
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
	c.Flags().StringVar(&before, "closed-before", "", "the closed tickets of the scope closed longer ago than this (90d, 2w, 12h)")
	c.Flags().StringArrayVarP(&labels, "label", "l", nil, "with --closed-before: only tickets with all these labels") // each as given: an empty one is refused
	c.Flags().BoolVar(&dry, "dry-run", false, "list what would be deleted, and what would refuse; change nothing")
	return c
}

// errNoneClosed stops a delete --closed-before that selects no ticket; closedBefore said so.
var errNoneClosed = errors.New("no ticket to delete")

// closedBefore selects the closed tickets of the current view closed longer ago than age,
// with all the labels, oldest first; with their titles and what the commit message says.
func closedBefore(s *store.Store, age string, labels []string) (ids []string, titles map[string]string, what string, err error) {
	d, err := ticket.ParseSpan(age)
	if err != nil {
		return nil, nil, "", fmt.Errorf("--closed-before: %w", err)
	}
	sn, a, err := loadView(s)
	if err != nil {
		return nil, nil, "", err
	}
	cutoff := now().Add(-d)
	type pick struct {
		id string
		at time.Time
	}
	var picks []pick
	titles = map[string]string{}
	for _, t := range sn.Tickets {
		if t.Status != ticket.Closed || !a.View.Shows(t) || slices.ContainsFunc(labels, func(l string) bool { return !t.HasLabel(l) }) {
			continue
		}
		if at := closedAt(t, sn.Logs[t.ID]); at.IsZero() {
			fmt.Fprintf(os.Stderr, "gtix: skipped %s: when it was closed is not known\n", t.ID)
		} else if at.Before(cutoff) {
			picks = append(picks, pick{t.ID, at})
			titles[t.ID] = t.Title
		}
	}
	slices.SortFunc(picks, func(x, y pick) int { return cmp.Or(x.at.Compare(y.at), cmp.Compare(x.id, y.id)) })
	for _, p := range picks {
		ids = append(ids, p.id)
	}
	what = fmt.Sprintf("%d ticket(s) closed before %s", len(ids), cutoff.Local().Format("2006-01-02 15:04"))
	if len(labels) > 0 {
		what += " labeled " + strings.Join(labels, ", ")
	}
	if len(ids) == 0 {
		where := ""
		if a.View.Active() {
			where = " in ◇" + ticket.ScopeTitle(a.View.Scope) + " (-A: in every scope)"
		}
		fmt.Println("nothing to delete: no ticket " + strings.TrimPrefix(what, "0 ticket(s) ") + where)
	}
	return ids, titles, what, nil
}

// maxNamed is how many ids a bulk delete's commit message names: a few thousand fit in the
// one argument git takes it as.
var maxNamed = 2000

// closedAt is when a closed ticket was closed: its closed_at, else its last close in the
// log, else when it last changed; zero when none is known.
func closedAt(t *ticket.Ticket, log []ticket.Entry) time.Time {
	if !t.ClosedAt.IsZero() {
		return t.ClosedAt
	}
	for i := len(log) - 1; i >= 0; i-- {
		if log[i].To == ticket.Closed {
			return log[i].TS
		}
	}
	return t.Updated
}

// deleteTickets removes the tickets ids, under Mutate. Without force it refuses, changing
// nothing, when one is in progress or in review or another ticket refers to one (parent,
// dependency), or when a ticket file cannot be read, so neither can be told; with force it
// removes those references and logs it on each referring ticket, and says what it removed.
// Everything is checked before the first file is written; dry stops there.
func deleteTickets(s *store.Store, ids []string, reason string, force, dry bool) ([]string, error) {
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
	if dry {
		return unlinked, nil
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
and takes the exact id given also when live ids start with it. When another ticket has the
id now (renamed onto it, as shortening ids may do), the deleted one comes back under a new
id, and its log says so.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			as := "" // a new id, when a live ticket has the deleted one's (renamed onto it)
			id, err := s.ResolveDeleted(args[0])
			if _, ok := s.Deleted(args[0]); err != nil && force && ok {
				id, err = args[0], nil // the exact id, also when live ones start with it
			}
			if err != nil {
				// by the id it has now: an old id of a live ticket asks for no deleted one
				if live, merr := s.Matching(args[0]); merr == nil && len(live) == 1 {
					if _, ok := s.DeletedBefore(live[0]); ok {
						if as, err = s.NewID(); err == nil {
							id = live[0]
						}
					}
				} else if to := s.RenamedTo(args[0]); merr == nil && len(live) == 0 && len(to) > 0 {
					err = fmt.Errorf("ticket %s was not deleted, it was renamed to %s", args[0], strings.Join(to, ", "))
				}
			}
			if err != nil {
				return err
			}
			if to := s.RenamedTo(id); len(to) > 0 && !force && as == "" {
				return fmt.Errorf("%s was renamed to %s (its log says so): restoring %s would copy it; --force restores the deleted %s anyway",
					id, strings.Join(to, ", "), id, id)
			}
			var t *ticket.Ticket
			to := id
			if as != "" {
				to = as
			}
			what := id
			if as != "" {
				what = id + " as " + as
			}
			err = s.Mutate(commitMsg("restore", what), func() error {
				d, err := s.RestoreAs(id, to)
				if err != nil {
					return err
				}
				msg := fmt.Sprintf("restored: deleted in %.7s by %s on %s", d.Commit, d.Author, d.When.UTC().Format("2006-01-02"))
				if as != "" {
					msg = fmt.Sprintf("%s: deleted in %.7s by %s on %s", store.RestoredAs(as, id), d.Commit, d.Author, d.When.UTC().Format("2006-01-02"))
				}
				if d.Pending {
					msg = "restored: deleted here before it was committed"
				}
				if r := strings.TrimSpace(reason); r != "" {
					msg += ": " + r
				}
				if t, err = s.Get(to); err != nil {
					return err
				}
				return s.Append(entry(to, ticket.KindUpdate, msg))
			})
			if err != nil {
				return err
			}
			if as != "" {
				fmt.Fprintf(os.Stderr, "gtix: %s is another ticket's id now: the deleted one is restored as %s\n", id, as)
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
