package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"gtix.dev/internal/monitor"
	"gtix.dev/internal/selfupdate"
	"gtix.dev/internal/store"
	"gtix.dev/internal/ticket"
)

// monitorSettings applies the saved settings (git config gtix.monitor.*: a repository's own
// before the global ones) to o where no flag was given, and has the Settings screen save a
// change to the global git config.
func monitorSettings(c *cobra.Command, o *monitor.Options) {
	o.HideFinishedScopes = monitor.DefaultHideFinishedScopes
	var unread error // git config that cannot be read: named, not taken for "not set"
	get := func(key string) (string, bool) {
		var stderr strings.Builder
		args := []string{"config", "--get", monitor.ConfigName(key)}
		if key == "updateCheck" { // as every gtix command reads it: git's booleans, true or false
			args = []string{"config", "--type=bool", "--get", monitor.ConfigName(key)}
		}
		cmd := exec.Command("git", args...)
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		var exit *exec.ExitError
		if err != nil && key == "updateCheck" { // not set, or not a boolean: the check is on, as in the CLI
			return "", false
		}
		if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) && unread == nil { // 1: not set
			why := strings.TrimSpace(stderr.String())
			if why == "" {
				why = err.Error()
			}
			unread = errors.New(why)
		}
		return strings.TrimSpace(string(out)), err == nil
	}
	flags := map[string]string{"stale": "stale", "sync": "sync", "invertScroll": "invert-scroll"}
	o.NoUpdateCheck = checkSwitchedOff()
	keep := func(key string) bool {
		if key == "updateCheck" && o.NoUpdateCheck { // the environment switches it off
			return true
		}
		if key == "invertScroll" && os.Getenv("GTIX_INVERT_SCROLL") != "" {
			return true
		}
		f, ok := flags[key]
		return ok && c.Flags().Changed(f)
	}
	if err := monitor.ApplySettings(o, get, keep); err != nil {
		fmt.Fprintln(os.Stderr, "gtix mon: skipped "+err.Error())
	}
	if unread != nil {
		fmt.Fprintln(os.Stderr, "gtix mon: settings not read (git config gtix.monitor.*): "+unread.Error())
	}
	o.Save = func(key, value string) error {
		if out, err := exec.Command("git", "config", "--global", monitor.ConfigName(key), value).CombinedOutput(); err != nil {
			why := strings.TrimSpace(string(out))
			if why == "" {
				why = err.Error()
			}
			return fmt.Errorf("not saved: %s", why)
		}
		want := value
		if key == "updateCheck" { // read back as git's boolean
			want = map[string]string{"on": "true", "off": "false"}[value]
		}
		if v, ok := get(key); ok && v != want {
			return fmt.Errorf("saved, but this repository's git config sets %s = %s, which comes first", monitor.ConfigName(key), v)
		}
		if key == "updateCheck" { // at once, not at the next day's check
			newChecker().SetOff(value == "off")
		}
		return nil
	}
}

func monCmd() *cobra.Command {
	var o monitor.Options
	var once bool
	var width, rows, height int
	var focus string
	c := &cobra.Command{
		Use:     "mon",
		Aliases: []string{"monitor", "watch"},
		Short:   "Live dashboard: in progress, review, ready/next, epics, blocked, critical path, scopes, warnings, closed, activity",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			s, err := open()
			if err != nil {
				return err
			}
			o.Version = Version
			o.Newer = newerRelease
			if selfupdate.Valid(Version) {
				o.Check = checkNow
			}
			if selfUpgradable() {
				o.Upgrade = monitorUpgrade
			}
			monitorSettings(c, &o)
			store.Detached() // sync from the monitor must not ask on the terminal it draws on
			o.Act = func(args ...string) (monitor.ActResult, error) {
				cmd := monitor.SelfCommand(args...)
				cmd.Env = append(os.Environ(), store.DeferEnv+"=1") // s commits them all at once
				store.Detach(cmd)                                   // nor may the commands it runs: they would take its keyboard
				out, err := cmd.CombinedOutput()
				return actResult(args, string(out), err), err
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
				info, err := resolveScope()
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
	c.Flags().DurationVar(&o.Stale, "stale", ticket.DefaultStale, "warn about in-progress tickets idle for longer")
	c.Flags().BoolVar(&once, "once", false, "print one plain snapshot and exit")
	c.Flags().BoolVar(&o.InvertScroll, "invert-scroll", os.Getenv("GTIX_INVERT_SCROLL") != "", "flip the wheel/swipe direction (also GTIX_INVERT_SCROLL=1)")
	c.Flags().IntVar(&width, "width", 0, "snapshot width (default: terminal width or 120)")
	c.Flags().IntVar(&rows, "rows", 8, "snapshot rows per panel")
	c.Flags().IntVar(&height, "height", 0, "with --once: render one interactive screen of this height (small sizes use tabs)")
	c.Flags().StringVar(&focus, "focus", "",
		"with --height: panel (active, review, ready, epics, blocked, critical, scopes, boundary, warnings, closed, activity, more), insights, or a ticket id")
	return c
}

// actResult reads what a gtix command the monitor ran printed (stdout and stderr): the notes
// it wrote ("gtix: note: ..."), whether a failure came after the change was saved (the error
// says so when nothing was printed), and for create the new id, its last line that is not a
// note.
func actResult(args []string, out string, err error) monitor.ActResult {
	r := monitor.ActResult{Out: out}
	if err != nil {
		text := strings.TrimSpace(out)
		if text == "" {
			text = err.Error()
		}
		r.Saved = strings.Contains(text, store.Saved)
	}
	for l := range strings.SplitSeq(out, "\n") {
		l = strings.TrimSpace(l)
		if n, ok := strings.CutPrefix(l, "gtix: note: "); ok {
			r.Notes = append(r.Notes, n)
		}
		if len(args) > 0 && args[0] == "create" && l != "" && !strings.HasPrefix(l, "gtix:") {
			r.CreatedID = l
		}
	}
	return r
}
