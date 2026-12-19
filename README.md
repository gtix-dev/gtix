# gtix

A git-distributed ticket tracker for humans and AI agents, with a live terminal monitor.
It is a mix of two small tools: the plain-file format of `tk` (one markdown file per ticket)
and the agent workflow of `td` (review, handoffs, typed logs, actors and branches).

```text
gtix lumen · branch gtix  ◇ no scope · gtix scope <name>  no remote                                             12:30:05
○ open 15  ● in progress 4  ◎ in review 2  ✓ closed 21   ▶ ready 6  ⟵ blocked 6   ██████████░░░░░░░░░░ 50%
╭──────────────────────────────────────────────────────────╮╭──────────────────────────────────────────────────────────╮
│Ready (6) · ▶ next                                        ││Scopes (3) · enter view · b bind branch                   │
│▶ P1 ○ lm-4fd0653c4f Cancel running queries unblocks 1    ││  ingest     ████░░  69% ○2 ●1 ◎1 ✓9 ▶1 · 5h              │
│  P2 ○ lm-b03592806e Result cache for repeated queries    ││  search     ██░░░░  42% ○9 ●2 ◎1 ✓9 ▶5 · ⟵3 · 8h         │
│  P3 ○ lm-9a5a73541e Drop duplicate lines after agent res…││  (unscoped) ██░░░░  37% ○4 ●1 ◎0 ✓3 ⟵3 · 24h             │
│  P3 ○ lm-aab90dfe8c Shareable query links                │╰──────────────────────────────────────────────────────────╯
│  P3 ○ lm-f7c1380a0d EXPLAIN for queries                  │╭──────────────────────────────────────────────────────────╮
│  P4 ○ lm-3d09ba4476 Dark mode                            ││Critical path (4)                                         │
╰──────────────────────────────────────────────────────────╯│ 1. P1 ● lm-9f0d66272a Relevance ranking for free text    │
╭──────────────────────────────────────────────────────────╮│ 2. P1 ○ lm-98aadb3708 Live tail of matching lines        │
│In progress (4)                                           ││ 3. P1 ○ lm-5dbc716c46 Load test: 50k lines/s             │
│P1 ● lm-9f0d66272a Relevance ranking for free text 8h @cl…││ 4. P1 ○ lm-5e9b60f691 Tag v1.0.0                         │
│P2 ● lm-5671484331 Histogram of matches over time 2d @ada…││most unblocking:                                          │
│P2 ● lm-71ab8b6afb User guide 41h @lin ⎇ main-docs        ││… +5 more                                                 │
│P2 ● lm-dd33a084ba Ship cold segments to S3 5h @codex ⎇ i…│╰──────────────────────────────────────────────────────────╯
╰──────────────────────────────────────────────────────────╯╭──────────────────────────────────────────────────────────╮
╭──────────────────────────────────────────────────────────╮│Blocked (6)                                               │
│In review (2)                                             ││P0 ○ lm-174b35fe93 OOM on wide aggregations ⟵ lm-df785a4e…│
│P2 ◎ lm-df785a4e53 count/avg/percentile aggregations 36h …││P1 ○ lm-98aadb3708 Live tail of matching lines ⟵ lm-9f0d6…│
│P2 ◎ lm-ba1e095825 Join multi-line stack traces 24h @clau…││P1 ○ lm-5dbc716c46 Load test: 50k lines/s ⟵ lm-98aadb3708…│
╰──────────────────────────────────────────────────────────╯│P1 ○ lm-5e9b60f691 Tag v1.0.0 ⟵ lm-5dbc716c46 lm-2b8380dc…│
                                                            │P2 ● lm-5671484331 Histogram of matches over time ⟵ lm-df…│
                                                            │P2 ○ lm-2b8380dc84 Helm chart ⟵ lm-dd33a084ba             │
                                                            ╰──────────────────────────────────────────────────────────╯
                                                            ╭──────────────────────────────────────────────────────────╮
                                                            │Epics (4)                                                 │
                                                            │███████░░░  72% 8/11 ●1 ◎1 lm-ae71c140cc Ingest pipeline  │
                                                            │█████░░░░░  50% 6/12 ●1 ◎1 lm-6479751b88 Query engine     │
                                                            │███░░░░░░░  33% 2/6 ●1 lm-c31a470325 Release 1.0          │
                                                            │█████░░░░░  50% 3/6 ●1 lm-0bf9666b8a Web UI               │
                                                            ╰──────────────────────────────────────────────────────────╯
╭──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╮
│Activity                                                                                                              │
│  5h lm-dd33a084ba @codex handoff done 1 · remaining 2 · decisions 1 · uncertain 1                                    │
│  8h lm-9f0d66272a @claude handoff done 2 · remaining 2 · decisions 1 · uncertain 0                                   │
│ 16h lm-dd33a084ba @codex progress multipart for segments over 64 MB                                                  │
│ 20h lm-9f0d66272a @claude progress benchmark: p95 38 ms on 2 GB                                                      │
│ 24h lm-0612bcf5b1 @claude review approved                                                                            │
│ 24h lm-0612bcf5b1 @claude status in_review → closed                                                                  │
│… +44 more                                                                                                            │
╰──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╯
[i insights] [/ filter] [s sync] [r reload] [? help] [q quit] tap: open · wheel: scroll · tab/j/k/enter
```

<sub>`gtix mon` on a fictional project, 120 columns. Colors, mouse and touch in the real terminal;
on narrow screens and phones it switches to tabs and cards.</sub>

## Why another one

- **Distributed through git, not a database.** Tickets live on their own branch, `gtix`,
  checked out in a hidden worktree at `.git/gtix`. Every change is a commit, and
  `gtix sync` exchanges commits through `origin`. Every clone, every worktree and every code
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
go install gtix.dev/gtix/cmd/gtix@latest   # Go 1.24 or newer; or: make build (bin/gtix)
cd your-repo && gtix init        # creates (or fetches) the gtix branch
gtix create "Fix the parser" -p P1 -t bug -l parser
gtix mon                         # live dashboard
```

`gtix init --dir PATH` (or `GTIX_DIR=PATH`) uses a plain directory instead: no git, no sync.

gtix runs on Linux and macOS and needs git 2.42 or newer.

## Commands

| Area      | Commands |
|-----------|----------|
| Store     | `init`, `sync`, `import <json>` |
| Tickets   | `create <title>`, `update <id>`, `edit <id>`, `dep add/rm <id> <dep>...` |
| Workflow  | `start`, `claim` (sync + start + sync), `stop`, `log <id> <msg> -k kind`, `handoff`, `review`, `approve`, `reject`, `close`, `reopen` |
| Queries   | `next`, `ready`, `blocked`, `critical-path`, `list` (`-c` with closed), `show <id>`, `query` (all as JSON) |
| Scopes    | `scope` (show and list), `scope <name>` (bind the branch), `scope --clear`, `update <id> --set-scope <name>`; `--scope <name>` and `-A/--all` on every command |
| Monitor   | `mon` (TUI), `mon --once --width 120` (plain snapshot), `mon --sync 1m` (also pull and push) |
| Agents    | `agents` (print the instructions), `agents --write` (into AGENTS.md and CLAUDE.md, between markers) |

Ids can be abbreviated to any unique prefix or suffix. Every command takes `--json`.

Lifecycle: `open → in_progress → in_review → closed`, with `reject` back to `in_progress`,
`stop` back to `open`, `close` from anywhere (needs a reason) and `reopen`.

Environment: `GTIX_ACTOR` (who acts; default `git config user.name`), `GTIX_DIR`,
`GTIX_PREFIX` (id prefix; default `gt`), `GTIX_SCOPE` (scope; overrides the branch binding). Ids are `<prefix>-` plus 10 random hex digits, so clones
that work offline do not collide; if they ever do, `sync` stops with an error instead of
merging two tickets into one.

## Scopes: a feature per team

All teams share one plan, so dependencies between features keep working and anybody can
see everything. A **scope** gives each team its own default view of it: a name on tickets
(one per ticket), bound to the code branches the team works on.

```sh
git switch -c rr.master.feature1-base
gtix scope feature1                 # bind this branch; the scope exists once tickets use it
gtix create "Parser" -p P1          # joins feature1
git switch -c rr.master.feature1-parser
gtix next                           # "branch rr.master.feature1-parser joins scope feature1
                                    #  (inherited from rr.master.feature1-base)", then the pick
```

- **Binding is local and never merged.** It lives in the clone's git config
  (`branch.<name>.gtixScope`): never committed, pushed or merged into master; it follows
  `git branch -m` and goes away with `git branch -d`. Teammates bind their own clones to the
  same name; `gtix scope` lists the scopes of the plan with their ticket counts.
- **Automatic for new branches.** An unbound branch inherits the scope of the branch it was
  created from (from the reflogs: `git switch -c`, `git checkout -b`, `git branch x base`,
  `git worktree add -b`) and is bound on first use, so it keeps the scope after the reflog
  expires. When the parent cannot be told (`git branch x` while worktrees on different
  branches share that commit), the branch stays unbound: run `gtix scope <name>` in it.
  `gtix scope --clear` binds a branch to no scope, which also stops inheritance; an
  unbound branch with no scoped parent (like `main`) shows every ticket.
- **In a scope** `list`, `ready`, `next`, `blocked`, `critical-path`, `query`, `mon` and the
  Insights page show its tickets only. Unscoped tickets and other scopes need `-A/--all`.
  New tickets join the scope; a child of a scoped parent joins the parent's scope.
- **Filtered view, whole-plan analysis.** Readiness, dependencies and chains are always
  computed over every ticket: a ticket waiting on another team's work is not ready, and
  `next` never offers it. Tickets of other scopes appear where they matter, dimmed and
  tagged `◇feature2`: as dependencies in Blocked and in a ticket's relations, as steps of
  the critical path and the forecast, and in the **Boundary** panel (*we wait on* / *waiting
  on us*). `blocked` on the command line lists both directions too.
- `--scope <name>` (or `GTIX_SCOPE`) works in another scope for one command without
  touching the binding (`--scope -` selects the unscoped tickets);
  `gtix update <id> --set-scope <name>` moves a ticket.
- **The Scopes panel** of the monitor (`S`, or More ▾ → Scopes) lists every scope like
  lazygit lists branches: progress, ○●◎✓ counts, ready ▶ and blocked ⟵ tickets, how many of
  its tickets block us or wait on us, and the local branches bound to it. `enter` (or a tap)
  views a scope for this session without touching any binding — the header then says
  `viewing, branch ◇feature1` and `↩ branch scope` goes back; `b` binds the checked-out branch
  to the selected scope. `◇ All tickets` and `(unscoped)` are there too, the latter to sort
  unscoped tickets into scopes.

## Monitor

```
tab / shift+tab, [ / ]       panels (tabs)        1..9            jump to a panel
j / k, ↑ / ↓                 one row              g / G           first / last
ctrl+d / ctrl+u (d / u)      half page            pgdn / pgup, f / b, space   page
enter                        open                 esc             back / clear filter
/                            filter every panel   s  sync   r  reload   v  layout   ?  help   q  quit
i                            Insights page (charts and forecast), esc back
a                            in a scope: scope / all scopes (phone: More ▾ → All scopes)
S                            Scopes panel: enter views a scope, b binds the branch to it
```

The keys follow lazygit, gh-dash, taskwarrior-tui and the Bubbles list/table/viewport. The
wheel (a swipe on touch terminals) scrolls the content — 2 rows on the dashboard, 1 card on a
phone, 3 lines in a ticket — and the selection keeps a margin of context from the edge
(lazygit's scrollOffMargin).

On a phone or any terminal under 110×30 the monitor switches to tabs: one panel at full
height, rows as cards with the title wrapped, the primary panels **Now** (in progress),
**Review** and **Next** as tabs, and **More ▾** for the rest. Tap a tab, a card or a menu entry to open it, and swipe to scroll (`--invert-scroll` or
`GTIX_INVERT_SCROLL=1` if your terminal sends the opposite direction). The footer labels are
buttons. In a ticket, tap a parent, dependency, blocked ticket or child to open it, and `[◀ …]`
to go back. `v` cycles the layout
(auto, tabs, dashboard). `gtix mon --once --width 48 --height 45 [--focus ready]` prints
exactly one such screen.

| Panel         | Shows |
|---------------|-------|
| Ready · next  | open tickets whose dependencies are closed, epics excluded; the first row (▶) is `gtix next`: priority, then how many tickets finishing it unblocks, then age |
| In progress   | assignee, branch, time since the last activity; idle longer than `--stale` (72h) is warned |
| In review     | tickets waiting for a reviewer |
| Critical path | the longest chain of unresolved dependencies, first step first, plus the tickets that unblock the most |
| Blocked       | each blocked ticket with the unresolved tickets it waits on |
| Epics         | progress over all descendants of every open epic or parent ticket |
| Activity      | the newest log entries across all tickets and clones |
| Warnings      | missing references, dependency cycles, stale work, unreadable files |
| Boundary      | in a scope: other scopes' tickets we wait on, and theirs waiting on ours |
| Scopes        | every scope with progress, counts, cross-scope dependencies and bound branches; switch or bind from here |

The header shows the scope: `◇ feature1 · 42 of 635 · a: all`, or a hint when the branch
is not bound.

### Insights

`i` (on a phone: **More ▾ → Insights**, or the `i stats` button) opens a scrollable page of
charts drawn from the ticket history: the creation and close times plus every logged status
change. On wide terminals (≥120 columns) the panels sit in two columns.
`gtix mon --once --width 200 --height 54 --focus insights` prints it.

```text
gtix lumen · branch gtix  ◇ no scope · gtix scope <name>  no remote                                             12:30:05
○ open 15  ● in progress 4  ◎ in review 2  ✓ closed 21   ▶ ready 6  ⟵ blocked 6   ██████████░░░░░░░░░░ 50%
7d 7 closed 4 created · 30d 16 closed 30 created · reopened 0 · rejected 0 (30d) · WIP 6
╭──────────────────────────────────────────────────────────╮╭──────────────────────────────────────────────────────────╮
│Burn-down · remaining work per day                        ││Throughput · per week                                     │
│24┤                                            ▃███▅▅▅▅▃  ││10┤                                                █      │
│  ┤                                          ▃▅███████████││  ┤                                                █      │
│  ┤                                       ▃▅██████████████││  ┤                                    ▅     ▅  ▅  █      │
│  ┤                                    ▃▅█████████████████││  ┤                                    █  ▆  █  █  █      │
│  ┤                                ▃ ▅████████████████████││  ┤                                    █  █▂ █▂ █  ██  █  │
│  ┤                     ▃▃▃   ▅▅██████████████████████████││  ┤                                    █▃ ██ ██ █  ██ ▃█  │
│  ┤              ▃▃▅ ▃████████████████████████████████████││  ┤                                 ▅  ██ ██ ██ █  ██ ██  │
│ 0┤             ▅█████████████████████████████████████████││ 0┤                                 █  ██ ██ ██ █  ██ ██  │
│   10-26                    11-22                    today││   08-17                                           this wk│
│21 remaining · 14d 14 created 10 closed · backlog grows 0…││■ created  ■ closed · 4-week avg 6.8 created, 3.5 closed …│
╰──────────────────────────────────────────────────────────╯╰──────────────────────────────────────────────────────────╯
╭──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╮
│Critical path · forecast                                                                                              │
│● lm-9f0d66272a Relevance ranking for free …       ▓▓▓▓▓▓▓██████████                                                  │
│○ lm-98aadb3708 Live tail of matching lines               │        ██████████████████                                 │
│○ lm-5dbc716c46 Load test: 50k lines/s                    │                         █████████████████                 │
│○ lm-5e9b60f691 Tag v1.0.0                                │                                         ██████████████████│
│◎ lm-df785a4e53 count/avg/percentile aggreg… ▓▓▓▓▓▓▓▓▓▓▓▓▓█████                                                       │
│◎ lm-ba1e095825 Join multi-line stack traces     ▓▓▓▓▓▓▓▓▓████████                                                    │
│● lm-5671484331 Histogram of matches over t…        ▓▓▓▓▓▓███████████                                                 │
│● lm-dd33a084ba Ship cold segments to S3             ▓▓▓▓▓█████████████                                               │
│● lm-71ab8b6afb User guide                            ▓▓▓▓██████████████                                              │
│○ lm-4fd0653c4f Cancel running queries                    █████████████████                                           │
│○ lm-9a5a73541e Drop duplicate lines after …              █████████████████                                           │
│○ lm-174b35fe93 OOM on wide aggregations                  │   █████████████████                                       │
│○ lm-2b8380dc84 Helm chart                                │           █████████████████                               │
│                                             12-13       now                                                     01-16│
│█ critical chain (sets the finish) · earliest finish 2027-01-16 (28d) · estimate: median lead time per type (task 7d)…│
╰──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╯
╭──────────────────────────────────────────────────────────╮╭──────────────────────────────────────────────────────────╮
│Cumulative flow                                           ││Lead & cycle time                                         │
│42┤                                                ▄▄█████││lead  p50 7d  p85 18d  p95 21d  n=21                      │
│  ┤                                             ▄█████████││cycle p50 3d  p85 6d  p95 7d  n=21                        │
│  ┤                                          ▄▄███████████││review p50 23h  p85 27h  p95 33h  n=21                    │
│  ┤                                       ▄▄███████████▄▄▄││                                                          │
│  ┤                                   ▄▄████████████████▄▄││< 1d                                                 0    │
│  ┤                              ▄▄▄████████████▄▄▄█▄▄▄███││1–3d                                                 0    │
│  ┤                           ▄███████████████████▄███████││3–7d  ██████████████████████████████████████████████ 10   │
│  ┤                     ▄▄▄███▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄█████████████││1–2w  █████████████▊                                 3    │
│  ┤                 ▄▄█▄▄▄▄▄▄▄▄███████████████████████████││2–4w  ████████████████████████████████████▊          8    │
│ 0┤             ▄██▄▄▄▄▄██████████████████████████████████││> 4w                                                 0    │
│   10-26                                             today││lead time of closed tickets · cycle starts at the first i…│
│■ done in window  ■ review  ■ in progress  ■ open         ││                                                          │
╰──────────────────────────────────────────────────────────╯╰──────────────────────────────────────────────────────────╯
╭──────────────────────────────────────────────────────────╮╭──────────────────────────────────────────────────────────╮
│Aging work in progress                                    ││Workload & open mix                                       │
│◎ lm-df785a4e53 ████████████████   6d @lin                ││workload ■ in progress  ■ review                          │
│◎ lm-ba1e095825 ███████████        4d @claude             ││claude         ████████████████████████████████████ 2     │
│● lm-9f0d66272a ████████▍          3d @claude             ││lin            ████████████████████████████████████ 2     │
│● lm-5671484331 ███████▌           2d @ada                ││ada            ██████████████████ 1                       │
│● lm-dd33a084ba █████▎             2d @codex              ││codex          ██████████████████ 1                       │
│● lm-71ab8b6afb ████▍             41h @lin                ││open by priority                                          │
│green < p50 3d · yellow < p85 6d · red beyond             ││P0             ████▌                                1     │
│                                                          ││P1             ████████████████████████████████████ 8     │
│                                                          ││P2             ████████████████████████████████████ 8     │
│                                                          ││P3             █████████████▌                       3     │
│                                                          ││P4             ████▌                                1     │
│                                                          ││open by type                                              │
│                                                          ││task           ████████████████████████████████████ 13    │
│                                                          ││epic           ███████████▏                         4     │
│                                                          ││chore          ████████▎                            3     │
│                                                          ││bug            ██▊                                  1     │
│                                                          ││open by label                                             │
│                                                          ││ui             ████████████████████████████████████ 3     │
│                                                          ││docs           ████████████                         1     │
╰──────────────────────────────────────────────────────────╯╰──────────────────────────────────────────────────────────╯
[◀ board] [▲] [▼] insights · 1-69/69
```

| Chart                  | Shows |
|------------------------|-------|
| Burn-down              | unfinished tickets at the end of each of the last 90 days, and when the backlog empties at the net closing rate of the last 14 days |
| Throughput             | created vs closed per week over 26 weeks, with 4-week averages |
| Critical path forecast | a Gantt of every unresolved dependency chain, critical path first: a ticket starts when its dependencies end and lasts the median lead time of its type; work in progress is drawn from when it started. No capacity limit, so it is the earliest finish |
| Cumulative flow        | done (within the window), in review, in progress and open per day, stacked; widening bands show where work piles up |
| Lead & cycle time      | p50/p85/p95 of created→closed (lead), first in_progress→closed (cycle) and time spent in review, plus a lead time histogram |
| Aging WIP              | how long each in-progress or in-review ticket has been under way, green/yellow/red against the p50/p85 cycle time |
| Workload & open mix    | in-progress and in-review tickets per assignee; open tickets by priority, type and label |

The summary line adds created and closed counts over 7 and 30 days, reopened tickets and
rejected reviews.

Ids changed in the last two minutes are underlined. The monitor reloads every `--interval`
(2s) and only re-parses files whose size or mtime changed.

## Storage format

```
.git/gtix/                 worktree of branch gtix
  .gitattributes             *.jsonl merge=union
  tickets/<id>.md            YAML frontmatter (all fields) + markdown description
  tickets/<id>.jsonl         append-only log: create, status, review, handoff, progress, ...
```

Commits on the `gtix` branch run without the repository's hooks (they guard code, not
tickets); your signing configuration applies as usual.

### Recovery

gtix repairs what a crash or a hand edit leaves behind, says so on stderr (in the monitor:
in the footer), and never guesses where data could be lost. It cleans up git state only after
its own crash: while it changes the store it keeps a marker in the worktree's git directory,
and a rebase or lock found without that marker is somebody's own git work, which gtix
leaves alone (and refuses to change tickets until the rebase is finished). Stores in
`GTIX_DIR` are never cleaned up.

| Left behind | What happens |
|-------------|--------------|
| a sync killed in the middle of a rebase | the rebase is aborted before the next change or sync; if that fails, nothing is changed |
| git lock files (`index.lock`, `HEAD.lock`, the branch's ref lock) left by a crashed gtix | removed when older than a minute (a fresh one may belong to a running git: the change fails, and is retried later) |
| files written but not committed | committed by the next change or sync |
| a log line cut short, or not JSON | skipped and reported as a warning; the next entry is written on a line of its own |
| a ticket file that does not parse (conflict markers, bad YAML) | skipped and listed under Warnings; `show` names the error |
| `.git/gtix` deleted | checked out again from the `gtix` branch on the next command; other worktrees are untouched |
| the repository moved or copied | the worktree links are repaired inside this repository; a copy gets its own store and never writes into the original |
| `edit` while somebody else changed the ticket | nothing is saved; your edit stays in the temp file |
| two clones created the same id | `sync` stops instead of merging two tickets into one |

## Importing

`gtix import tickets.json` adds tickets with their logs from a JSON array: each element is a
ticket as `gtix query --json` prints it, plus a `log` array of entries. Tickets whose id
exists already are skipped.

## Layout

```
cmd/gtix            entry point
internal/ticket     model, file format, analysis (ready, next, blocked, critical path, epics)
internal/store      files, locking, log, git worktree, sync and conflict resolution
internal/render     terminal text shared by the CLI and the monitor
internal/monitor    Bubble Tea dashboard and --once snapshot
internal/cli        cobra commands
site                gtix.dev pages (go-import tags), published by the pages workflow
```

Dependencies: cobra, yaml.v3, Charm's bubbletea and lipgloss (and their transitive modules).

## License

MIT; see [LICENSE](LICENSE).
