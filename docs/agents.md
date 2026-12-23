# Agents

[← README](../README.md)

gtix is made for AI agents as much as for people: `next`, `ready`, `claim`, `handoff` and
`--json` everywhere, instructions for `AGENTS.md` / `CLAUDE.md`, an MCP server, and one
command that connects the agent harnesses on your machine (Claude Code, Codex CLI, VS Code,
OpenCode, MiniMax Code, …). The implementer cannot approve their own work unless they say
`--self-review` and give a reason.

## Instructions for AGENTS.md

`gtix agents` prints the gtix section for an agent instructions file (AGENTS.md /
CLAUDE.md). `gtix agents --write` puts it into the files given, by default `AGENTS.md`
(created if missing) and `CLAUDE.md` (when it exists), between markers, so a later `--write`
updates it in place and the rest of the file stays as it is.

`gtix context` is where an agent starts: its work, that work's last handoff, what to review
and what is next; `--check-handoff` exits 1 when a handoff is due.

Give every agent its own `GTIX_ACTOR`, so the log and the board tell them apart. (Two agents
under one name still cannot both win a `claim`: every start draws its own claim token.)

## The init wizard

On a terminal, the first `gtix init` in a clone asks a few questions: where the tickets live
(the branch `gtix`, another branch, a central repository, a plain directory — see
[storage.md](storage.md)), whether to add the gtix section to `AGENTS.md`, and which agent
harnesses installed on the machine to connect (only those are listed, none chosen for you:
type their numbers, or `all`; Enter connects none, and `gtix agents --install` connects one
later). It shows a summary and changes nothing until you
agree. Flags skip the questions; `gtix init --wizard` asks again later.

## Connecting harnesses: agents --install

`gtix agents --install claude,codex` connects agent harnesses without questions (`found` takes
the harnesses on this machine; the init wizard offers the same). `--via mcp` (default) adds
an MCP server entry, `--via skill` a `SKILL.md` that tells the agent to run gtix, `--via both`
both. A harness without MCP for that choice (pi; Goose, Cline and Zed for a project) gets the
skill instead, so none is left out.

By default it writes the project's files: commit them and the team has them. `--user`
connects the harness for every project on this machine, through the harness's own command
where it has one, or its plain configuration file where it has none. `~/.claude.json`, a file
of app state, is never edited. Each server runs with `GTIX_ACTOR` set to the harness's key,
so claims, logs and reviews say which agent acted.

gtix only adds its own `gtix` entry: one that exists is left as it is, a file it cannot read
safely (JSON with comments, as `kilo.jsonc` or Zed's settings often have) is not touched and
gtix prints the entry to add, TOML and crushrc get a block appended at the end, and YAML is
edited in place keeping its comments. One `.agents/skills/gtix/SKILL.md` serves most
harnesses; a file several of them read (`.mcp.json` for Claude Code and MiniMax Code) is
written once.

<!-- harness-table:start -->
| Key | Harness | For the project | For you (`--user`) |
|---|---|---|---|
| `amp` | Amp | `.amp/settings.json`; skill in `.agents/skills` | `~/.config/amp/settings.json`; skill in `~/.agents/skills` |
| `auggie` | Auggie (Augment CLI) | `.augment/settings.json`; skill in `.agents/skills` | `auggie mcp add`; skill in `~/.agents/skills` |
| `claude` | Claude Code | `.mcp.json`; skill in `.claude/skills` | `claude mcp add`; skill in `~/.claude/skills` |
| `cline` | Cline | skill in `.agents/skills` | `~/.cline/data/settings/cline_mcp_settings.json`; skill in `~/.agents/skills` |
| `codex` | Codex CLI | `.codex/config.toml`; skill in `.agents/skills` | `codex mcp add`; skill in `~/.agents/skills` |
| `copilot` | GitHub Copilot CLI | `.github/mcp.json`; skill in `.agents/skills` | `copilot mcp add`; skill in `~/.agents/skills` |
| `crush` | Crush | `.crushrc`; skill in `.agents/skills` | `~/.config/crush/crushrc`; skill in `~/.agents/skills` |
| `cursor` | Cursor / Grok Build | `.cursor/mcp.json`; skill in `.agents/skills` | `~/.cursor/mcp.json`; skill in `~/.agents/skills` |
| `devin` | Devin Desktop (formerly Windsurf) | `.devin/mcp_config.json`; skill in `.agents/skills` | `devin mcp add`; skill in `~/.agents/skills` |
| `gemini` | Gemini CLI | `.gemini/settings.json`; skill in `.agents/skills` | `gemini mcp add`; skill in `~/.agents/skills` |
| `goose` | Goose | skill in `.agents/skills` | `~/.config/goose/config.yaml`; skill in `~/.agents/skills` |
| `kilo` | Kilo | `kilo.jsonc`; skill in `.agents/skills` | `~/.config/kilo/kilo.jsonc`; skill in `~/.agents/skills` |
| `kiro` | Kiro | `.kiro/settings/mcp.json`; skill in `.kiro/skills` | `~/.kiro/settings/mcp.json`; skill in `~/.kiro/skills` |
| `mcode` | MiniMax Code | `.mcp.json`; skill in `.agents/skills` | `~/.minimax/mcp.json`; skill in `~/.agents/skills` |
| `opencode` | OpenCode | `opencode.json`; skill in `.agents/skills` | `opencode mcp add`; skill in `~/.agents/skills` |
| `pi` | pi (a skill: pi has no MCP) | skill in `.agents/skills` | skill in `~/.agents/skills` |
| `qwen` | Qwen Code | `.qwen/settings.json`; skill in `.agents/skills` | `qwen mcp add`; skill in `~/.agents/skills` |
| `vibe` | Mistral Vibe | `.vibe/config.toml`; skill in `.agents/skills` | `~/.vibe/config.toml`; skill in `~/.vibe/skills` |
| `vscode` | VS Code (Copilot agent mode) | `.vscode/mcp.json`; skill in `.github/skills` | `code --add-mcp`; skill in `~/.copilot/skills` |
| `zed` | Zed | skill in `.agents/skills` | `~/.config/zed/settings.json`; skill in `~/.agents/skills` |
<!-- harness-table:end -->

The formats follow each harness's documentation as of December 2026 (MiniMax Code's from its
release 0.8.5); the sources are named in each harness's file. Some harnesses need one more
step of yours: Codex and Vibe read a project's configuration only in folders you trust, Amp
asks once to approve a project's servers (`amp mcp approve gtix`), Qwen Code reads `QWEN.md`
rather than `AGENTS.md`, and `devin mcp add` cannot set `GTIX_ACTOR`.

```sh
gtix agents --write
gtix agents --install claude,codex
gtix agents --install found --via skill --user
```

Each harness is one file in `internal/harness`, so supporting another one is a small change
(see [development.md](development.md#adding-a-harness)).

## MCP server

`gtix mcp` serves gtix over the Model Context Protocol (stdio), so agents that take their
tools from MCP servers get gtix as tools: `context` (start here), `next`, `ready`, `show`,
`search`, `list`, `create`, `claim`, `log`, `handoff`, `review`, `approve`, `reject`,
`link`, `sync` and `check`. Each tool runs the gtix command in the directory the server was
started in and answers with its JSON output (see [json.md](json.md)).

To add it by hand:

```sh
claude mcp add gtix --env GTIX_ACTOR=claude-1 -- gtix mcp
```

Other clients take an `mcpServers` entry:
`{"mcpServers":{"gtix":{"command":"gtix","args":["mcp"],"env":{"GTIX_ACTOR":"codex-1"}}}}`.
Give each agent its own `GTIX_ACTOR`, so that claims, logs and reviews say who acted.

Tool calls run without a terminal: a git that needs a passphrase fails with a message instead
of waiting. `--timeout` (default 2m) bounds one call; `--scope`/`-A` apply to every call.

Agents do not delete tickets: `delete` and `restore` are not among the tools, and the monitor
offers neither. Work is finished by closing it; removing tickets (`gtix delete`, also in bulk
with `--closed-before`) is a person's decision, as is bringing one back (`gtix restore`).
