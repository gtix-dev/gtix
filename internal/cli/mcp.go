package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"gtix.dev/internal/mcp"
	"gtix.dev/internal/store"
)

func init() { register(mcpCmd) }

func mcpCmd() *cobra.Command {
	var timeout time.Duration
	c := &cobra.Command{
		Use:   "mcp",
		Short: "Serve gtix to agents over MCP (Model Context Protocol) on stdin/stdout",
		Long: `Runs an MCP server on stdin and stdout, for agents (Claude Code, Codex, OpenCode, …) that
take their tools from MCP servers. Each tool runs a gtix command in the directory the server
was started in and answers with what it printed (JSON where the command has it):

  context, next, ready, show, search, list, create, claim, log, handoff, review, approve,
  reject, link, sync, check

Each agent should act under its own name: set GTIX_ACTOR in the server's environment (the
commands inherit it), for example to the agent and its session. GTIX_SCOPE, --scope and -A
apply to every tool call as they do on the command line.

Claude Code:

  claude mcp add gtix -- gtix mcp
  claude mcp add gtix --env GTIX_ACTOR=claude-1 -- gtix mcp

Other clients (an "mcpServers" entry of their JSON configuration):

  {"mcpServers":{"gtix":{"command":"gtix","args":["mcp"]}}}
  {"mcpServers":{"gtix":{"command":"gtix","args":["mcp"],"env":{"GTIX_ACTOR":"codex-1"}}}}

Nothing but protocol messages is written to stdout; problems are reported on stderr.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			s := &mcp.Server{Name: "gtix", Version: Version, Run: runSelf(globalArgs()), Timeout: timeout, Log: os.Stderr}
			err := s.Serve(ctx, os.Stdin, os.Stdout)
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		},
	}
	c.Flags().DurationVar(&timeout, "timeout", 2*time.Minute, "stop a tool call that takes longer (sync and claim reach origin)")
	return c
}

// globalArgs are the flags of the server's own command line that every tool call gets too.
func globalArgs() []string {
	var extra []string
	if scopeFlag != "" {
		extra = append(extra, "--scope="+scopeFlag)
	}
	if allScopes {
		extra = append(extra, "--all")
	}
	return extra
}

// runSelf runs this program as the tool's command. It starts without a terminal (see
// store.Detach): a git that wants a passphrase must fail with a message, not wait for an
// answer on a terminal the agent cannot see. When the call times out, the command's whole
// process group is killed, ssh and git included.
func runSelf(extra []string) mcp.Runner {
	return func(ctx context.Context, args []string) (mcp.Output, error) {
		self, err := os.Executable()
		if err != nil {
			return mcp.Output{}, err
		}
		full := append(append([]string{args[0]}, extra...), args[1:]...)
		cmd := exec.CommandContext(ctx, self, full...)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb // never the server's own pipes
		store.Detach(cmd)
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = 5 * time.Second
		err = cmd.Run()
		res := mcp.Output{Stdout: out.String(), Stderr: errb.String()}
		var exit *exec.ExitError
		if errors.As(err, &exit) && ctx.Err() == nil {
			res.Code = exit.ExitCode()
			return res, nil
		}
		return res, err
	}
}
