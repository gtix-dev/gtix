# gtix

A git-distributed ticket tracker for humans and AI agents, with a live terminal monitor.
It is a mix of two small tools: the plain-file format of `tk` (one markdown file per ticket)
and the agent workflow of `td` (review, handoffs, typed logs, actors and branches).

![gtix.dev mon: a scoped board, a ticket with its handoff, another team's scope and the insights charts](docs/demo.gif)

<sub>`gtix.dev mon` on a fictional project: bind a branch to a scope, pick the next ticket, open the
board, look at another team, then the insights. Mouse and touch work too; narrow screens and
phones get tabs and cards.</sub>

## Why another one

- **Distributed through git, not a database.** Tickets live on their own branch, `gtix.dev`,
  checked out in a hidden worktree at `.git/gtix.dev`. Every change is a commit, and
  `gtix.dev sync` exchanges commits through `origin`. Every clone, every worktree and every code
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
go install gtix.dev@latest  # Go 1.24 or newer; or: make build (bin/gtix.dev)
cd your-repo && gtix.dev init        # creates (or fetches) the gtix.dev branch
gtix.dev create "Fix the parser" -p P1 -t bug -l parser
gtix.dev mon                         # live dashboard
```

`gtix.dev init --dir PATH` (or `GTIX_DIR=PATH`) uses a plain directory instead: no git, no sync.
(`GTIX_DIR` may also name a checkout of the `gtix.dev` branch, which then commits and syncs as usual.)

gtix runs on Linux and macOS and needs git 2.42 or newer.

## Commands

| Area      | Commands |
|-----------|----------|
| Store     | `init`, `sync`, `import <json>` |
| Tickets   | `create <title>`, `update <id>...` (several: one commit; `--log`, `--add-label`, `--rm-label`, `--branch`), `edit <id>`, `rename <id> <new-id>`, `dep add/rm <id> <dep>...`, `defer`/`undefer <id>...`, `link <id> <commit\|PR\|url>...` |
| Workflow  | `start`, `claim` (sync + start + sync), `stop`, `log <id> <msg> -k kind`, `handoff`, `review`, `approve`, `reject`, `close`, `reopen` |
| Agents    | `context` (your work, its last handoff, what to review, what is next; `--check-handoff` exits 1 when one is due), `agents` (print the instructions for AGENTS.md / CLAUDE.md), `agents --write` (into AGENTS.md and CLAUDE.md, between markers) |
| Queries   | `search <words>` (any status and scope; description and log too), `next`, `ready`, `blocked`, `critical-path`, `approvable`, `list` (`-c` with closed), `show <id>` (`-n 0` whole log, `--full` long entries), `query` (all as JSON) |
| Upkeep    | `check`: what wants fixing, with the commands that fix it; exit 1 when it found something |
| Scopes    | `scope` (show and list), `scope <name>` (bind the branch), `scope --clear`, `update <id> --set-scope <name>`; `--scope <name>` and `-A/--all` on every command |
| Monitor   | `mon` (TUI), `mon --once --width 120` (plain snapshot), `mon --sync 1m` (also pull and push) |

`ready` lists the open tickets whose dependencies are closed, best first; `next` is the first:

1. work that is wanted now; then work put off: labelled `deferred`, `optional`, `later`,
   `someday`, `icebox`, `parked`, `wontfix` or `*-later`, on the ticket or an epic above it;
   last, work still open under a closed epic (probably left behind: moved out of scope or
   forgotten; the warnings name the epic so you can re-parent or close it)
2. priority, raised to the highest priority of the work waiting on it: a P4 that a P1
   depends on ranks as P1 (and is warned about: raise it or drop the dependency)
3. work of an epic or parent in progress before new work
4. the earlier milestone, from labels like `m1` or `lumen-m2`
5. how many tickets finishing it unblocks, then age

`next` says when a ticket was ranked up or is only there because nothing else is ready.
`defer <id> -r why` puts work off (the `deferred` label and a log entry), `undefer` takes it
up again; a note in the log alone does not.

`start` and `handoff` record the code commit checked out (and how many files were
uncommitted); `show` says where work started and how many commits followed on the current
branch. `create` and `update` take `--description-file` / `--acceptance-file` (`-` for
stdin); `update --append` adds to the text instead of replacing it.

`approvable` lists the tickets in review whose tickets below are all closed, deepest first:
approving those can make their parents approvable. `link <id> <commit|#PR|url>` records where
the work is; `show` lists the links, and `approve` notes linked commits that are not on the
current branch yet. `--json` output always has every field (empty lists, `null` for
`closed_at` while open).

The critical path (`critical-path`, the monitor panel, and the Insights forecast with its
finish date) is the longest chain of the wanted work: a chain that only leads to work put
off or left under a closed epic does not set it. Put-off tickets appear on it only when
wanted work waits on them; they are marked, and the warnings name the dependency.

`check` lists the warnings for agents and scripts: work left under a closed epic or parent,
high-priority work waiting on lower-priority or put-off work, in-progress work idle for
longer than `--stale` (72h), references to missing tickets, dependency cycles, and store
files that could not be read. Each comes with the tickets it is about and the commands that
would fix it (`--json`: `kind`, `tickets`, `message`, `fixes`, `safe`). Only the missing
references are marked safe to fix without asking; the rest are decisions for whoever owns
the work. It exits with 1 when it found something, so it can gate a script or CI.

Ids can be abbreviated to any unique prefix or suffix. The reading commands (`list`, `show`,
`ready`, `next`, `query`, ...) take `--json`.

Lifecycle: `open → in_progress → in_review → closed`, with `reject` back to `in_progress`,
`stop` back to `open`, `close` from anywhere (needs a reason) and `reopen`.

Environment: `GTIX_ACTOR` (who acts; default `git config user.name`), `GTIX_DIR`,
`GTIX_DEFER_COMMIT=1` (write changes without committing them; the next commit or sync takes
them all in one commit, as the monitor does),
`GTIX_PREFIX` (id prefix; default: the prefix and length of the store's ids, else `gt-` + 10 hex), `GTIX_SCOPE` (scope; overrides the branch binding).
Give every agent its own `GTIX_ACTOR`, so the log and the board tell them apart. (Two agents
under one name still cannot both win a `claim`: every start draws its own claim token.)
Ids are `<prefix>-` plus 10 random hex digits, so clones that work offline do not collide;
if they ever do, `sync` gives the local ticket a new id instead of merging two tickets into one.

## Scopes: a feature per team

All teams share one plan, so dependencies between features keep working and anybody can
see everything. A **scope** gives each team its own default view of it: a name on tickets
(one per ticket), bound to the code branches the team works on.

```sh
git switch -c rr.master.feature1-base
gtix.dev scope feature1                 # bind this branch; the scope exists once tickets use it
gtix.dev create "Parser" -p P1          # joins feature1
git switch -c rr.master.feature1-parser
gtix.dev next                           # "branch rr.master.feature1-parser joins scope feature1
                                    #  (inherited from rr.master.feature1-base)", then the pick
```

- **Binding is local and never merged.** It lives in the clone's git config
  (`branch.<name>.gtixScope`): never committed, pushed or merged into master; it follows
  `git branch -m` and goes away with `git branch -d`. Teammates bind their own clones to the
  same name; `gtix.dev scope` lists the scopes of the plan with their ticket counts.
- **Automatic for new branches.** An unbound branch inherits the scope of the branch it was
  created from (from the reflogs: `git switch -c`, `git checkout -b`, `git branch x base`,
  `git worktree add -b`) and is bound on first use, so it keeps the scope after the reflog
  expires. When the parent cannot be told (`git branch x` while worktrees on different
  branches share that commit), the branch stays unbound: run `gtix.dev scope <name>` in it.
  `gtix.dev scope --clear` binds a branch to no scope, which also stops inheritance; an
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
  `gtix.dev update <id> --set-scope <name>` moves a ticket.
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
/                            search               s  sync   r  reload   v  layout   ?  help   q  quit
                             (a Found panel lists every match, any status or scope, and every
                             panel is filtered; words all match: text, @person, #label, type:bug, p1)
i                            Insights page (charts and forecast), esc back
c                            recently closed tickets
a / x / R                    approve / reject (asks why) / submit for review the selected ticket
C / O / e                    close (asks why) / reopen / edit it;  y / Y  copy its id / it as markdown
n                            new ticket (under the selected epic), opened to edit with e
A                            in a scope: scope / all scopes (phone: More ▾ → All scopes)
S                            Scopes panel: enter views a scope, b binds the branch to it
```

Approve, submit for review and reopen act at once; reject and close ask for the reason in
the footer first. Changes made in the monitor are written at once but committed together:
approve twenty tickets, press `s`, and they go out as one commit (naming each change) and
one push. The header counts them (`✎ 3 to commit (s)`); without a remote `s` only commits.
Changes left when the monitor quits are committed by the next command or sync. It never lets git ask anything on the terminal it draws on: when git
needs you (a signing key to unlock, a password for `origin`), it fails at once and a popup
says what happened and what to do. Any key or tap closes the popup, and the board is as you
left it. Only `e` hands the terminal over, to your editor, so git may ask there as on the
command line.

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
(auto, tabs, dashboard). `gtix.dev mon --once --width 48 --height 45 [--focus ready]` prints
exactly one such screen.

| Panel         | Shows |
|---------------|-------|
| Ready · next  | open tickets whose dependencies are closed, epics excluded; the first row (▶) is `gtix.dev next`: priority, then how many tickets finishing it unblocks, then age |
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
`gtix.dev mon --once --width 200 --height 54 --focus insights` prints it.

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

Everything named on the page leads on: tap a ticket id in the forecast or the aging chart
to open it (esc comes back to the page), and a person, priority, type or label in the
workload panel to see the board filtered to it (`@ada`, `p1`, `type:bug`, `#ui`). Without a
mouse: `tab` / `shift+tab` jump to the next / previous box, `←` / `→` (or `h` / `l`) move
within it, `enter` acts.

Ids changed in the last two minutes are underlined. The monitor reloads every `--interval`
(2s) and only re-parses files whose size or mtime changed.

## Storage format

```
.git/gtix.dev/             worktree of branch gtix.dev
  README.md                  what the branch is, for anyone browsing it
  .gitattributes             *.jsonl merge=union
  tickets/<id>.md            YAML frontmatter (all fields) + markdown description
  tickets/<id>.jsonl         append-only log: create, status, review, handoff, progress, ...
```

Commits on the `gtix.dev` branch run without the repository's hooks (they guard code, not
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
| `.git/gtix.dev` deleted | checked out again from the `gtix.dev` branch on the next command; other worktrees are untouched |
| the repository moved or copied | the worktree links are repaired inside this repository; a copy gets its own store and never writes into the original |
| `edit` while somebody else changed the ticket | nothing is saved; your edit stays in the temp file |
| two clones created the same id | `sync` gives the local ticket a new id (its log and the references to it follow) and says so; the same ticket imported in both clones is merged |
| a ticket file names another id, or is a symbolic link | it is reported and never read or written through |
| gtix runs from a git hook or alias | the hook's `GIT_DIR`/`GIT_INDEX_FILE` are ignored: only the ticket branch is touched |
| a commit fails during `sync` (signing, a lock) | the rebase is aborted and nothing is lost; the next `sync` retries |
| a change whose commit fails (a signing key not loaded) | the change is saved and the command says so, with how to unlock the key; the next change or `sync` commits it |

## Importing

`gtix.dev import tickets.json` adds tickets with their logs from a JSON array: each element is a
ticket as `gtix.dev query --json` prints it, plus a `log` array of entries. The whole file is
checked first (ids, statuses, types, priorities, scopes, times), and nothing is written when
something is wrong. A ticket whose id exists stops the import; `--skip-existing` skips it.

## Layout

```
main.go             entry point
internal/ticket     model, file format, analysis (ready, next, blocked, critical path, epics)
internal/store      files, locking, log, git worktree, sync and conflict resolution
internal/render     terminal text shared by the CLI and the monitor
internal/monitor    Bubble Tea dashboard and --once snapshot
internal/cli        cobra commands
site                gtix.dev pages (go-import tags), published by the pages workflow
docs                demo.gif for this README (recorded with asciinema, rendered with agg)
```

`make test` runs the tests with the race detector, `make vet` checks vet and gofmt, and
`make cover` measures coverage across packages, including the runs of the program that the
terminal tests start (per package and in total; HTML report in `.cover/index.html`). CI runs
all three and puts the coverage in the run's summary.

Dependencies: cobra, yaml.v3, Charm's bubbletea and lipgloss (and their transitive modules).

## License

MIT; see [LICENSE](LICENSE).
