package cli

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/render"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// transition is a status change of the workflow as a command.
type transition struct {
	ticket.Transition
	short string
	edit  func(t *ticket.Ticket, reason string) error // extra field changes
}

func workflowCmds() []*cobra.Command {
	var selfReview bool
	ts := []transition{
		startTransition,
		{Transition: ticket.Stop, short: "Stop work: in_progress -> open, unassigned",
			edit: func(t *ticket.Ticket, _ string) error { t.Assignee, t.Claim = "", ""; return nil }},
		{Transition: ticket.Review, short: "Submit for review: in_progress -> in_review"},
		{Transition: ticket.Approve, short: "Approve a reviewed ticket: in_review -> closed (not by its implementer unless --self-review)",
			edit: func(t *ticket.Ticket, reason string) error {
				actor := coderepo.Actor()
				if actor == t.Assignee && !selfReview {
					return errors.New("you implemented this ticket: ask someone else to review, or pass --self-review with --reason")
				}
				if actor == t.Assignee && strings.TrimSpace(reason) == "" {
					return errors.New("approving your own work needs a reason (--reason or second argument)")
				}
				t.Reviewer, t.ClosedAt = actor, now()
				return nil
			}},
		{Transition: ticket.Reject, short: "Reject a reviewed ticket: in_review -> in_progress, back to its implementer",
			edit: func(t *ticket.Ticket, _ string) error { t.Reviewer = coderepo.Actor(); return nil }},
		{Transition: ticket.Close, short: "Close without review (duplicates, won't fix, cleanup)",
			edit: func(t *ticket.Ticket, _ string) error { t.ClosedAt = now(); return nil }},
		{Transition: ticket.Reopen, short: "Reopen a closed ticket",
			edit: func(t *ticket.Ticket, _ string) error { t.ClosedAt = time.Time{}; return nil }},
	}
	var cmds []*cobra.Command
	for _, tr := range ts {
		c := transitionCmd(tr)
		if tr.Name == ticket.Approve.Name {
			c.Flags().BoolVar(&selfReview, "self-review", false, "allow the implementer to approve, with a reason (recorded in the log)")
		}
		cmds = append(cmds, c)
	}
	return append(cmds, claimCmd(), logCmd(), handoffCmd())
}

var startTransition = transition{Transition: ticket.Start, short: "Start work: open -> in_progress, assigned to you on the current branch",
	edit: func(t *ticket.Ticket, _ string) error {
		t.Assignee, t.Branch, t.Claim = coderepo.Actor(), coderepo.Branch(), store.NewClaim()
		return nil
	}}

func transitionCmd(tr transition) *cobra.Command {
	var reason string
	c := &cobra.Command{
		Use:   tr.Name + " <id> [reason]",
		Short: tr.short,
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(c *cobra.Command, args []string) error {
			if len(args) == 2 {
				reason = args[1]
			}
			if tr.NeedsReason && reason == "" {
				return fmt.Errorf("%s needs a reason (--reason or second argument)", tr.Name)
			}
			s, err := open()
			if err != nil {
				return err
			}
			t, err := doTransition(s, args[0], tr, reason)
			if err != nil {
				return err
			}
			if tr.Name == ticket.Approve.Name {
				warnUnmerged(s, t.ID)
			}
			fmt.Println(render.Line(t))
			return nil
		},
	}
	c.Flags().StringVarP(&reason, "reason", "r", "", "why (recorded in the log)")
	return c
}

func doTransition(s *store.Store, id string, tr transition, reason string) (*ticket.Ticket, error) {
	return change(s, id, tr.Name, func(t *ticket.Ticket) ([]ticket.Entry, error) {
		from := t.Status
		if !tr.Allows(from) {
			return nil, fmt.Errorf("%s is %s: cannot %s it", t.ID, from.Label(), tr.Name)
		}
		if tr.edit != nil {
			if err := tr.edit(t, reason); err != nil {
				return nil, err
			}
		}
		t.Status = tr.To
		e := entry(t.ID, ticket.KindStatus, reason)
		if tr.To == ticket.InProgress && from == ticket.Open {
			e = atHead(e)
		}
		e.From, e.To = from, tr.To
		if tr.Review {
			e.Kind = ticket.KindReview
			if tr.Name == ticket.Approve.Name && t.Reviewer == t.Assignee {
				e.Msg = strings.TrimSpace("self-review: " + reason)
			}
		}
		return []ticket.Entry{e}, nil
	})
}

func claimCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "claim <id>",
		Short: "Sync, start the ticket if nobody took it meanwhile, and sync again",
		Long: `claim is start for distributed teams: it pulls the latest tickets, refuses if the ticket was
already started elsewhere, starts it, and pushes at once so other clones see the claim.
If two clones claim the same ticket concurrently, the claim pushed first wins; the other
sees it after the final sync and gets an error. Every start draws a claim token, so this
also holds for two agents that act under the same name.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			res, err := s.Sync()
			noteDigest(res) // what came in would otherwise never be shown
			if err != nil {
				return err
			}
			t, err := doTransition(s, args[0], startTransition, "claimed")
			if err != nil {
				return err
			}
			if _, err := s.Sync(); err != nil {
				return fmt.Errorf("started locally but could not push the claim: %w", err)
			}
			id, err := s.Resolve(t.ID) // another clone may have renamed it meanwhile
			if err != nil {
				return fmt.Errorf("cannot tell whether the claim holds: %w", err)
			}
			got, err := s.Get(id)
			if err != nil {
				return fmt.Errorf("cannot tell whether the claim holds: %w", err)
			}
			if got.Assignee != t.Assignee || got.Claim != t.Claim {
				return fmt.Errorf("%s was claimed concurrently by %s", got.ID, got.Assignee)
			}
			fmt.Println(render.Line(got))
			return nil
		},
	}
}

func logCmd() *cobra.Command {
	var kind string
	c := &cobra.Command{
		Use:   "log <id> <message>",
		Short: "Append to a ticket's log (progress, decision, blocker, result, ...)",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			if err := ticket.ValidateKind(ticket.Kind(kind)); err != nil {
				return err
			}
			s, err := open()
			if err != nil {
				return err
			}
			return s.MutateAs(func() (string, error) {
				id, err := s.Resolve(args[0])
				if err != nil {
					return "", err
				}
				return commitMsg("log", id), s.Append(entry(id, ticket.Kind(kind), args[1]))
			})
		},
	}
	c.Flags().StringVarP(&kind, "kind", "k", "progress", "entry kind: progress, decision, blocker, result, ...")
	return c
}

func handoffCmd() *cobra.Command {
	var h ticket.Handoff
	c := &cobra.Command{
		Use:   "handoff <id>",
		Short: "Record the working state of an unfinished ticket for the next session",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if h.Empty() {
				return errors.New("give at least one of --done, --remaining, --decision, --uncertain")
			}
			s, err := open()
			if err != nil {
				return err
			}
			return s.MutateAs(func() (string, error) {
				id, err := s.Resolve(args[0])
				if err != nil {
					return "", err
				}
				e := atHead(entry(id, ticket.KindHandoff, ""))
				e.Handoff = &h
				return commitMsg("handoff", id), s.Append(e)
			})
		},
	}
	c.Flags().StringArrayVar(&h.Done, "done", nil, "what is done (repeatable)")
	c.Flags().StringArrayVar(&h.Remaining, "remaining", nil, "what remains (repeatable)")
	c.Flags().StringArrayVar(&h.Decisions, "decision", nil, "decision taken (repeatable)")
	c.Flags().StringArrayVar(&h.Uncertain, "uncertain", nil, "open question (repeatable)")
	return c
}
