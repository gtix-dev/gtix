package cli

import (
	"errors"
	"fmt"
	"gtix.dev/internal/store"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// The block "gtix.dev agents --write" keeps in AGENTS.md and CLAUDE.md. Bump the version when the
// text changes; --write replaces an older block in place.
const (
	agentsStart   = "<!-- gtix-agent-instructions:start -->"
	agentsEnd     = "<!-- gtix-agent-instructions:end -->"
	agentsVersion = "<!-- gtix-agent-instructions:version=4 -->"
)

const agentsText = `## Working with gtix

gtix keeps tickets and their history in git (the ` + "`gtix.dev`" + ` branch), so task context survives
across agent sessions and clones. The command, ` + "`gtix.dev`" + `, is also its website. At the start of a new context, run ` + "`gtix.dev sync`" + ` and then
` + "`gtix.dev context`" + `: your work in progress with its last handoff, what awaits your review, and what is
next (` + "`gtix.dev next`" + ` is the best ticket to take). ` + "`gtix.dev show <id>`" + ` gives a ticket with its
dependencies, log and last handoff; ` + "`gtix.dev search <words>`" + ` finds tickets of any status by text.
Before you end a session, ` + "`gtix.dev context --check-handoff`" + ` says which tickets need a handoff.
` + "`gtix.dev check`" + ` lists what wants fixing (work left under closed parents, high-priority work waiting
on low-priority or put-off work, stale work, broken references), each with the commands that would
fix it. Fix the issues marked safe; propose the others to the user (closing, re-prioritizing or
re-parenting someone's work is their decision) rather than applying them on your own.

Use your judgment about how much tracking the task needs. For substantive work:

- ` + "`gtix.dev claim <id>`" + ` takes a ticket (sync, start, sync) so no other agent works on it too.
- ` + "`gtix.dev log <id> \"...\"`" + ` records progress; ` + "`-k decision`" + `, ` + "`-k blocker`" + ` or ` + "`-k result`" + ` for the others.
- ` + "`gtix.dev handoff <id> --done ... --remaining ... --decision ... --uncertain ...`" + ` before you stop
  with the work unfinished.
- ` + "`gtix.dev link <id> <commit|#PR>`" + ` records where the work is, for the reviewer.
- ` + "`gtix.dev review <id>`" + ` submits finished work; someone else approves it. Only when the user
  explicitly allows self-approval: ` + "`gtix.dev approve <id> --self-review --reason \"...\"`" + `.
- ` + "`gtix.dev create \"title\" -p P2 -t task --parent <epic>`" + ` and ` + "`gtix.dev dep add <id> <dep>`" + ` file new work.
- ` + "`gtix.dev defer <id> -r \"why\"`" + ` puts work off (a note in the log alone does not);
  ` + "`gtix.dev update <id>... --parent <epic> --log \"why\"`" + ` changes many tickets in one commit.
- ` + "`gtix.dev sync`" + ` after changes, so the other clones see them.

Lists show the scope the current branch is bound to (` + "`gtix.dev scope`" + `); ` + "`-A`" + ` shows every ticket.
Act under your own name: set ` + "`GTIX_ACTOR`" + ` (for example to your agent and session) when several
agents share one git identity. Add ` + "`--json`" + ` to reading commands for machine-readable output. Run ` + "`gtix.dev <command> --help`" + ` for details.`

func agentsBlock() string {
	return agentsStart + "\n" + agentsVersion + "\n\n" + agentsText + "\n\n" + agentsEnd
}

func agentsCmd() *cobra.Command {
	var write bool
	c := &cobra.Command{
		Use:   "agents [file...]",
		Short: "Print the instructions for AI agents, or write them into AGENTS.md / CLAUDE.md",
		Long: `Without flags, prints the gtix section for an agent instructions file.

--write puts it into the files given, by default AGENTS.md (created if missing) and CLAUDE.md
(when it exists), between markers, so a later --write updates it in place and the rest of the
file stays as it is.`,
		RunE: func(c *cobra.Command, args []string) error {
			if !write {
				if len(args) > 0 {
					return errors.New("files go with --write")
				}
				fmt.Fprintln(c.OutOrStdout(), agentsBlock())
				return nil
			}
			files := args
			if len(files) == 0 { // the repository's own files, wherever in it this runs
				root := "."
				if r, err := store.CodeRoot(); err == nil {
					root = r
				}
				files = []string{filepath.Join(root, "AGENTS.md")}
				if _, err := os.Stat(filepath.Join(root, "CLAUDE.md")); err == nil {
					files = append(files, filepath.Join(root, "CLAUDE.md"))
				}
			}
			for _, f := range files {
				how, err := writeAgents(f)
				if err != nil {
					return err
				}
				fmt.Fprintf(c.OutOrStdout(), "%s: %s\n", f, how)
			}
			return nil
		},
	}
	c.Flags().BoolVarP(&write, "write", "w", false, "write the section into the files")
	return c
}

// writeAgents puts the gtix block into a file and says what it did.
func writeAgents(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	s, block := string(data), agentsBlock()
	var out, how string
	switch {
	case strings.Contains(s, agentsStart):
		i, j := strings.Index(s, agentsStart), strings.Index(s, agentsEnd)
		if j < i {
			return "", fmt.Errorf("%s: the gtix section has no end marker %s", path, agentsEnd)
		}
		out, how = s[:i]+block+s[j+len(agentsEnd):], "updated the gtix section"
		if out == s {
			return "up to date", nil
		}
	case s == "":
		out, how = block+"\n", "created"
	default:
		out, how = strings.TrimRight(s, "\n")+"\n\n"+block+"\n", "appended the gtix section"
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	return how, os.WriteFile(path, []byte(out), mode)
}
