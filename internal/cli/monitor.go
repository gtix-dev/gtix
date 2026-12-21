package cli

import (
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/monitor"
	"gtix.dev/internal/store"
)

func monCmd() *cobra.Command {
	var o monitor.Options
	var once bool
	var width, rows, height int
	var focus string
	c := &cobra.Command{
		Use:     "mon",
		Aliases: []string{"monitor", "watch"},
		Short:   "Live dashboard: in progress, review, ready/next, critical path, blocked, epics, activity",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			o.Version = Version
			store.Detached() // sync from the monitor must not ask on the terminal it draws on
			o.Act = func(args ...string) (string, error) {
				cmd := monitor.SelfCommand(args...)
				cmd.Env = append(os.Environ(), store.DeferEnv+"=1") // s commits them all at once
				store.Detach(cmd)                                   // nor may the commands it runs: they would take its keyboard
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			o.Edit = func(id string) *exec.Cmd {
				cmd := monitor.SelfCommand("edit", id)
				cmd.Env = append(os.Environ(), store.DeferEnv+"=1")
				return cmd
			}
			if _, _, err := currentView(); err != nil { // validates --scope, binds an inheriting branch
				return err
			}
			o.All = allScopes
			o.Scope = func() monitor.Origin {
				if scopeFlag != "" {
					return monitor.Origin{Name: scopeFlag, How: coderepo.HowFlag, Text: "--scope"}
				}
				info, err := coderepo.CurrentScope()
				if err != nil {
					return monitor.Origin{Text: err.Error()}
				}
				return monitor.Origin{Name: info.Name, How: info.How, Text: describe(info)}
			}
			if !once {
				return monitor.Run(s, o)
			}
			if width == 0 {
				width = 120
				if w, _, err := term.GetSize(os.Stdout.Fd()); err == nil && w > 0 {
					width = w
				}
			}
			if height > 0 {
				out, err := monitor.Frame(s, o, width, height, focus)
				if err != nil {
					return err
				}
				fmt.Println(out)
				return nil
			}
			out, err := monitor.Snapshot(s, o, width, rows)
			if err != nil {
				return err
			}
			fmt.Print(out)
			return nil
		},
	}
	c.Flags().DurationVarP(&o.Interval, "interval", "i", 2*time.Second, "reload period")
	c.Flags().DurationVar(&o.SyncEvery, "sync", 0, "also sync with origin this often (e.g. 1m; 0 = only on 's')")
	c.Flags().DurationVar(&o.Stale, "stale", 72*time.Hour, "warn about in-progress tickets idle for longer")
	c.Flags().BoolVar(&once, "once", false, "print one plain snapshot and exit")
	c.Flags().BoolVar(&o.InvertScroll, "invert-scroll", os.Getenv("GTIX_INVERT_SCROLL") != "", "flip the wheel/swipe direction (also GTIX_INVERT_SCROLL=1)")
	c.Flags().IntVar(&width, "width", 0, "snapshot width (default: terminal width or 120)")
	c.Flags().IntVar(&rows, "rows", 8, "snapshot rows per panel")
	c.Flags().IntVar(&height, "height", 0, "with --once: render one interactive screen of this height (small sizes use tabs)")
	c.Flags().StringVar(&focus, "focus", "",
		"with --height: panel (active, review, ready, more, boundary, blocked, critical, epics, activity, warnings), insights, or a ticket id")
	return c
}
