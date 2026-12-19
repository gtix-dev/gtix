package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// The block "gtix agents --write" keeps in AGENTS.md and CLAUDE.md. Bump the version when the
// text changes; --write replaces an older block in place.
const (
	agentsStart   = "<!-- gtix-agent-instructions:start -->"
	agentsEnd     = "<!-- gtix-agent-instructions:end -->"
	agentsVersion = "<!-- gtix-agent-instructions:version=1 -->"
	tdStart       = "<!-- td-agent-instructions:start -->"
	tdEnd         = "<!-- td-agent-instructions:end -->"
)

const agentsText = `## Working with gtix

gtix keeps tickets and their history in git (the ` + "`gtix`" + ` branch), so task context survives
across agent sessions and clones. At the start of a new context, run ` + "`gtix sync`" + ` and then
` + "`gtix next`" + ` (the best ticket to take) or ` + "`gtix list`" + ` (the open tickets of this branch's scope).
` + "`gtix show <id>`" + ` gives a ticket with its dependencies, log and last handoff.

Use your judgment about how much tracking the task needs. For substantive work:

- ` + "`gtix claim <id>`" + ` takes a ticket (sync, start, sync) so no other agent works on it too.
- ` + "`gtix log <id> \"...\"`" + ` records progress; ` + "`-k decision`" + `, ` + "`-k blocker`" + ` or ` + "`-k result`" + ` for the others.
- ` + "`gtix handoff <id> --done ... --remaining ... --decision ... --uncertain ...`" + ` before you stop
  with the work unfinished.
- ` + "`gtix review <id>`" + ` submits finished work; someone else approves it. Only when the user
  explicitly allows self-approval: ` + "`gtix approve <id> --self-review --reason \"...\"`" + `.
- ` + "`gtix create \"title\" -p P2 -t task --parent <epic>`" + ` and ` + "`gtix dep add <id> <dep>`" + ` file new work.
- ` + "`gtix sync`" + ` after changes, so the other clones see them.

Lists show the scope the current branch is bound to (` + "`gtix scope`" + `); ` + "`-A`" + ` shows every ticket.
Add ` + "`--json`" + ` for machine-readable output. Run ` + "`gtix <command> --help`" + ` for details.`

func agentsBlock() string {
	return agentsStart + "\n" + agentsVersion + "\n\n" + agentsText + "\n\n" + agentsEnd
}

func agentsCmd() *cobra.Command {
	var write, replaceTD bool
	c := &cobra.Command{
		Use:   "agents [file...]",
		Short: "Print the instructions for AI agents, or write them into AGENTS.md / CLAUDE.md",
		Long: `Without flags, prints the gtix section for an agent instructions file.

--write puts it into the files given, by default AGENTS.md (created if missing) and CLAUDE.md
(when it exists), between markers, so a later --write updates it in place and the rest of the
file stays as it is. --replace-td puts it where the td section was, for a project moving from
td; without it, a file that still has the td section is left alone.`,
		RunE: func(c *cobra.Command, args []string) error {
			if !write {
				if len(args) > 0 || replaceTD {
					return errors.New("files and --replace-td go with --write")
				}
				fmt.Fprintln(c.OutOrStdout(), agentsBlock())
				return nil
			}
			files := args
			if len(files) == 0 {
				files = []string{"AGENTS.md"}
				if _, err := os.Stat("CLAUDE.md"); err == nil {
					files = append(files, "CLAUDE.md")
				}
			}
			for _, f := range files {
				how, err := writeAgents(f, replaceTD)
				if err != nil {
					return err
				}
				fmt.Fprintf(c.OutOrStdout(), "%s: %s\n", f, how)
			}
			return nil
		},
	}
	c.Flags().BoolVarP(&write, "write", "w", false, "write the section into the files")
	c.Flags().BoolVar(&replaceTD, "replace-td", false, "replace the td section instead of keeping both")
	return c
}

// writeAgents puts the gtix block into a file and says what it did.
func writeAgents(path string, replaceTD bool) (string, error) {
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
	case strings.Contains(s, tdStart):
		if !replaceTD {
			return "", fmt.Errorf("%s has the td section: run with --replace-td to replace it, or give the file the gtix section by hand", path)
		}
		i, j := strings.Index(s, tdStart), strings.Index(s, tdEnd)
		if j < i {
			return "", fmt.Errorf("%s: the td section has no end marker %s", path, tdEnd)
		}
		out, how = s[:i]+block+s[j+len(tdEnd):], "replaced the td section"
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
