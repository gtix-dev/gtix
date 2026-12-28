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

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/render"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

type fields struct {
	title, typ, prio, desc, parent, acceptance, assignee, scope, branch string
	descFile, accFile                                                   string
	labels, deps, addLabels, rmLabels                                   []string
	appendText                                                          bool
}

func (f *fields) register(c *cobra.Command, create bool) {
	fl := c.Flags()
	if !create {
		fl.StringVar(&f.title, "title", "", "new title")
		fl.StringVar(&f.assignee, "assignee", "", "assignee (use - to clear)")
		fl.StringVar(&f.scope, "set-scope", "", "move the ticket to this scope (- for none)")
		fl.StringVar(&f.branch, "branch", "", "code branch the work is on (after a branch was renamed; - clears)")
		fl.StringSliceVar(&f.addLabels, "add-label", nil, "add labels, keeping the others (no spaces)")
		fl.StringSliceVar(&f.rmLabels, "rm-label", nil, "remove labels")
	}
	fl.StringVarP(&f.typ, "type", "t", "", "task|bug|feature|epic|chore")
	fl.StringVarP(&f.prio, "priority", "p", "", "P0..P4 (P0 highest)")
	fl.StringVarP(&f.desc, "description", "d", "", "description (markdown; - reads stdin)")
	fl.StringVar(&f.parent, "parent", "", "parent ticket (epic); - clears")
	fl.StringVar(&f.acceptance, "acceptance", "", "acceptance criteria (markdown)")
	fl.StringVar(&f.descFile, "description-file", "", "description from a file (- reads stdin)")
	fl.StringVar(&f.accFile, "acceptance-file", "", "acceptance criteria from a file (- reads stdin)")
	if !create {
		fl.BoolVar(&f.appendText, "append", false, "add the description / acceptance criteria to the end instead of replacing them")
	}
	labelHelp := "labels (repeatable or comma separated; no spaces)"
	if !create {
		labelHelp = "set the labels, replacing all others (no spaces; see --add-label, --rm-label)"
	}
	fl.StringSliceVarP(&f.labels, "label", "l", nil, labelHelp)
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
		if err := ticket.ValidateType(ticket.Type(f.typ)); err != nil {
			return nil, err
		}
		t.Type = ticket.Type(f.typ)
	}
	if set("priority") {
		p, err := ticket.ParsePriority(f.prio)
		if err != nil {
			return nil, err
		}
		t.Priority = p
	}
	join := func(old, add string) string {
		add = strings.TrimSpace(add)
		if f.appendText && strings.TrimSpace(old) != "" {
			return strings.TrimSpace(old) + "\n\n" + add
		}
		return add
	}
	if err := f.oneStdin(c); err != nil {
		return nil, err
	}
	if set("description") || set("description-file") {
		d, err := f.text(c, "description", f.desc, f.descFile)
		if err != nil {
			return nil, err
		}
		t.Description = join(t.Description, d)
	}
	if set("acceptance") || set("acceptance-file") {
		d, err := f.text(c, "acceptance", f.acceptance, f.accFile)
		if err != nil {
			return nil, err
		}
		t.Acceptance = join(t.Acceptance, d)
	}
	if set("assignee") {
		t.Assignee = clearDash(f.assignee)
	}
	if set("parent") {
		t.Parent = ""
		if f.parent != "-" && t.ID == "" {
			t.Parent = f.parent // create finds it under the lock
		} else if f.parent != "-" {
			id, err := s.Resolve(f.parent)
			if err != nil {
				return nil, err
			}
			if err := checkParent(s, t.ID, id); err != nil {
				return nil, err
			}
			t.Parent = id
		}
	}
	if set("label") {
		ls := splitList(f.labels)
		if err := validateLabels(ls); err != nil {
			return nil, err
		}
		t.Labels = ls
	}
	if set("add-label") {
		add := splitList(f.addLabels)
		if err := validateLabels(add); err != nil {
			return nil, err
		}
		for _, l := range add {
			if !slices.Contains(t.Labels, l) {
				t.Labels = append(t.Labels, l)
			}
		}
	}
	if set("rm-label") {
		rm := splitList(f.rmLabels)
		t.Labels = slices.DeleteFunc(t.Labels, func(l string) bool { return slices.Contains(rm, l) })
	}
	if set("branch") {
		t.Branch = clearDash(f.branch)
	}
	if set("set-scope") {
		t.Scope = clearDash(f.scope)
		if t.Scope != "" {
			if err := ticket.ValidateScope(t.Scope); err != nil {
				return nil, err
			}
		}
	}
	return changed, nil
}

// text is the value of a text field: the flag itself ("-" reads stdin) or the file flag.
func (f *fields) text(c *cobra.Command, name, val, file string) (string, error) {
	if c.Flags().Changed(name + "-file") {
		if c.Flags().Changed(name) {
			return "", fmt.Errorf("give --%s or --%s-file, not both", name, name)
		}
		if file == "-" {
			return readStdin()
		}
		data, err := os.ReadFile(file)
		return string(data), err
	}
	if val == "-" {
		return readStdin()
	}
	return val, nil
}

// oneStdin refuses more than one text flag that reads stdin ("-"). Stdin can be read once: a second
// field given "-" would get nothing, and update would clear that field without a word.
func (f *fields) oneStdin(c *cobra.Command) error {
	var dash []string
	for _, x := range []struct {
		flag, val string
	}{{"description", f.desc}, {"description-file", f.descFile}, {"acceptance", f.acceptance}, {"acceptance-file", f.accFile}} {
		if c.Flags().Changed(x.flag) && x.val == "-" {
			dash = append(dash, "--"+x.flag)
		}
	}
	if len(dash) > 1 {
		return fmt.Errorf("%s all read stdin (-), which can be read once: give one of them -, the others a file", strings.Join(dash, " and "))
	}
	return nil
}

// readStdinOnce replaces a "-" of a text field by stdin, so that several tickets get it.
func (f *fields) readStdinOnce(c *cobra.Command) error {
	if err := f.oneStdin(c); err != nil {
		return err
	}
	for _, x := range []struct {
		flag string
		val  *string
	}{{"description", &f.desc}, {"description-file", &f.descFile}, {"acceptance", &f.acceptance}, {"acceptance-file", &f.accFile}} {
		if c.Flags().Changed(x.flag) && *x.val == "-" {
			d, err := readStdin()
			if err != nil {
				return err
			}
			if name, ok := strings.CutSuffix(x.flag, "-file"); ok { // the text itself now
				c.Flags().Set(name, d)
				*x.val = ""
				c.Flags().Lookup(x.flag).Changed = false
				continue
			}
			*x.val = d
		}
	}
	return nil
}

// clearDash turns the lone "-" of a flag value into "": the way to clear a field.
func clearDash(v string) string {
	if v == "-" {
		return ""
	}
	return v
}

// checkParent refuses a parent that is the ticket itself or one of its descendants.
func checkParent(s *store.Store, id, parent string) error {
	if id == "" { // a new ticket: nothing is below it yet
		return nil
	}
	get := func(id string) *ticket.Ticket {
		t, _ := s.Get(id) // nil when it cannot be read
		return t
	}
	if ticket.ParentCycle(id, parent, get) {
		return fmt.Errorf("%s cannot be the parent of %s: that would make a cycle", parent, id)
	}
	return nil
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
			ts := now()
			t := &ticket.Ticket{Title: args[0], Status: ticket.Open, Type: ticket.TypeTask, Priority: 2,
				Branch: coderepo.Branch(), Created: ts, Updated: ts}
			if _, err := f.apply(s, c, t); err != nil {
				return err
			}
			// A child joins its parent's scope; anything else joins the scope worked in.
			v, _, err := currentView()
			if err != nil {
				return err
			}
			t.Scope = v.Name()
			// the ids under the lock: another gtix may draw the same now, or rename tickets
			err = s.MutateAs(func() (string, error) {
				var err error
				if t.ID, err = s.NewID(); err != nil {
					return "", err
				}
				if t.Parent != "" {
					if t.Parent, err = s.Resolve(t.Parent); err != nil {
						return "", err
					}
					if p, err := s.Get(t.Parent); err == nil && p.Scope != "" && !c.Flags().Changed("scope") {
						t.Scope = p.Scope
					}
				}
				for _, d := range splitList(f.deps) {
					did, err := s.Resolve(d)
					if err != nil {
						return "", err
					}
					t.Deps = append(t.Deps, did)
				}
				if err := s.Put(t); err != nil {
					return "", err
				}
				return commitMsg("create", t.ID), s.Append(entry(t.ID, ticket.KindCreate, t.Title))
			})
			if err != nil {
				return err
			}
			if jsonOut {
				return printJSON(t)
			}
			if t.Scope != "" {
				fmt.Fprintf(os.Stderr, "gtix: %s joins scope %s\n", t.ID, t.Scope)
			}
			fmt.Println(t.ID)
			return nil
		},
	}
	f.register(c, true)
	return c
}

func updateCmd() *cobra.Command {
	var f fields
	var note string
	c := &cobra.Command{
		Use:   "update <id>...",
		Short: "Change fields of tickets (several ids: the same change to each, in one commit)",
		Long: `Changes fields of one or more tickets. With several ids every one gets the same change, in
one commit; if it fails for any of them, none is changed. --log adds the same log entry
(a decision) to each, e.g. why they were moved:

  gtix update --parent gt-1a2b3c --log "moved under the reader epic" gt-111111 gt-222222`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if len(args) > 1 && c.Flags().Changed("title") {
				return errors.New("--title with several tickets would give them all the same title")
			}
			if err := f.readStdinOnce(c); err != nil { // once, for every ticket
				return err
			}
			s, err := open()
			if err != nil {
				return err
			}
			ts, err := changeMany(s, args, "update", func(t *ticket.Ticket) ([]ticket.Entry, error) {
				changed, err := f.apply(s, c, t)
				if err != nil {
					return nil, err
				}
				if len(changed) == 0 {
					return nil, errors.New("nothing to update: pass at least one field flag")
				}
				es := []ticket.Entry{entry(t.ID, ticket.KindUpdate, "changed "+strings.Join(changed, ", "))}
				if note != "" {
					es = append(es, entry(t.ID, ticket.KindDecision, note))
				}
				return es, nil
			})
			if err != nil {
				return err
			}
			printLines(ts)
			return nil
		},
	}
	f.register(c, false)
	c.Flags().StringVar(&note, "log", "", "also log this (a decision) on each ticket")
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
			tmp, err := os.CreateTemp("", "gtix-"+id+"-*.md")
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
			// through the shell, as git does: EDITOR may carry arguments ("code -w")
			cmd := exec.Command("sh", "-c", editor+` "$1"`, "editor", tmp.Name())
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil {
				return err
			}
			keep = true // from here on, any failure keeps the edit
			saved := func(err error) error {
				if err != nil {
					return fmt.Errorf("%w (nothing saved, your edit is in %s)", err, tmp.Name())
				}
				keep = false
				return nil
			}
			edited, err := os.ReadFile(tmp.Name())
			if err != nil {
				return err
			}
			after, err := ticket.Parse(edited)
			if err != nil {
				return fmt.Errorf("edited ticket is invalid, nothing saved, your edit is in %s: %w", tmp.Name(), err)
			}
			if after.ID != id {
				return saved(fmt.Errorf("the id cannot be changed here: use `gtix rename %s <new-id>`", id))
			}
			if _, err := ticket.ParseStatus(string(after.Status)); err != nil {
				return saved(err)
			}
			for _, l := range after.Labels { // a label it had already may stay, as --rm-label can take it away
				if err := ticket.ValidateLabel(l); err != nil && !slices.Contains(before.Labels, l) {
					return saved(err)
				}
			}
			errRaced := errors.New("changed while you were editing")
			_, err = change(s, id, "edit", func(t *ticket.Ticket) ([]ticket.Entry, error) {
				if !t.Updated.Equal(before.Updated) {
					return nil, errRaced
				}
				after.ID, after.Origin = t.ID, t.Origin // renamed meanwhile, perhaps; neither is the editor's
				*t = *after
				return []ticket.Entry{entry(t.ID, ticket.KindUpdate, "edited")}, nil
			})
			if errors.Is(err, errRaced) {
				return fmt.Errorf("%s %w; nothing saved, your edit is in %s", id, err, tmp.Name())
			}
			return saved(err)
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
			_, err = change(s, args[0], "dep add", func(t *ticket.Ticket) ([]ticket.Entry, error) {
				var deps []string
				for _, d := range args[1:] {
					id, err := s.Resolve(d)
					if err != nil {
						return nil, err
					}
					deps = append(deps, id)
				}
				sn, _, err := loadAll(s)
				if err != nil {
					return nil, err
				}
				for _, d := range deps {
					if d == t.ID || ticket.DependsOn(sn.Tickets, d, t.ID) {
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
				resolved := map[string]string{} // as given: what it resolves to, if anything
				for _, d := range args[1:] {
					resolved[d] = d // a dependency on a ticket that is gone, given in full
					if id, err := s.Resolve(d); err == nil {
						resolved[d] = id
					}
				}
				var deps []string // an id the ticket has as given is that one (a stale dep on a renamed id)
				for given, id := range resolved {
					if slices.Contains(t.Deps, given) {
						id = given
					}
					deps = append(deps, id)
				}
				n := len(t.Deps)
				t.Deps = slices.DeleteFunc(t.Deps, func(d string) bool { return slices.Contains(deps, d) })
				if len(t.Deps) == n {
					return nil, errors.New("no such dependency")
				}
				return []ticket.Entry{entry(t.ID, ticket.KindUpdate, "no longer depends on "+strings.Join(deps, ", "))}, nil
			})
			return err
		},
	})
	return dep
}

func renameCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rename <id> <new-id>",
		Short: "Give a ticket a new id: its files, its log and every reference to it",
		Long: `rename moves a ticket to a new id and updates the parent and dependency references of
other tickets. Clones that synced the old id see the ticket disappear and the new one appear;
sync renames a local ticket on its own when its id was taken upstream meanwhile.`,
		Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			id := ""
			err = s.MutateAs(func() (string, error) {
				var err error
				if id, err = s.Resolve(args[0]); err != nil {
					return "", err
				}
				if err := s.RenameTicket(id, args[1]); err != nil {
					return "", err
				}
				return commitMsg("rename", id+" to "+args[1]), s.Append(entry(args[1], ticket.KindUpdate, "renamed from "+id))
			})
			if err != nil {
				return err
			}
			fmt.Printf("%s is now %s\n", id, args[1])
			return nil
		},
	}
}

func deferCmds() []*cobra.Command {
	var reason string
	d := &cobra.Command{
		Use:   "defer <id>...",
		Short: "Put work off: label it deferred, so ready and next rank it after the work wanted now",
		Long: `Labels the tickets "deferred" and logs why. ready and next rank deferred work (and the work
under a deferred epic) after everything wanted now; the critical path and the forecast leave
it out. undefer takes it up again. A note in the log alone does not put work off.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if reason == "" {
				return errors.New("defer needs a reason (--reason): it is what the next reader needs")
			}
			return relabel(args, "defer", func(t *ticket.Ticket) []ticket.Entry {
				if !slices.Contains(t.Labels, ticket.LabelDeferred) {
					t.Labels = append(t.Labels, ticket.LabelDeferred)
				}
				return []ticket.Entry{entry(t.ID, ticket.KindDecision, "deferred: "+reason)}
			})
		},
	}
	d.Flags().StringVarP(&reason, "reason", "r", "", "why it is put off (recorded in the log)")
	var why string
	u := &cobra.Command{
		Use:   "undefer <id>...",
		Short: "Take put-off work up again: remove its deferred, optional, later, ... labels",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return relabel(args, "undefer", func(t *ticket.Ticket) []ticket.Entry {
				t.Labels = slices.DeleteFunc(t.Labels, ticket.IsLaterLabel)
				return []ticket.Entry{entry(t.ID, ticket.KindDecision, strings.TrimSpace("taken up again: "+why))}
			})
		},
	}
	u.Flags().StringVarP(&why, "reason", "r", "", "why (recorded in the log)")
	return []*cobra.Command{d, u}
}

// relabel applies fn to tickets in one commit and prints them.
func relabel(ids []string, verb string, fn func(t *ticket.Ticket) []ticket.Entry) error {
	s, err := open()
	if err != nil {
		return err
	}
	ts, err := changeMany(s, ids, verb, func(t *ticket.Ticket) ([]ticket.Entry, error) {
		es := fn(t)
		return append(es, entry(t.ID, ticket.KindUpdate, "changed labels")), nil
	})
	if err != nil {
		return err
	}
	printLines(ts)
	return nil
}

// printLines prints each ticket on a line of its own.
func printLines(ts []*ticket.Ticket) {
	for _, t := range ts {
		fmt.Println(render.Line(t))
	}
}
