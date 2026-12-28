# gtix storage format, versions 1 and 2

This document describes how gtix keeps tickets on disk and in git, precisely enough to
write a tool that reads and writes the same stores. Everything here is taken from the code;
the Go names in brackets say where to look (`internal/store`, `internal/ticket`).

The format version is **1** (`store.DefaultFormat`), or **2** (`store.ShortFormat`) once `gtix
ids short` shortened the store's ids; the newest this gtix knows is 2 (`store.FormatVersion`). The JSON that the commands print with
`--json` is a separate contract, described in [json.md](json.md).

## 1. Where the store lives

A store is a directory with a `tickets/` subdirectory. There are three kinds.

### 1.1 A branch of the code repository (the default)

The tickets are on a branch of the code repository that shares no history with the code
(an orphan branch). gtix checks that branch out as a linked worktree inside the
repository's git directory (`git rev-parse --git-common-dir`), so the code's working tree
never shows it:

| branch | worktree | when |
|---|---|---|
| `gtix` (`store.DefaultBranch`) | `.git/gtix` | stores created by current versions |
| `gtix.dev` (`store.LegacyBranch`) | `.git/gtix.dev` | stores created by earlier versions; still used as they are |
| any branch set with `gtix.branch` | `.git/gtix` | configured (see 1.4) |

How the directory is found (`store.Open`, `storeDir`): `.git/gtix.dev` is used when it has
a `tickets/` directory and `.git/gtix` does not; otherwise `.git/gtix`. If the directory is
missing but the clone's config names a central repository, or a ticket branch (configured,
`gtix`, or `gtix.dev`, in that order) exists locally, gtix creates the worktree again on
its own. A clone without that config, without a `.gtix` and without either branch locally,
which is how a fresh clone starts, does the same from `origin/gtix` or else `origin/gtix.dev`
when the clone has it (`branchOnOrigin`: refs already fetched, no network). With a `.gtix`
it stops and says to run `gtix init`, the only command that reads that file.

`gtix init` without configuration takes the branch that already exists locally or on
`origin`, `gtix` before `gtix.dev`, and creates an orphan `gtix` when neither exists
(`initBranch`). Sync exchanges the branch with the code repository's `origin`
(`store.Remote`).

### 1.2 A central repository

With `gtix.repo` set, the tickets live on a branch (`gtix.branch`, default `gtix`) of
another repository. `.git/gtix` is then a standalone clone (its own `.git` directory, remote
`origin` = the central repository), not a worktree, so no ticket ref ever exists in the
code repository and `git push --all` / `--mirror` of the code cannot publish tickets
(`initCentral`). gtix detects this layout by `.git/gtix/.git` being a directory and reads
the URL from that clone's `remote.origin.url` (`openAt`, `Store.Central`). Init refuses to
switch to a central repository while the code repository already has a `gtix` or
`gtix.dev` branch (locally or on origin): moving tickets is left to the user.

### 1.3 A plain directory (`GTIX_DIR`, `gtix init --dir`)

`GTIX_DIR=<dir>` uses `<dir>` as the store; it must contain `tickets/`. It is a git store
(commits, sync) only if `<dir>` is the top of a checkout whose branch is `gtix` or
`gtix.dev`, or that carries a `.gtix-format` file; otherwise it is a plain store: files
only, no commits, no sync. `gtix init --dir <dir>` creates a plain store with `tickets/`,
`.gitignore` and `.gtix-format`.

### 1.4 Configuration: `gtix.repo`, `gtix.branch` and the `.gtix` file

[`store.Settings`, `resolveSettings`, `pin`, `SettingsFile`]

- **Clone config.** `gtix init` saves where the tickets are to the clone's local git
  config: `gtix.repo` (URL or path of a central repository; unset for a branch of the code
  repository) and `gtix.branch` (unset for the default `gtix` of the code repository).
  Later commands follow the store directory and this saved config only.
- **Choice at init**, first match wins: `--repo`/`--branch` flags, then the `GTIX_REPO` /
  `GTIX_BRANCH` environment variables, then the clone's `gtix.repo`/`gtix.branch`, then the
  `.gtix` file.
- **The `.gtix` file** is an optional file committed at the top of the *code* repository,
  in git config syntax, so that every clone's `gtix init` uses the same place:

  ```ini
  [gtix]
      repo = git@example.com:team/tickets.git
      branch = web
  ```

  It is read **only by `gtix init`**. After that, a changed `.gtix` does not move anybody's
  tickets: gtix prints a warning when it names another place than the clone uses
  (`checkPinned`), and the user switches with `gtix init --adopt` (refused while anything of the current
store is not on origin). `gtix init --shared` writes it, exactly: keys it leaves empty are
removed, and the default needs no file.
- **Validation.** A repository value may not start with `-`, contain a line break, or use
  the `ext::` / `fd::` transports (`ValidateRepo`); a branch must pass
  `git check-ref-format --branch` and may not start with `-` (`ValidateBranch`).

Branch-to-scope bindings are clone-local too and not part of the store: git config
`branch.<name>.gtixScope` of the code repository (`coderepo.BindScope`; an empty value binds
a branch to no scope).

## 2. Files in the store

```
README.md          what the branch is (git stores only)
.gitattributes     *.jsonl merge=union
.gitignore         .lock and *.tmp
.gtix-format       the format version: "1\n"; "2\n" once gtix ids short shortened the ids
.gtix-ids          "short\n": short ids are on (gtix ids short); absent: off
tickets/.keep      keeps the directory in git (git stores only; empty)
tickets/<id>.md    a ticket: YAML frontmatter + markdown description
tickets/<id>.jsonl the ticket's log: one JSON object per line, append-only
.lock              writer lock (flock), never committed
```

All of these except `.lock` are written by `setUp` (git stores) when missing; gtix never
overwrites them. Other files on the branch are ignored by readers. Files in `tickets/` that
are neither `.md` nor `.jsonl` are ignored; `<stem>.md` / `<stem>.jsonl` whose stem is not a
valid id are reported as errors.

Outside the store's files, in the store's git directory (`.git/worktrees/<name>/` for a
worktree, `.git/gtix/.git/` for a central clone), gtix keeps local, never-committed
files: `gtix-pending` (section 6), `gtix-saved/` (copies of files a recovery put back, by time), `gtix-synced` (the RFC 3339 time of the last successful
sync, shown by `gtix status`), `gtix-busy` (a crash marker: while it exists, the next
change clears stale git locks older than a minute and aborts an interrupted rebase) and
`gtix-fold` (the commit a sync that makes one commit of the local ones, or `gtix ids short`,
started from: after a crash the next change resets the store to it) and `gtix-keep`
(the deleted tickets a running sync has yet to put into the history) and `gtix-history` (a
cache: every id a commit had, and the deleted tickets with the ids they had; without it the history is read again).

### 2.1 Reading rules

- Files are read without following symbolic links (`O_NOFOLLOW`) and must be regular
  files; ticket files over 4 MiB and logs over 64 MiB are refused (`maxTicketSize`,
  `maxLogSize`). git operations run with `core.symlinks=false`, so a link committed to the
  branch is checked out as a plain file.
- `\r\n` is read as `\n`.
- Control characters (C0, DEL, C1) are removed from every text field after parsing; the
  multi-line fields (`description`, `acceptance`, log `msg`, handoff items) keep newlines
  and tabs (`ticket.Clean`).

## 3. Ticket ids

[`ticket.ValidateID`, `Store.NewID`, `Store.Resolve`]

- An id matches `^[A-Za-z0-9][A-Za-z0-9._-]*$` and is the file name stem: the `id` in the
  frontmatter must equal the file name, or the ticket is refused (`checkID`).
- New ids are `<prefix>-<hex>`. The prefix is `$GTIX_PREFIX`, else the most common prefix
  among the store's ids of that shape (at least 6 hex digits; when there are none, of 4 or
  5), else `gt`. The hex part has as many digits as the most common shape (counted only for
  at least 6 hex digits; at most 32), else 10. Digits come from `crypto/rand`; gtix retries
  up to 50 times on an existing file.
- With short ids on (`.gtix-ids`), the hex part has the fewest digits, at least 4, whose
  ids number at least 100 times the tickets plus one (`ShortDigits`: 4 up to 654 tickets, 5
  up to 10484, 6 up to 167771), and an id the store has had (in the branch's history, or as
  the old id in a log's `renamed from`) is not made again, nor one that
  starts with it (one of fewer than 4 digits only while others are found), or ends with it when it
  has 4 characters or more.
- Switching short ids on (`gtix ids short`) renames, in one commit, every id
  `<prefix>-<hex>` (lower-case hex, more than n digits) to its first n digits, n the smallest
  from 4 at which no two ids, nor an id and one the store has had, are the same, and no id
  comes to end with one the store has had (of 4 characters or more). Each
  renamed ticket's log gets an `update` entry `renamed from <old id>`, as `gtix rename`
  writes; the commit also writes `.gtix-ids` and format 2.
- Commands accept a unique prefix or suffix of an id. An id no ticket has resolves to the
  ticket whose log has the `update` entry `renamed from <id>` (when exactly one has, the id was
  not deleted later, and it is no prefix or suffix of another ticket's id: then it is
  ambiguous); text that mentions an old id is not rewritten.
- Ids are not coordinated between clones. Two clones that create the same id offline are
  reconciled by sync (section 7.3).

## 4. Ticket file: `tickets/<id>.md`

[`ticket.Ticket`, `Ticket.Render`, `ticket.Parse`]

```markdown
---
id: gt-c3014bf94d
title: Parse input
status: in_progress
type: task
priority: 1
labels:
    - m1
    - parser
parent: gt-8a18736a5e
deps:
    - gt-34ffbc0482
assignee: Doc Writer
branch: main
claim: 43a9fd462ce9
created: 2026-12-20T17:52:55.29Z
updated: 2026-12-20T17:53:09.301Z
acceptance: parses all fixtures
---

Some description
```

The file starts with `---\n`, then YAML, then a line `---`. Everything after it is the
description, stored verbatim (gtix writes one empty line before it and trims surrounding
whitespace on reading). A ticket with no description ends right after the closing `---`.
gtix writes keys in the order below with `gopkg.in/yaml.v3` (4-space list indent);
readers must accept any order and any valid YAML.

| key | YAML type | always written | meaning |
|---|---|---|---|
| `id` | string | yes | the ticket id; equals the file name stem |
| `title` | string | yes | one line |
| `status` | string | yes | `open`, `in_progress`, `in_review`, `closed` (`ticket.Statuses`) |
| `type` | string | yes | `task`, `bug`, `feature`, `epic`, `chore` (`ticket.Types`); gtix writes `task` by default |
| `priority` | int | yes | 0..4, 0 highest (shown as P0..P4); a missing key reads as 0 |
| `labels` | list of strings | no | free labels, each one word of at most 100 bytes without spaces, commas or control characters (gtix and its MCP server refuse others); some have meaning, see 4.1 |
| `scope` | string | no | the feature the ticket belongs to: letters, digits, `.` `-` `_` `/` (`ValidateScope`) |
| `parent` | string | no | id of the parent (usually an epic) |
| `deps` | list of strings | no | ids this ticket waits on |
| `assignee` | string | no | who works on it (set by start/claim, cleared by stop) |
| `reviewer` | string | no | who approved or rejected it last |
| `branch` | string | no | code branch where it was created, then where work started |
| `claim` | string | no | 12 hex digits drawn by each start; tells two starts apart (section 7.2) |
| `origin` | string | no | the first id the ticket had; written when it first gets another one, never changed after. With `created` it tells one ticket from all others, whatever its id and log (sections 6 and 7) |
| `created` | timestamp | yes | creation time |
| `updated` | timestamp | yes | time of the last change; decides sync conflicts |
| `closed_at` | timestamp | no | when it was closed; absent while not closed (cleared by reopen) |
| `acceptance` | string | no | acceptance criteria, markdown, may be multi-line |

Timestamps are UTC, RFC 3339, written with millisecond precision and trailing zeros
dropped (`2026-12-20T17:52:55.29Z`); readers must accept any RFC 3339 time. Empty optional
fields are omitted (`omitempty`).

Only `id` is required on reading (a missing key takes its zero value); a frontmatter
without `id` is an error; a file that does not parse is reported (in
`gtix check` as kind `store`) and skipped by every listing.

**Unknown keys.** gtix keeps a frontmatter key it does not know when it rewrites a ticket
(`ticket.Parse` saves them, `Render` writes them back after the known keys), so a field a
newer gtix adds survives an older one editing the ticket. Its value is kept as it was; the
older gtix neither reads nor updates it.

### 4.1 Labels with a meaning

- `deferred`, `optional`, `later`, `someday`, `icebox`, `wontfix`, `parked`, and any label
  ending in `-later` (case-insensitive) put the ticket, and everything under it, off
  (`ticket.IsLater`): ranked after wanted work, left out of the critical path.
  `gtix defer` adds `deferred`; `gtix undefer` removes all of them.
- A label matching `(?i)(^|[-_])m(\d+)$` (`m1`, `lumen-m2`) is a milestone; the lowest
  number counts (`ticket.Milestone`) and earlier milestones rank first.

### 4.2 Relations

- `parent` builds a tree (epics); an epic is `type: epic` or any ticket with children.
- `deps` is "waits on": a ticket is ready when it is `open`, not an epic, and every dep
  that exists is `closed`. gtix refuses to add a dependency that would make a cycle, but
  readers must tolerate cycles and references to missing tickets (they are reported by
  `gtix check` as `cycle`, `missing-dep`, `missing-parent`).

## 5. Log file: `tickets/<id>.jsonl`

[`ticket.Entry`, `ticket.Handoff`, `Store.Append`, `parseLog`]

One JSON object per line, appended only. gtix never rewrites a log line, except
`gtix rename` and the id-collision settlement of sync, which set `ticket` to the new id in
every line and keep all other keys, including unknown ones (`renameInLog`).

```json
{"ts":"2026-12-20T17:52:55.437Z","ticket":"gt-c3014bf94d","actor":"Doc Writer","branch":"main","kind":"status","from":"open","to":"in_progress","commit":"f7b0a0cdebeeb7bb4987b23618147f0e760a1959"}
{"ts":"2026-12-20T17:52:55.533Z","ticket":"gt-c3014bf94d","actor":"Doc Writer","branch":"main","kind":"handoff","handoff":{"done":["lexer"],"remaining":["parser"],"decisions":["use yaml.v3"]},"commit":"f7b0a0cdebeeb7bb4987b23618147f0e760a1959"}
```

| key | type | always | meaning |
|---|---|---|---|
| `ts` | string, RFC 3339 | yes | when |
| `ticket` | string | yes | the ticket id |
| `actor` | string | yes | who: `$GTIX_ACTOR`, else git `user.name`, else `$USER`, else `unknown` |
| `branch` | string | no | the code branch checked out (absent outside git or on a detached HEAD) |
| `kind` | string | yes | a lowercase word of at most 32 bytes: a letter, then letters, digits, `-` or `_` (`gtix log -k` and `gtix import` refuse others); see below |
| `msg` | string | no | the text; may be multi-line |
| `from`, `to` | string (status) | no | status change, for `status` and `review` |
| `handoff` | object | no | for `handoff`: `done`, `remaining`, `decisions`, `uncertain`, each a list of strings, each omitted when empty |
| `commit` | string | no | full sha of the code `HEAD` at a start (open → in_progress) or handoff |
| `dirty` | int | no | how many files had uncommitted changes then (omitted when 0) |

Empty fields are omitted (`omitempty`). Readers must ignore unknown keys.

Kinds that gtix writes (`ticket.Kind*` and the commands in `internal/cli`):

| kind | written by | fields |
|---|---|---|
| `create` | create, import from other trackers | `msg` = title |
| `status` | start, claim, stop, review, close, reopen | `from`, `to`, `msg` = reason; `commit`, `dirty` on open → in_progress |
| `review` | approve (in_review → closed), reject (in_review → in_progress) | `from`, `to`, `msg` = reason (`self-review: …` when the implementer approved) |
| `update` | update, edit, dep add/rm, rename, defer/undefer, delete --force (on the tickets that referred to a deleted one), restore | `msg`: `changed <fields>`, `edited`, `depends on <ids>`, `no longer depends on <ids>`, `renamed from <id>`, `changed labels`, `parent <id> deleted: <reason>`, `dependency <id> deleted: <reason>`, `restored: deleted in <commit> by <author> on <date>[: <reason>]` |
| `handoff` | handoff | `handoff`, `commit`, `dirty` |
| `link` | link | `msg` = a full commit sha, `#123`, `!123`, `owner/repo#123`, or an `http(s)://` URL |
| `decision` | update --log, defer, undefer | `msg` |
| `progress` | log (the default kind) | `msg` |
| anything else | `gtix log --kind <kind>`, import | free-form (`blocker`, `result`, …) |

Readers sort a log by `ts` (stable, so equal times keep file order). A line that does not
parse is skipped and counted ("unreadable log line(s) skipped"); an empty line is ignored.
A writer must end every line with `\n`; gtix adds a missing newline before appending, so
a line cut short by a crash does not swallow the next one. A log without its `.md` file is
reported as an error, not as a ticket.

## 6. Commits and the pending list

[`Store.Mutate`, `Store.commit`, `DeferEnv`, `pendingFile`]

Every change runs under an exclusive `flock` on `<store>/.lock`, writes the files (ticket
files atomically through `<id>.md.tmp` and rename), and in a git store commits everything
in the store (`git add -A`, ticket files with `-f`), with git hooks disabled
(`core.hooksPath=/dev/null`). Commit messages are `gtix: <verb> <id> by <actor>`; they carry
no meaning for readers.

`gtix delete` removes the ticket files (`<id>.md` and `<id>.jsonl`) in one commit,
`gtix: delete <ids> by <actor>: <reason>`; a bulk delete (`--closed-before`) says
`delete <n> ticket(s) closed before <time> [labeled ...]` and names the ids in the body. The
history of the ticket branch is the archive: `gtix restore <id>` finds the
deleted ticket that had the id, whichever of its ids that is, and writes both files back from
the parent of the commit that deleted it last, or from `HEAD` when the delete is still pending.
A commit that renamed the ticket (the rule of section 7.4) did not delete it. Versions are
one ticket's when `created` and the first id (`origin`) are the same.
Restore goes by the files a commit deleted, not by its message, which `show`
of a deleted id quotes for people.

With `GTIX_DEFER_COMMIT=1` (the monitor sets it for the commands it runs) the change is
written but not committed; its message is appended as one line to `gtix-pending` in the
store's git directory. The next commit of any kind (a change without the variable, `gtix
sync`, the monitor's `s`) commits all pending changes at once: a single pending change keeps
its own message, several give `gtix: <n> changes` with one line per change in the body.
The file is removed after a successful commit, or when nothing was staged.

If a commit fails after the files were written (for example a locked signing key), the
change stays on disk and the next change or sync commits it (`UncommittedError`, message
starting `saved, not committed yet`).

## 7. Sync

[`Store.Sync`, `rebase`, `resolve`, `keepsClaim`, `settleCollision`, `mergeRenames`]

`gtix sync` (and `claim`, before and after starting):

1. Commits whatever is pending.
2. If `origin` has the branch: fetches it explicitly into `refs/remotes/origin/<branch>`
   (`+refs/heads/<b>:refs/remotes/origin/<b>`, so shallow and single-branch clones work).
   Behind only: fast-forward. Diverged: rebase the local commits onto it
   (`rebase.backend=merge`), or, when a rename on one side meets work on the other, merge
   ticket by ticket (7.4).
3. Pushes `refs/heads/<b>:refs/heads/<b>`. A push rejected because another clone pushed
   first is retried from step 2, three attempts in all; any other push error stops.

### 7.1 Conflict resolution

`*.jsonl merge=union` lets git merge most log changes on its own (keeps both sides'
lines). When the rebase still stops on conflicted files, each is resolved by `resolve`
(stage 2 = upstream, stage 3 = the local commit being replayed):

| file | result |
|---|---|
| a file outside `tickets/` | upstream's version (or the side that has it); of `.gtix-format` the higher version |
| `tickets/<id>.jsonl` | the union of both sides' distinct non-empty lines (the order of the fields and `ticket` do not tell lines apart), sorted by `ts`; if any line does not parse, the lines are kept in their raw order instead |
| `tickets/<id>.md` or `.jsonl` deleted on one side, changed on the other | the surviving side, and its other file from that side too (a change to the log alone keeps the ticket); the sync reports `<id> was deleted here but changed in another clone: kept` (or `deleted in another clone but changed here`). A delete that meets no change reaches every clone |
| `tickets/<id>.md` where only one side parses | the side that parses |
| `tickets/<id>.md`, both parse, different `created` and not the same ticket, or the same `created` and another first id (4, `origin`) | an **id collision** (7.3) |
| `tickets/<id>.md`, upstream holds a competing claim | upstream (7.2) |
| `tickets/<id>.md` otherwise | the side with the newer `updated`; upstream on a tie |

The whole ticket file is taken from one side: fields are not merged one by one. A replayed
commit that becomes empty is skipped; any other stop aborts the rebase, so no local commit
is lost.

### 7.2 Claims

A ticket "holds a claim" when it is `in_progress` or `in_review` and has an `assignee`.
If both sides hold one and they differ in `assignee` or `claim`, upstream wins regardless of
`updated`: the clone that pushed its start first keeps the ticket, and `gtix claim` on the
other clone reports that it lost. A local release (stop, unassign) is not a competing claim
and follows the newer-`updated` rule.

### 7.3 Id collisions

Two tickets are "the same ticket" when `title`, `description` and `type` are equal (one
import run in two clones); then the newer-`updated` rule applies. Two with the same `created`
are two tickets when their first ids (`origin`) differ, whatever their text. For two different tickets sync squashes
the unpushed local commits into one (soft reset to the merge base, or a fresh start when
the histories have no common commit), gives the **local** ticket a new id
(`Store.NewID`), renames its files, sets `ticket` in its log lines, rewrites `parent` and
`deps` references in the local tickets, commits, and rebases again (up to 20 collisions per
sync). The result reports `renamed <old> → <new>`.

### 7.4 Renames

A side renamed ticket x to y between the last common commit and its own when y's log has the
`update` entry `renamed from x` (or `restored as y (x is another ticket's now)...`) and both are one
ticket: the same `created` and first id (`origin`; without it the first old id the log names, else its
id) (`renamesIn`). A chain counts as one rename,
and x may be another ticket's id now (two ids swapped). git's rename detection is not used.

When a renamed ticket was also changed on the other side, or a ticket changed there refers to
its old or new id, sync does not rebase. Nor does it when one side deleted a ticket that had no
log yet (an imported one) and the other logged on it: to git those are changes to two files. Nor when both sides restored one deleted
ticket and it has two ids now: it stays one ticket. It compares the last common commit, upstream and the
local branch ticket by ticket, whatever ids a ticket has in the three, and commits the result
as one commit on top of upstream, its message naming every local change and the renames:

- id: upstream's when upstream renamed the ticket, else the local one. When another ticket has
  that id upstream, the local ticket gets a new one, reported as in 7.3.
- ticket file: the side that changed it (a difference in ids alone is no change), else by the
  rules of 7.1 and 7.2. A ticket deleted on one side and changed or renamed on the other stays.
- log: the union, as in 7.1. `parent` and `deps`: the same tickets as on the side the file
  comes from, by their ids now.
  A ticket whose only change on one side is such a reference, deleted on the other, stays deleted.
- `.gtix-format`: the higher version of the two, as in 7.1.
- other files of the branch: the side that changed them; when both did, merged as text, or
  upstream's version (the sync says so) where the changes clash. A file deleted on one side
  and changed on the other stays.

### 7.5 Deleted tickets

One commit made of the local ones (squashed, or by 7.2 to 7.4) says of a ticket changed or
renamed and then deleted in them only that it is gone. For each such ticket that upstream had
before, sync commits on top its files as they were last, under its last id, and then their
removal; when another ticket has that id, its files are removed in a commit before and put back
in one after. The tree at the end is the same. The tickets are noted in `gtix-keep` first, and
a sync cut short is completed by the next change. Tickets upstream never had are left out.

## 8. The format marker

[`FormatFile`, `FormatVersion`, `DefaultFormat`, `ShortFormat`, `ErrNewerFormat`, `Store.format`, `Store.writable`]

`.gtix-format` holds the decimal format version and a newline: `1`, or `2` in a
store whose ids were shortened (`gtix ids short`). The files are the same in both; 2 keeps out
versions of gtix that do not follow renames.

- **Missing**: the store predates the marker and is version 1. gtix writes the marker with
  its next change.
- **Up to** the version gtix knows: normal operation.
- **Higher** than the version gtix knows: gtix still reads and lists tickets, but every
  change and `gtix sync` fail with "this store uses a newer format than this gtix knows
  (format N, this gtix knows 2): upgrade gtix to change tickets here". An old binary on one
  machine therefore cannot damage a store that a newer gtix has upgraded.
- **Not a number, or below 1** (there is no version below 1): every change fails with
  `.gtix-format: "<text>" is not a format version`.

What may change **within** a version: new optional frontmatter keys and new log entry
keys and kinds, which older readers ignore and older
writers keep (section 4).
