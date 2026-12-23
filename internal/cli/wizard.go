package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"gtix.dev/internal/harness"
	"gtix.dev/internal/store"
)

// errCancelled ends the wizard without changing anything.
var errCancelled = errors.New("init cancelled: nothing was changed")

// asker asks questions on a terminal, one line per answer. An empty answer takes the
// default; the end of input cancels.
type asker struct {
	in  *bufio.Reader
	out io.Writer
}

func (a *asker) line(prompt string) (string, error) {
	fmt.Fprint(a.out, prompt)
	s, err := a.in.ReadString('\n')
	if err != nil && (s == "" || !errors.Is(err, io.EOF)) {
		fmt.Fprintln(a.out)
		return "", errCancelled
	}
	return strings.TrimSpace(s), nil
}

// choose asks for one of opts by number; def is the default's index.
func (a *asker) choose(q string, opts []string, def int) (int, error) {
	fmt.Fprintln(a.out, q)
	for i, o := range opts {
		mark := " "
		if i == def {
			mark = "*"
		}
		fmt.Fprintf(a.out, "  %s %d) %s\n", mark, i+1, o)
	}
	for {
		s, err := a.line(fmt.Sprintf("choice [%d]: ", def+1))
		if err != nil {
			return 0, err
		}
		if s == "" {
			return def, nil
		}
		if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= len(opts) {
			return n - 1, nil
		}
		fmt.Fprintf(a.out, "  a number from 1 to %d, please\n", len(opts))
	}
}

// pick asks for any number of opts ("1 3", "1,3", "all", "none"); on marks the defaults.
func (a *asker) pick(q string, opts []string, on []bool) ([]bool, error) {
	fmt.Fprintln(a.out, q)
	var def []string
	for i, o := range opts {
		mark := " "
		if on[i] {
			mark, def = "*", append(def, strconv.Itoa(i+1))
		}
		fmt.Fprintf(a.out, "  %s %d) %s\n", mark, i+1, o)
	}
	shown := strings.Join(def, " ")
	if shown == "" {
		shown = "none"
	}
	for {
		s, err := a.line(fmt.Sprintf("numbers, all or none [%s]: ", shown))
		if err != nil {
			return nil, err
		}
		out := make([]bool, len(opts))
		switch strings.ToLower(s) {
		case "":
			return on, nil
		case "none", "-":
			return out, nil
		case "all":
			for i := range out {
				out[i] = true
			}
			return out, nil
		}
		ok := true
		for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
			n, err := strconv.Atoi(f)
			if err != nil || n < 1 || n > len(opts) {
				ok = false
				break
			}
			out[n-1] = true
		}
		if ok {
			return out, nil
		}
		fmt.Fprintf(a.out, "  numbers from 1 to %d, all or none, please\n", len(opts))
	}
}

// text asks for a value; check, if given, refuses bad ones and asks again.
func (a *asker) text(q, def string, check func(string) error) (string, error) {
	for {
		p := q + ": "
		if def != "" {
			p = fmt.Sprintf("%s [%s]: ", q, def)
		}
		s, err := a.line(p)
		if err != nil {
			return "", err
		}
		if s == "" {
			s = def
		}
		if s == "" {
			fmt.Fprintln(a.out, "  this one is needed")
			continue
		}
		if check != nil {
			if err := check(s); err != nil {
				fmt.Fprintln(a.out, "  "+err.Error())
				continue
			}
		}
		return s, nil
	}
}

func (a *asker) yes(q string, def bool) (bool, error) {
	d := "Y/n"
	if !def {
		d = "y/N"
	}
	for {
		s, err := a.line(fmt.Sprintf("%s [%s]: ", q, d))
		if err != nil {
			return false, err
		}
		switch strings.ToLower(s) {
		case "":
			return def, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
	}
}

// interactive reports whether init may ask: both ends are a terminal. Tests set it.
var interactive = func() bool {
	return isatty.IsTerminal(os.Stdin.Fd()) && isatty.IsTerminal(os.Stdout.Fd())
}

// plan is what the wizard decided; nothing is done until the user agrees to all of it.
type plan struct {
	init    store.InitOptions
	where   string // the choice, for the summary
	agents  bool   // the gtix section in AGENTS.md (and CLAUDE.md when it exists)
	install []harness.Step
}

// wizard asks where the tickets live and which agents to connect, shows the plan, and
// carries it out once the user agrees.
func wizard(a *asker, setup store.Setup, e harness.Env) (*plan, error) {
	fmt.Fprintln(a.out, "gtix init: a few questions, then a summary to confirm. Enter takes the default (*).")
	fmt.Fprintln(a.out)
	p := &plan{}
	if err := askWhere(a, setup, p); err != nil {
		return nil, err
	}
	fmt.Fprintln(a.out)
	var err error
	if p.agents, err = a.yes("Add the gtix section for agents to AGENTS.md (and CLAUDE.md, if there is one)?", true); err != nil {
		return nil, err
	}
	fmt.Fprintln(a.out)
	if p.install, err = askHarnesses(a, e); err != nil {
		return nil, err
	}
	fmt.Fprintln(a.out)
	fmt.Fprintln(a.out, "gtix init will:")
	fmt.Fprintln(a.out, "  - keep the tickets "+p.where)
	if p.init.Shared {
		fmt.Fprintln(a.out, "  - write .gtix for teammates (commit it)")
	}
	if p.agents {
		fmt.Fprintln(a.out, "  - write the gtix section into AGENTS.md")
	}
	for _, s := range p.install {
		fmt.Fprintln(a.out, "  - add "+s.What)
	}
	ok, err := a.yes("Go ahead?", true)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errCancelled
	}
	return p, nil
}

// askWhere decides where the tickets live, unless the repository already says so.
func askWhere(a *asker, setup store.Setup, p *plan) error {
	if setup.Top == "" && !setup.Decided() {
		fmt.Fprintln(a.out, "This is not a git repository: the tickets go into a plain directory (no sync).")
		fmt.Fprintln(a.out, "Commands find a directory named "+store.PlainDir+" here and in the directories below; another name needs GTIX_DIR.")
		dir, err := a.text("Directory", store.PlainDir, nil)
		if err != nil {
			return err
		}
		p.init.Dir, p.where = dir, "in the directory "+dir
		if abs, err := filepath.Abs(dir); err == nil && !foundFromHere(abs) {
			p.where += " (commands here find it only with GTIX_DIR=" + abs + ": export it, in your shell profile, say)"
			fmt.Fprintln(a.out, "  note: commands here find "+dir+" only with GTIX_DIR set: export GTIX_DIR="+abs)
		}
		return nil
	}
	if setup.Decided() {
		p.where = setup.Where
		fmt.Fprintln(a.out, "Tickets: "+p.where+" (already decided here).")
		return nil
	}
	opts := []string{
		"on the branch gtix of this repository (default; shared with everyone who can read it)",
		"on another branch of this repository",
		"in a central repository of their own (e.g. a private one for a public project)",
		"in a plain directory: no git, no sync",
	}
	i, err := a.choose("Where should the tickets live?", opts, 0)
	if err != nil {
		return err
	}
	switch i {
	case 0:
		p.where = "on the branch gtix of this repository"
		return nil
	case 1:
		b, err := a.text("Branch", "", store.ValidateBranch)
		if err != nil {
			return err
		}
		p.init.Branch, p.where = b, "on the branch "+b+" of this repository"
	case 2:
		r, err := a.text("Repository URL or path", "", func(s string) error { return store.ValidateRepo(s) })
		if err != nil {
			return err
		}
		b, err := a.text("Branch in it (one per project, if several share it)", store.DefaultBranch, store.ValidateBranch)
		if err != nil {
			return err
		}
		p.init.Repo, p.init.Branch, p.where = r, b, "on the branch "+b+" of "+r
	case 3:
		d, err := a.text("Directory", store.PlainDir, nil)
		if err != nil {
			return err
		}
		p.init.Dir, p.init.PinDir, p.where = d, true, "in the directory "+d+" (this repository uses it: git config gtix.dir)"
		return nil
	}
	shared, err := a.yes("Write .gtix so teammates' gtix init uses the same (you commit it)?", true)
	p.init.Shared = shared
	return err
}

// foundFromHere tells whether commands run in the working directory find the plain store
// abs without GTIX_DIR: it is named store.PlainDir, in this directory or one above it.
func foundFromHere(abs string) bool {
	wd, err := os.Getwd()
	if err != nil || filepath.Base(abs) != store.PlainDir {
		return false
	}
	rel, err := filepath.Rel(filepath.Dir(abs), wd)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// askHarnesses offers the agent harnesses installed on this machine, how agents should
// reach gtix, and for whom.
func askHarnesses(a *asker, e harness.Env) ([]harness.Step, error) {
	var all []harness.Harness // only what is installed here: the rest is for agents --install
	for _, h := range harness.All() {
		if h.Found(e) {
			all = append(all, h)
		}
	}
	if len(all) == 0 {
		fmt.Fprintln(a.out, "No agent tools found on this machine; gtix agents --install <key> connects one later ("+harness.Keys()+").")
		return nil, nil
	}
	var names []string
	for _, h := range all {
		names = append(names, h.Name)
	}
	// nothing chosen for you: Enter connects none (gtix agents --install connects one later)
	chosen, err := a.pick("Connect which agent tools found on this machine to gtix? (gtix agents --install adds one later)", names, make([]bool, len(all)))
	if err != nil {
		return nil, err
	}
	var hs []harness.Harness
	mcp := false
	for i, c := range chosen {
		if c {
			hs = append(hs, all[i])
			mcp = mcp || all[i].HasMCP()
		}
	}
	if len(hs) == 0 {
		return nil, nil
	}
	via := harness.ViaSkill
	if mcp {
		i, err := a.choose("How should the agents reach gtix?", []string{
			"MCP server: gtix's commands as tools",
			"skill: instructions on demand; the agent runs the gtix command",
			"both",
		}, 0)
		if err != nil {
			return nil, err
		}
		via = []string{harness.ViaMCP, harness.ViaSkill, harness.ViaBoth}[i]
	}
	user := e.Top == ""
	if !user {
		i, err := a.choose("For whom?", []string{
			"this project: files in the repository (commit them, and the team has them too)",
			"you: every project on this machine, through each harness's own configuration",
		}, 0)
		if err != nil {
			return nil, err
		}
		user = i == 1
	}
	for _, h := range harness.Unserved(e, hs, user, via) {
		fmt.Fprintf(a.out, "  note: %s has nothing to add this way; gtix agents --install %s connects it another way\n", h.Name, h.Key)
	}
	if !user {
		for _, h := range hs {
			if h.Note != "" {
				fmt.Fprintf(a.out, "  note: %s\n", h.Note)
			}
		}
	}
	if !e.Look("gtix") {
		fmt.Fprintln(a.out, "  note: the command gtix is not on your PATH; the harnesses will need it there (make install, go install)")
	}
	return harness.Steps(e, hs, user, via), nil
}

// installEnv is the machine's, with the gtix skill to write.
func installEnv(top string) harness.Env {
	return harness.RealEnv(top, skillText(), "gtix-agent-instructions:version=")
}

// skillText is the gtix skill: the agent instructions with the frontmatter skills need.
func skillText() string {
	return "---\nname: gtix\ndescription: Track work in this repository's gtix tickets: what to do next, claiming a ticket, " +
		"logging progress, handing off unfinished work, reviewing. Use at the start of a session, when picking or " +
		"finishing work, and before ending a session.\n---\n\n" + agentsVersion + "\n\n" + agentsText + "\n"
}

// runWizard asks, then sets up the store, the instructions and the harnesses.
func runWizard(c *cobra.Command, setup store.Setup) error {
	out := c.ErrOrStderr()
	a := &asker{in: bufio.NewReader(c.InOrStdin()), out: out}
	e := installEnv(setup.Top)
	p, err := wizard(a, setup, e)
	if err != nil {
		return err
	}
	return carryOut(c.OutOrStdout(), p, setup, e)
}

// carryOut does what the plan says, in order: the store first, since the rest is useless
// without it.
func carryOut(out io.Writer, p *plan, setup store.Setup, e harness.Env) error {
	_, msg, err := store.InitWith(p.init)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, msg)
	if p.agents {
		root := setup.Top
		if root == "" {
			root = "."
		}
		if err := writeAgentFiles(out, defaultAgentFiles(root)); err != nil {
			return err
		}
	}
	if len(p.install) > 0 {
		fmt.Fprintln(out, "agents:")
		if err := harness.Run(out, p.install); err != nil {
			return err
		}
	}
	if p.init.Shared || len(p.install) > 0 || p.agents {
		fmt.Fprintln(out, "Commit the files above that are in the repository, so that the team has them too.")
	}
	return nil
}
