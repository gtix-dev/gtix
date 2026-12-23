# gtix

A git-distributed ticket tracker for humans and AI agents, with a live terminal monitor.

![gtix mon: a scoped board, a ticket with its handoff, another team's scope, a panel zoomed and the insights charts](docs/demo.gif)

<sub>`gtix mon` on a fictional project: bind a branch to a scope, pick the next ticket, open the
board, look at another team, then the insights. Mouse and touch work too; narrow screens and
phones get tabs and cards.</sub>

It is a mix of two small tools: the plain-file format of `tk` (one markdown file per ticket)
and the agent workflow of `td` (review, handoffs, typed logs, actors and branches).

- **Distributed through git, not a database.** No server: tickets live on their own branch,
  every change is a commit, `gtix sync` goes through `origin`, and code diffs never contain
  ticket churn.
- **Or in a repository of their own.** Keep the tickets of a public project in a private,
  central repository with `gtix init --repo <url>`.
- **Merges without conflicts where it matters.** Logs are append-only and merged by git;
  concurrent edits from different clones resolve themselves.
- **Made for agents.** `next`, `claim`, `handoff`, review and `--json` everywhere, an MCP server,
  and one command that connects Claude Code, Codex, OpenCode, MiniMax Code and more.
- **A monitor you can leave open** next to your agents: what is next, who works on what, what
  waits for review, the critical path, blocked work and live activity.

## Get started

```sh
go install gtix.dev/gtix@latest   # Go 1.24+, git 2.42+, Linux or macOS
cd your-repo && gtix init         # creates (or fetches) the gtix branch
```

The first `gtix init` asks a few questions: where the tickets live, whether to add the gtix
section to `AGENTS.md`, and which agent tools found on the machine to connect (Claude Code,
Codex, OpenCode, MiniMax Code, …; none unless you choose them). It changes nothing until you
agree.

```sh
gtix create "Fix the parser" -p P1 -t bug -l parser
gtix next                         # the best ticket to work on now
gtix claim <id>                   # sync, start, sync: it is yours
gtix review <id>                  # done: ask for a review
gtix approve <id>                 # somebody else approves (and closes) it
gtix mon                          # the live dashboard
```

Ids can be abbreviated to any unique prefix or suffix. `gtix sync` shares the tickets with
your team; `gtix --help` lists everything.

### Staying up to date

Once a day, in the background, a release build of gtix asks the Go module proxy for the latest
release, and says so after a command (and in the monitor's footer) when there is a newer one.
`gtix upgrade` installs it the way gtix was installed: `go install` again, or, for a binary
from a [release](https://github.com/gtix-dev/gtix/releases), the new release's binary, used
only when the maintainer's signature over its checksums verifies against the key built into
gtix. The check never runs for `--json`, without a terminal or in CI; to switch it off:
`git config --global gtix.updateCheck false` (read once a day), or `GTIX_NO_UPDATE_CHECK=1`.

## Agents

Agents work with gtix through its CLI, an MCP server (`gtix mcp`) or a skill;
`gtix agents --install found` connects the harnesses on this machine. See [docs/agents.md](docs/agents.md).

## Documentation

- [Commands](docs/commands.md): every command, how `next` ranks work, `check`, lifecycle, environment
- [Where the tickets live](docs/storage.md): the ticket branch, a central repository, a plain directory, layout, recovery
- [Scopes](docs/scopes.md): a feature per team, bound to code branches
- [Monitor](docs/monitor.md): panels, keys, phone layout and the Insights charts
- [Sync and status](docs/sync.md): what came in for you after a sync, and where this clone stands
- [Importing and exporting](docs/import-export.md): gtix JSON, GitHub issues, Markdown, HTML
- [Agents](docs/agents.md): AGENTS.md instructions, the init wizard, harness installation, MCP server
- [Storage format](docs/format.md): the file format specification, for other tools
- [JSON output](docs/json.md): the `--json` contract of every command
- [Development](docs/development.md): source layout, tests, coverage, releases

## License

MIT; see [LICENSE](LICENSE).
