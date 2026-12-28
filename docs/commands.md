# Commands

[← README](../README.md)

Every gtix command at a glance, how `ready` and `next` rank the work, what `check` reports,
the ticket lifecycle and the environment variables. Scopes, the monitor, sync, import/export
and the agent integration have pages of their own (see the [README](../README.md#documentation)).

## Overview

| Area      | Commands |
|-----------|----------|
| Store     | `init` (`--repo`, `--branch`, `--shared`), `sync` (then what came in for you; `--json`), `status`, `import <file>` (`--from gtix\|github`), `export` (`-f json\|md\|html`, `-o file`) |
| Tickets   | `create <title>`, `update <id>...` (several: one commit; `--log`, `--add-label`, `--rm-label`, `--branch`), `edit <id>`, `rename <id> <new-id>`, `delete <id>... -r why` (one commit; refuses tickets referred to or being worked on unless `--force`; not in the monitor or MCP; `--closed-before 90d [-l label] -r why` instead: the scope's closed tickets closed longer ago (`d`, `w`, or Go's `h`, `m`, `s`; `-A` every scope; one without a known close time is skipped); `--dry-run` lists what would go and what would refuse, without `-r`), `restore <id> [-r why] [--force]` (a deleted ticket and its log back from history, also before the delete was committed; `show` of a deleted id points to it; refuses, without `--force`, an id a live ticket says it was renamed from; when another ticket has the id now, or had it since, it comes back under a new id), `ids [short\|long]` (new ids short or long; short also shortens the store's ids), `dep add/rm <id> <dep>...`, `defer`/`undefer <id>...`, `link <id> <commit\|PR\|url>...` |
| Workflow  | `start`, `claim` (sync + start + sync), `stop`, `log <id> <msg> -k kind`, `handoff`, `review`, `approve`, `reject`, `close`, `reopen` |
| Agents    | `context` (your work, its last handoff, what to review, what is next; `--check-handoff` exits 1 when one is due), `agents` (print the instructions for AGENTS.md / CLAUDE.md), `agents --write` (into AGENTS.md and CLAUDE.md, between markers), `mcp` (an MCP server over stdio) |
| Queries   | `search <words>` (any status and scope; description and log too), `next`, `ready`, `blocked`, `critical-path`, `approvable`, `list` (`-c` with closed), `show <id>` (`-n 0` whole log, `--full` long entries), `query` (all as JSON) |
| Upkeep    | `check`: what wants fixing, with the commands that fix it; exit 1 when it found something |
| Scopes    | `scope` (show and list), `scope <name>` (bind the branch), `scope -` (bind it to the unscoped tickets), `scope --clear`, `update <id> --set-scope <name>`; `--scope <name>` and `-A/--all` on every command |
| Monitor   | `mon` (TUI), `mon --once --width 120` (plain snapshot), `mon --sync 1m` (also pull and push) |
| gtix      | `upgrade`: the latest release, the way gtix was installed (below) |

More: [Scopes](scopes.md), [Monitor](monitor.md), [Sync and status](sync.md),
[Importing and exporting](import-export.md), [Agents](agents.md).

## What to work on: ready and next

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

## Working on a ticket

`start` and `handoff` record the code commit checked out (and how many files were
uncommitted); `show` says where work started and how many commits followed on the current
branch. `create` and `update` take `--description-file` / `--acceptance-file` (`-` for
stdin); `update --append` adds to the text instead of replacing it.

`approvable` lists the tickets in review whose tickets below are all closed, deepest first:
approving those can make their parents approvable. `link <id> <commit|#PR|url>` records where
the work is; `show` lists the links, and `approve` notes linked commits that are not on the
current branch yet. `--json` output always has every field (empty lists, `null` for
`closed_at` while open); the contract is in [json.md](json.md).

## Critical path

The critical path (`critical-path`, the monitor panel, and the Insights forecast with its
finish date) is the longest chain of the wanted work: a chain that only leads to work put
off or left under a closed epic does not set it. Put-off tickets appear on it only when
wanted work waits on them; they are marked, and the warnings name the dependency.

## check

`check` lists the warnings for agents and scripts: work left under a closed epic or parent,
high-priority work waiting on lower-priority or put-off work, in-progress work idle for
longer than `--stale` (72h), references to missing tickets, dependency cycles, and store
files that could not be read. Each comes with the tickets it is about and the commands that
would fix it (`--json`: `kind`, `tickets`, `message`, `fixes`, `safe`). Only the missing
references are marked safe to fix without asking; the rest are decisions for whoever owns
the work. It exits with 1 when it found something, so it can gate a script or CI.

## Ids and lifecycle

Ids can be abbreviated to any unique prefix or suffix. `gtix ids` says how new ids are made;
`gtix ids short` switches the store to short ids for every clone: new ids get 4 hex digits
(one more each time the tickets reach 1/100 of the ids of that length), and the ids the store
has are shortened at once to the fewest digits at which none clash (`gt-1a2b3c4d5e` becomes
`gt-1a2b`), after a sync and a question (`--yes` skips it; `--dry-run` shows the plan for the store as it is here, without a sync); other clones need this gtix
version or a newer one to sync afterwards. `gtix ids long` switches back for new ids, without
renaming. The switch
is not for a store in `GTIX_DIR` or a plain directory; a `GTIX_DIR` checkout of a store with
short ids makes short ones too. An id a ticket had before `gtix rename` (or `ids short`)
still works in every command (and the MCP tools): it acts on the renamed ticket and says so on
stderr (`gtix: gt-1a2b3c4d5e was renamed to gt-1a2b`), so agents and notes keep their old ids;
an id two tickets were renamed from, one also deleted later, or one that is part of another
ticket's id, is named rather than guessed.
Once the renamed ticket is deleted, `show` and `restore` still find it by any id it had; of
several deleted tickets that had the id, the last one deleted under it, and the others are
named (which was last is not known of those deleted between two syncs that sync made one commit of).
`gtix sync` follows renames made in another clone: local changes to a renamed ticket, or to
tickets that refer to it, move to the new id (the local commits then become one commit). The
reading commands (`list`, `show`, `ready`, `next`, `query`, ...) take `--json`.

Lifecycle: `open → in_progress → in_review → closed`, with `reject` back to `in_progress`,
`stop` back to `open`, `close` from anywhere (needs a reason) and `reopen`. The implementer
cannot approve their own work unless they say `--self-review` and give a reason.

## Upgrading

`gtix upgrade` asks the Go module proxy for the latest release and installs it the way this
gtix was installed. It never installs an older release than the one running.

- A binary from a GitHub release (built with trimmed paths from the release's tag) is
  replaced. The new release's `checksums.txt` must carry the maintainer's SSH signature
  (checked against the public key built into gtix), the archive for this system must match its
  line there, and only the file `gtix` is taken from it. It is written next to the old binary
  and renamed over it, so the old one stays whole until the new one is complete. A release
  that is not signed yet is not installed: try again later.
- A gtix built with `go install` is built again: `go install gtix.dev/gtix@<version>` into the
  same folder (the Go checksum database vouches for the source).
- Homebrew and other builds are told what to run.

gtix running elsewhere, such as an open monitor, keeps its version until restarted. The daily
check that tells of a new release ([README](../README.md#staying-up-to-date)) runs in the
background after a command run in a terminal, at most once a day; it is off for `--json`,
without a terminal, with `CI` set, for development builds, and with
`git config gtix.updateCheck false` or `GTIX_NO_UPDATE_CHECK=1`. Its cache is
`~/.cache/gtix/update.json` (macOS: `~/Library/Caches/gtix`). The monitor's Settings switch it
at once; a change to `gtix.updateCheck` by hand takes effect at the next day's check.

## Environment

`GTIX_ACTOR` (who acts; default `git config user.name`), `GTIX_DIR`,
`GTIX_REPO` / `GTIX_BRANCH` (where `init` puts the tickets),
`GTIX_DEFER_COMMIT=1` (write changes without committing them; the next commit or sync takes
them all in one commit, as the monitor does),
`GTIX_PREFIX` (id prefix; default: the prefix and length of the store's ids, else `gt-` + 10 hex), `GTIX_SCOPE` (scope; overrides the branch binding),
`GTIX_INVERT_SCROLL=1` (the monitor's `--invert-scroll`), `GTIX_NO_UPDATE_CHECK=1` (no daily
update check; also git config `gtix.updateCheck false`). `git config gtix.squash false` has
`sync` push each change's commit rather than one for all the changes not on origin yet
([storage.md](storage.md#the-ticket-branch-default)). The monitor's settings are in git config
`gtix.monitor.*` ([monitor.md](monitor.md#settings)).

Give every agent its own `GTIX_ACTOR`, so the log and the board tell them apart. (Two agents
under one name still cannot both win a `claim`: every start draws its own claim token.)
Ids are `<prefix>-` plus random hex digits, as many as the store's ids have (10 in a new store), or
few with short ids on, so clones that work offline rarely collide;
if they ever do, `sync` gives the local ticket a new id instead of merging two tickets into one.
