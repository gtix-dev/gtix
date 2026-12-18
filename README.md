# rrplan

A git-distributed ticket tracker for humans and AI agents, with a live terminal monitor.
It is a mix of two small tools: the plain-file format of `tk` (one markdown file per ticket)
and the agent workflow of `td` (review, handoffs, typed logs, actors and branches).

## Why another one

- **Distributed through git, not a database.** Tickets live on their own branch, `rrplan`,
  checked out in a hidden worktree at `.git/rrplan`. Every change is a commit, and
  `rrplan sync` exchanges commits through `origin`. Every clone, every worktree and every code
  branch sees the same tickets, and code diffs never contain ticket churn.
- **Merges without conflicts where it matters.** Each ticket's log is an append-only JSONL file
  merged by git's `union` driver, so concurrent notes from different clones never conflict.
  When two clones edit the same ticket file, sync keeps the version with the newer `updated`
  time and keeps both sides of the log.
- **Made for agents.** `next`, `ready`, `claim`, `handoff` and `--json` everywhere. The
  implementer cannot approve their own work unless they say `--self-review`.
- **A monitor you can leave open** next to your agents: what is next, who works on what branch,
  what waits for review, the critical path, blocked work, epic progress and live activity.

## Install and start

```sh
make build                       # bin/rrplan
cd your-repo && rrplan init      # creates (or fetches) the rrplan branch
rrplan create "Fix the parser" -p P1 -t bug -l parser
rrplan mon                       # live dashboard
```

`rrplan init --dir PATH` (or `RRPLAN_DIR=PATH`) uses a plain directory instead: no git, no sync.

## Commands

| Area      | Commands |
|-----------|----------|
| Store     | `init`, `sync`, `import <json>` |
| Tickets   | `create <title>`, `update <id>`, `edit <id>`, `dep add/rm <id> <dep>...` |
| Workflow  | `start`, `claim` (sync + start + sync), `stop`, `log <id> <msg> -k kind`, `handoff`, `review`, `approve`, `reject`, `close`, `reopen` |
| Queries   | `next`, `ready`, `blocked`, `critical-path`, `list`, `show <id>`, `query` (all as JSON) |
| Monitor   | `mon` (TUI), `mon --once --width 120` (plain snapshot), `mon --sync 1m` (also pull and push) |

Ids can be abbreviated to any unique prefix or suffix. Every command takes `--json`.

Lifecycle: `open → in_progress → in_review → closed`, with `reject` back to `in_progress`,
`stop` back to `open`, `close` from anywhere (needs a reason) and `reopen`.

Environment: `RRPLAN_ACTOR` (who acts; default `git config user.name`), `RRPLAN_DIR`,
`RRPLAN_PREFIX` (id prefix; default `rp`). Ids are `<prefix>-` plus 10 random hex digits, so clones
that work offline do not collide; if they ever do, `sync` stops with an error instead of
merging two tickets into one.

## Monitor

```
tab / shift+tab, [ / ]       panels (tabs)        1..9            jump to a panel
j / k, ↑ / ↓                 one row              g / G           first / last
ctrl+d / ctrl+u (d / u)      half page            pgdn / pgup, f / b, space   page
enter                        open                 esc             back / clear filter
/                            filter every panel   s  sync   r  reload   v  layout   ?  help   q  quit
```

The keys follow lazygit, gh-dash, taskwarrior-tui and the Bubbles list/table/viewport. The
wheel (a swipe on touch terminals) scrolls the content — 2 rows on the dashboard, 1 card on a
phone, 3 lines in a ticket — and the selection keeps a margin of context from the edge
(lazygit's scrollOffMargin).

On a phone or any terminal under 110×30 the monitor switches to tabs: one panel at full
height, rows as cards with the title wrapped, the primary panels **Now** (in progress),
**Review** and **Next** as tabs, and **More ▾** for the rest. Tap a tab, a card or a menu entry to open it, and swipe to scroll (`--invert-scroll` or
`RRPLAN_INVERT_SCROLL=1` if your terminal sends the opposite direction). The footer labels are
buttons. In a ticket, tap a parent, dependency, blocked ticket or child to open it, and `[◀ …]`
to go back. `v` cycles the layout
(auto, tabs, dashboard). `rrplan mon --once --width 48 --height 45 [--focus ready]` prints
exactly one such screen.

| Panel         | Shows |
|---------------|-------|
| Ready · next  | open tickets whose dependencies are closed, epics excluded; the first row (▶) is `rrplan next`: priority, then how many tickets finishing it unblocks, then age |
| In progress   | assignee, branch, time since the last activity; idle longer than `--stale` (72h) is warned |
| In review     | tickets waiting for a reviewer |
| Critical path | the longest chain of unresolved dependencies, first step first, plus the tickets that unblock the most |
| Blocked       | each blocked ticket with the unresolved tickets it waits on |
| Epics         | progress over all descendants of every open epic or parent ticket |
| Activity      | the newest log entries across all tickets and clones |
| Warnings      | missing references, dependency cycles, stale work, unreadable files |

Ids changed in the last two minutes are underlined. The monitor reloads every `--interval`
(2s) and only re-parses files whose size or mtime changed.

## Storage format

```
.git/rrplan/                 worktree of branch rrplan
  .gitattributes             *.jsonl merge=union
  tickets/<id>.md            YAML frontmatter (all fields) + markdown description
  tickets/<id>.jsonl         append-only log: create, status, review, handoff, progress, ...
```

Commits on the `rrplan` branch run without the repository's hooks (they guard code, not
tickets); your signing configuration applies as usual.

## Importing from td

```sh
python3 -I tools/td2rrplan.py path/to/.todos/issues.db > td.json   # opens the db read-only
rrplan import td.json
```

Issues, dependencies, parents, labels, logs, comments, handoffs and reviews are carried over;
td ids are kept. See the script header for the mapping.

## Layout

```
cmd/rrplan          entry point
internal/ticket     model, file format, analysis (ready, next, blocked, critical path, epics)
internal/store      files, locking, log, git worktree, sync and conflict resolution
internal/render     terminal text shared by the CLI and the monitor
internal/monitor    Bubble Tea dashboard and --once snapshot
internal/cli        cobra commands
tools/td2rrplan.py  td importer
```

Dependencies: cobra, yaml.v3, Charm's bubbletea and lipgloss (and their transitive modules).
