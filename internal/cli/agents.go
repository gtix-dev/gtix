package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"gtix.dev/internal/coderepo"
	"gtix.dev/internal/harness"
	"gtix.dev/internal/safepath"
)

// The block "gtix agents --write" keeps in AGENTS.md and CLAUDE.md. Bump the version when the
// text changes; --write replaces an older block in place.
const (
	agentsStart   = "<!-- gtix-agent-instructions:start -->"
	agentsEnd     = "<!-- gtix-agent-instructions:end -->"
	agentsVersion = "<!-- gtix-agent-instructions:version=7 -->"
)

const agentsText = `## Working with gtix

gtix keeps tickets and their history in git (on a branch of their own), so task context survives
across agent sessions and clones. At the start of a new context, run ` + "`gtix sync`" + ` and then
` + "`gtix context`" + `: your work in progress with its last handoff, what awaits your review, and what is
next (` + "`gtix next`" + ` is the best ticket to take). ` + "`gtix show <id>`" + ` gives a ticket with its
dependencies, log and last handoff; ` + "`gtix search <words>`" + ` finds tickets of any status by text.
Before you end a session, ` + "`gtix context --check-handoff`" + ` says which tickets need a handoff.
` + "`gtix check`" + ` lists what wants fixing (work left under closed parents, high-priority work waiting
on low-priority or put-off work, stale work, broken references), each with the commands that would
fix it. Fix the issues marked safe; propose the others to the user (closing, re-prioritizing or
re-parenting someone's work is their decision) rather than applying them on your own.

Before your first change for a ticket, run ` + "`gtix claim <id>`" + `, also when the user names the work
without its id (find it with ` + "`gtix search`" + `). If no ticket fits substantive work, create one first.
Log each decision, result and blocker when it happens, not at the end. After a context summary,
run ` + "`gtix context`" + ` again. Only questions and trivial edits need no ticket.
In a repository without a remote, use ` + "`gtix start <id>`" + ` instead of claim.

The commands:

- ` + "`gtix claim <id>`" + ` takes a ticket (sync, start, sync) so no other agent works on it too.
- ` + "`gtix log <id> \"...\"`" + ` records progress; ` + "`-k decision`" + `, ` + "`-k blocker`" + ` or ` + "`-k result`" + ` for the others.
- ` + "`gtix handoff <id> --done ... --remaining ... --decision ... --uncertain ...`" + ` before you stop
  with the work unfinished.
- ` + "`gtix link <id> <commit|#PR>`" + ` records where the work is, for the reviewer.
- ` + "`gtix review <id>`" + ` submits finished work; someone else approves it. Only when the user
  explicitly allows self-approval: ` + "`gtix approve <id> --self-review --reason \"...\"`" + `.
- ` + "`gtix create \"title\" -p P2 -t task --parent <epic>`" + ` and ` + "`gtix dep add <id> <dep>`" + ` file new work.
- ` + "`gtix defer <id> -r \"why\"`" + ` puts work off (a note in the log alone does not);
  ` + "`gtix update <id>... --parent <epic> --log \"why\"`" + ` changes many tickets in one commit.
- ` + "`gtix sync`" + ` after changes, so the other clones see them.

Lists show the scope the current branch is bound to (` + "`gtix scope`" + `); ` + "`-A`" + ` shows every ticket.
Act under your own name: set ` + "`GTIX_ACTOR`" + ` (for example to your agent and session) when several
agents share one git identity. Add ` + "`--json`" + ` to reading commands for machine-readable output. Run ` + "`gtix <command> --help`" + ` for details.`

func agentsBlock() string {
	return agentsStart + "\n" + agentsVersion + "\n\n" + agentsText + "\n\n" + agentsEnd
}

func agentsCmd() *cobra.Command {
	var write, user bool
	var install, via string
	c := &cobra.Command{
		Use:   "agents [file...]",
		Short: "Print the instructions for AI agents, or write them into AGENTS.md / CLAUDE.md",
		Long: `Without flags, prints the gtix section for an agent instructions file.

--write puts it into the files given, by default AGENTS.md (created if missing) and CLAUDE.md
(when it exists), between markers, so a later --write updates it in place and the rest of the
file stays as it is.

--install connects agent harnesses to gtix without questions (gtix init asks the first
time): ` + harness.Keys() + `, or "found" for those on
this machine. --via mcp adds an MCP server entry, --via skill a SKILL.md that tells the agent
to run gtix, --via both does both (pi has no MCP: always a skill). For this project by
default (files in the repository: commit them); --user for every project on this machine,
through each harness's own command (claude mcp add, codex mcp add, ...) where it has one.
An entry gtix finds already is left as it is. A harness is one file in internal/harness.`,
		Example: `  gtix agents --write
  gtix agents --install claude,codex
  gtix agents --install found --via skill --user`,
		RunE: func(c *cobra.Command, args []string) error {
			if install != "" {
				if write || len(args) > 0 {
					return errors.New("--install goes alone")
				}
				return installHarnesses(c, install, via, user)
			}
			if user || c.Flags().Changed("via") {
				return errors.New("--user and --via go with --install")
			}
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
				if r, err := coderepo.Root(); err == nil {
					root = r
				}
				files = defaultAgentFiles(root)
			}
			return writeAgentFiles(c.OutOrStdout(), files)
		},
	}
	c.Flags().BoolVarP(&write, "write", "w", false, "write the section into the files")
	c.Flags().StringVar(&install, "install", "", "connect these agent harnesses (comma-separated, or found)")
	c.Flags().StringVar(&via, "via", harness.ViaMCP, "how: mcp, skill or both")
	c.Flags().BoolVar(&user, "user", false, "for you, in every project on this machine, instead of this project")
	return c
}

// writeAgents puts the gtix block into a file and says what it did.
func writeAgents(path string) (string, error) {
	if top, err := coderepo.Root(); err == nil { // in a repository somebody else wrote, AGENTS.md may point anywhere
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		if err := safepath.Confined(top, abs); err != nil {
			return "", err
		}
	}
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
	return how, safepath.WriteFile(path, []byte(out))
}

// defaultAgentFiles are the instruction files of the repository at root: AGENTS.md, and
// CLAUDE.md where there is one.
func defaultAgentFiles(root string) []string {
	files := []string{filepath.Join(root, "AGENTS.md")}
	if _, err := os.Stat(filepath.Join(root, "CLAUDE.md")); err == nil {
		files = append(files, filepath.Join(root, "CLAUDE.md"))
	}
	return files
}

// writeAgentFiles puts the gtix block into each file, saying what it did to out.
func writeAgentFiles(out io.Writer, files []string) error {
	for _, f := range files {
		how, err := writeAgents(f)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s: %s\n", f, how)
	}
	return nil
}

func installHarnesses(c *cobra.Command, list, via string, user bool) error {
	if !slices.Contains([]string{harness.ViaMCP, harness.ViaSkill, harness.ViaBoth}, via) {
		return fmt.Errorf("--via %q: mcp, skill or both", via)
	}
	top, err := coderepo.Root()
	if err != nil {
		if !user {
			return errors.New("not in a git repository: --user installs for every project instead")
		}
		top = ""
	}
	e := installEnv(top)
	var hs []harness.Harness
	add := func(h harness.Harness) {
		if !slices.ContainsFunc(hs, func(x harness.Harness) bool { return x.Key == h.Key }) {
			hs = append(hs, h)
		}
	}
	for k := range strings.SplitSeq(list, ",") {
		k = strings.TrimSpace(k)
		if k == "found" {
			for _, h := range harness.All() {
				if h.Found(e) {
					add(h)
				}
			}
			continue
		}
		h, ok := harness.ByKey(k)
		if !ok {
			return fmt.Errorf("unknown harness %q: %s", k, harness.Keys())
		}
		add(h)
	}
	if len(hs) == 0 {
		return errors.New("no agent harness found on this machine: name them")
	}
	whom := "for this project"
	if user {
		whom = "for you"
	}
	for _, h := range harness.Unserved(e, hs, user, via) {
		fmt.Fprintf(c.ErrOrStderr(), "gtix: %s: nothing to add with --via %s %s; try another --via or --user\n", h.Name, via, whom)
	}
	steps := harness.Steps(e, hs, user, via)
	if len(steps) == 0 {
		return errors.New("nothing was installed")
	}
	return harness.Run(c.OutOrStdout(), steps)
}
