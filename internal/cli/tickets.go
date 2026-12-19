package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rrusinov/rrplan/internal/render"
	"github.com/rrusinov/rrplan/internal/store"
	"github.com/rrusinov/rrplan/internal/ticket"
)

type fields struct {
	title, typ, prio, desc, parent, acceptance, assignee, scope string
	labels, deps                                                []string
}

func (f *fields) register(c *cobra.Command, create bool) {
	fl := c.Flags()
	if !create {
		fl.StringVar(&f.title, "title", "", "new title")
		fl.StringVar(&f.assignee, "assignee", "", "assignee (use - to clear)")
		fl.StringVar(&f.scope, "set-scope", "", "move the ticket to this scope (- for none)")
	}
	fl.StringVarP(&f.typ, "type", "t", "", "task|bug|feature|epic|chore")
	fl.StringVarP(&f.prio, "priority", "p", "", "P0..P4 (P0 highest)")
	fl.StringVarP(&f.desc, "description", "d", "", "description (markdown; - reads stdin)")
	fl.StringVar(&f.parent, "parent", "", "parent ticket (epic); - clears")
	fl.StringVar(&f.acceptance, "acceptance", "", "acceptance criteria (markdown)")
	fl.StringSliceVarP(&f.labels, "label", "l", nil, "labels (repeatable or comma separated)")
	if create {
		fl.StringSliceVar(&f.deps, "dep", nil, "tickets this one depends on")
	}
}

// apply sets the given flags on t and returns a short description of what changed.
func (f *fields) apply(s *store.Store, c *cobra.Command, t *ticket.Ticket) ([]string, error) {
	var changed []string
	set := func(name string) bool {
		if c.Flags().Changed(name) {
			changed = append(changed, name)
			return true
		}
		return false
	}
	if set("title") {
		t.Title = f.title
	}
	if set("type") {
		if err := ticket.ValidateType(f.typ); err != nil {
			return nil, err
		}
		t.Type = f.typ
	}
	if set("priority") {
		p, err := ticket.ParsePriority(f.prio)
		if err != nil {
			return nil, err
		}
		t.Priority = p
	}
	if set("description") {
		d := f.desc
		if d == "-" {
			data, err := readStdin()
			if err != nil {
				return nil, err
			}
			d = data
		}
		t.Description = strings.TrimSpace(d)
	}
	if set("acceptance") {
		t.Acceptance = f.acceptance
	}
	if set("assignee") {
		t.Assignee = strings.TrimPrefix(f.assignee, "-")
	}
	if set("parent") {
		t.Parent = ""
		if f.parent != "-" {
			id, err := s.Resolve(f.parent)
			if err != nil {
				return nil, err
			}
			t.Parent = id
		}
	}
	if set("label") {
		t.Labels = splitList(f.labels)
	}
	if set("set-scope") {
		t.Scope = strings.TrimPrefix(f.scope, "-")
		if t.Scope != "" {
			if err := ticket.ValidateScope(t.Scope); err != nil {
				return nil, err
			}
		}
	}
	return changed, nil
}

func readStdin() (string, error) {
	data, err := io.ReadAll(os.Stdin)
	return string(data), err
}

func createCmd() *cobra.Command {
	var f fields
	c := &cobra.Command{
		Use:   "create <title>",
		Short: "Create a ticket and print its id",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			id, err := s.NewID()
			if err != nil {
				return err
			}
			ts := now()
			t := &ticket.Ticket{ID: id, Title: args[0], Status: ticket.Open, Type: "task", Priority: 2,
				Branch: store.CodeBranch(), Created: ts, Updated: ts}
			if _, err := f.apply(s, c, t); err != nil {
				return err
			}
			// A child joins its parent's scope; anything else joins the scope worked in.
			v, _, err := currentView()
			if err != nil {
				return err
			}
			t.Scope = v.Name()
			if t.Parent != "" && !c.Flags().Changed("scope") {
				if p, err := s.Get(t.Parent); err == nil && p.Scope != "" {
					t.Scope = p.Scope
				}
			}
			for _, d := range splitList(f.deps) {
				did, err := s.Resolve(d)
				if err != nil {
					return err
				}
				t.Deps = append(t.Deps, did)
			}
			err = s.Mutate(fmt.Sprintf("rrplan: create %s by %s", id, store.Actor()), func() error {
				if err := s.Put(t); err != nil {
					return err
				}
				return s.Append(entry(id, ticket.KindCreate, t.Title))
			})
			if err != nil {
				return err
			}
			if jsonOut {
				return printJSON(t)
			}
			if t.Scope != "" {
				fmt.Fprintf(os.Stderr, "rrplan: %s joins scope %s\n", id, t.Scope)
			}
			fmt.Println(id)
			return nil
		},
	}
	f.register(c, true)
	return c
}

func updateCmd() *cobra.Command {
	var f fields
	c := &cobra.Command{
		Use:   "update <id>",
		Short: "Change fields of a ticket",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			t, err := change(s, args[0], "update", func(t *ticket.Ticket) ([]ticket.Entry, error) {
				changed, err := f.apply(s, c, t)
				if err != nil {
					return nil, err
				}
				if len(changed) == 0 {
					return nil, errors.New("nothing to update: pass at least one field flag")
				}
				return []ticket.Entry{entry(t.ID, ticket.KindUpdate, "changed "+strings.Join(changed, ", "))}, nil
			})
			if err != nil {
				return err
			}
			fmt.Println(render.Line(t))
			return nil
		},
	}
	f.register(c, false)
	return c
}

func editCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "edit <id>",
		Short: "Edit a ticket file in $EDITOR",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			id, err := s.Resolve(args[0])
			if err != nil {
				return err
			}
			before, err := s.Get(id)
			if err != nil {
				return err
			}
			data, err := before.Render()
			if err != nil {
				return err
			}
			tmp, err := os.CreateTemp("", "rrplan-"+id+"-*.md")
			if err != nil {
				return err
			}
			keep := false // keep the edited file when it could not be saved
			defer func() {
				if !keep {
					os.Remove(tmp.Name())
				}
			}()
			if _, err := tmp.Write(data); err != nil {
				return err
			}
			_ = tmp.Close()
			editor := os.Getenv("EDITOR")
			if editor == "" {
				editor = "vi"
			}
			cmd := exec.Command(editor, tmp.Name())
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil {
				return err
			}
			edited, err := os.ReadFile(tmp.Name())
			if err != nil {
				return err
			}
			after, err := ticket.Parse(edited)
			if err != nil {
				keep = true
				return fmt.Errorf("edited ticket is invalid, nothing saved, your edit is in %s: %w", tmp.Name(), err)
			}
			if after.ID != id {
				return errors.New("the id cannot be changed")
			}
			if _, err := ticket.ParseStatus(string(after.Status)); err != nil {
				return err
			}
			_, err = change(s, id, "edit", func(t *ticket.Ticket) ([]ticket.Entry, error) {
				if !t.Updated.Equal(before.Updated) {
					keep = true
					return nil, fmt.Errorf("%s changed while you were editing; nothing saved, your edit is in %s", id, tmp.Name())
				}
				*t = *after
				return []ticket.Entry{entry(id, ticket.KindUpdate, "edited")}, nil
			})
			return err
		},
	}
}

func depCmd() *cobra.Command {
	dep := &cobra.Command{Use: "dep", Short: "Manage dependencies (ticket waits on dep)"}
	dep.AddCommand(&cobra.Command{
		Use:   "add <id> <dep-id>...",
		Short: "Make a ticket depend on others",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			var deps []string
			for _, d := range args[1:] {
				id, err := s.Resolve(d)
				if err != nil {
					return err
				}
				deps = append(deps, id)
			}
			sn, _, err := loadAll(s)
			if err != nil {
				return err
			}
			_, err = change(s, args[0], "dep add", func(t *ticket.Ticket) ([]ticket.Entry, error) {
				for _, d := range deps {
					if d == t.ID || reaches(sn.Tickets, d, t.ID) {
						return nil, fmt.Errorf("%s -> %s would create a cycle", t.ID, d)
					}
					if !slices.Contains(t.Deps, d) {
						t.Deps = append(t.Deps, d)
					}
				}
				return []ticket.Entry{entry(t.ID, ticket.KindUpdate, "depends on "+strings.Join(deps, ", "))}, nil
			})
			return err
		},
	}, &cobra.Command{
		Use:     "rm <id> <dep-id>...",
		Aliases: []string{"remove"},
		Short:   "Remove dependencies",
		Args:    cobra.MinimumNArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			_, err = change(s, args[0], "dep rm", func(t *ticket.Ticket) ([]ticket.Entry, error) {
				n := len(t.Deps)
				t.Deps = slices.DeleteFunc(t.Deps, func(d string) bool { return slices.Contains(args[1:], d) })
				if len(t.Deps) == n {
					return nil, errors.New("no such dependency (give full ids)")
				}
				return []ticket.Entry{entry(t.ID, ticket.KindUpdate, "no longer depends on "+strings.Join(args[1:], ", "))}, nil
			})
			return err
		},
	})
	return dep
}

// reaches reports whether from depends, directly or transitively, on to.
func reaches(ts []*ticket.Ticket, from, to string) bool {
	byID := map[string]*ticket.Ticket{}
	for _, t := range ts {
		byID[t.ID] = t
	}
	seen := map[string]bool{}
	stack := []string{from}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n == to {
			return true
		}
		if seen[n] || byID[n] == nil {
			continue
		}
		seen[n] = true
		stack = append(stack, byID[n].Deps...)
	}
	return false
}
