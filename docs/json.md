# gtix JSON output, contract version 1

Every reading command takes `--json` and prints machine-readable output on stdout, for
scripts and agents. This document lists each shape. It belongs to format version 1 (see
[format.md](format.md)) and was checked against the output of the commands themselves.

## Compatibility promise

Within version 1:

- fields are only **added**, never renamed, removed, or changed in type or meaning;
- objects are printed with every field of their shape, as listed here (the exceptions are
  marked **omitted when empty** below and in [Known gaps](#known-gaps));
- lists are `[]` when empty, never `null` or missing;
- `closed_at` is `null` while a ticket is not closed.

Consumers should ignore fields they do not know, so that additions do not break them.

## General rules

- Output is one JSON value, indented with two spaces, followed by a newline.
- Times are strings in RFC 3339, UTC, with up to millisecond precision and trailing zeros
  dropped: `"2026-12-20T17:52:55.29Z"`.
- Errors are not JSON: the command prints `gtix: <message>` on stderr and exits with 1.
  Warnings about unreadable store files also go to stderr, so stdout stays valid JSON.
- Exit status is 0 unless stated otherwise per command. `check` and
  `context --check-handoff` exit with 1 when they found something, **after** printing their
  JSON.
- The scope rules of the text output apply: in a scope, lists hold that scope's tickets;
  `-A`/`--all` gives every ticket, `--scope <name>` another scope.
- `--json` is a global flag. Commands not listed here (`start`, `stop`, `review`,
  `approve`, `reject`, `close`, `reopen`, `claim`, `update`, `edit`, `dep`, `rename`,
  `delete`, `restore`, `defer`, `undefer`, `log`, `handoff`, `link`, `init`, `import`, `mon`, `mcp`, `agents`)
  accept it and **ignore** it: they print their usual text. Do not parse that text; read
  the ticket back with `show --json`.

## Ticket

The building block of most outputs (`ticket.JSON`, `Ticket.MarshalJSON`). Every field is
always present.

```json
{
  "id": "gt-c3014bf94d",
  "title": "Parse input",
  "status": "in_progress",
  "type": "task",
  "priority": 1,
  "labels": ["m1", "parser"],
  "scope": "",
  "parent": "gt-8a18736a5e",
  "deps": [],
  "assignee": "Doc Writer",
  "reviewer": "",
  "branch": "main",
  "claim": "43a9fd462ce9",
  "origin": "",
  "created": "2026-12-20T17:52:55.29Z",
  "updated": "2026-12-20T17:52:55.603Z",
  "closed_at": null,
  "acceptance": "parses all fixtures",
  "description": "Some description"
}
```

| field | type | empty value | meaning |
|---|---|---|---|
| `id` | string | | ticket id |
| `title` | string | | |
| `status` | string | | `open`, `in_progress`, `in_review`, `closed` |
| `type` | string | | `task`, `bug`, `feature`, `epic`, `chore` |
| `priority` | integer | | 0..4, 0 highest |
| `labels` | array of strings | `[]` | |
| `scope` | string | `""` | the feature it belongs to |
| `parent` | string | `""` | parent ticket id |
| `deps` | array of strings | `[]` | ids it waits on |
| `assignee` | string | `""` | who works on it |
| `reviewer` | string | `""` | who approved or rejected it last |
| `branch` | string | `""` | code branch it was created, then started, on |
| `claim` | string | `""` | token of the start that holds it |
| `origin` | string | `""` | the first id it had, once it has had another |
| `created` | time | | |
| `updated` | time | | time of the last change |
| `closed_at` | time or `null` | `null` | when it was closed |
| `acceptance` | string | `""` | acceptance criteria, markdown |
| `description` | string | `""` | markdown |

The meaning of each field is in [format.md](format.md), section 4.

## Log entry

As stored in the log (`ticket.Entry`, format.md section 5). **Fields are omitted when
empty** (this shape is the stored line, not a padded output type):

| field | type | present |
|---|---|---|
| `ts` | time | always |
| `ticket` | string | always |
| `actor` | string | always |
| `branch` | string | when known |
| `kind` | string | always |
| `msg` | string | when not empty |
| `from`, `to` | string | on status changes (`status`, `review`) |
| `handoff` | object | on `handoff`: `done`, `remaining`, `decisions`, `uncertain`, each an array of strings, each omitted when empty |
| `commit` | string | on start and handoff, inside a git repository |
| `dirty` | integer | when not 0 |

## Commands

### `create --json`

The created **Ticket** object. (Without `--json`, create prints only the id.)

### `show <id> --json`

The **Ticket** with one more field:

| field | type | |
|---|---|---|
| `log` | array of **Log entry** | oldest first; `[]` when there is none |

### `list --json`, `ready --json`, `approvable --json`, `critical-path --json`, `query --json`

An array of **Ticket**, `[]` when empty.

- `list`: the scope's tickets that are not closed (`--closed`, `--status`, `--label`,
  `--type`, `--parent` filter), by priority, then creation time.
- `ready`: open, not epics, every dependency closed; best first.
- `approvable`: in review with every ticket below closed; deepest first.
- `critical-path`: the longest chain of unresolved dependencies, first step first; `[]` when
  no unresolved ticket waits on another.
- `query`: every ticket of the scope, any status, in file-name order. `query` prints JSON
  with or without `--json`. Its output is also the input format of `gtix import` (which
  additionally accepts a `log` array per ticket).

### `next --json`

The best **Ticket** to start, or `null` when nothing is ready.

### `blocked --json`

An array of **Ticket** with one more field, `[]` when nothing is blocked:

| field | type | |
|---|---|---|
| `blocked_by` | array of strings | ids of the unresolved tickets it waits on; never empty |

### `search <words> --json`

An array of **Ticket** with two more fields, best match first; `[]` when nothing matches
(exit 0; the text output exits with 1 instead):

| field | type | |
|---|---|---|
| `score` | integer | relevance; higher is better |
| `matched_in` | array of strings | where the words matched: `id`, `title`, `label`, `description`, `acceptance`, `log` |

### `check --json`

An array of issues (`ticket.Issue`), `[]` when there is none. Exit 1 when the array is not
empty.

```json
[
  {
    "kind": "priority-inversion",
    "tickets": ["gt-c3014bf94d", "gt-34ffbc0482"],
    "message": "gt-c3014bf94d (P1) waits on gt-34ffbc0482 (P4): raise gt-34ffbc0482, or drop the dependency",
    "fixes": ["gtix update gt-34ffbc0482 -p P1", "gtix dep rm gt-c3014bf94d gt-34ffbc0482"],
    "safe": false
  }
]
```

| field | type | |
|---|---|---|
| `kind` | string | `closed-parent`, `priority-inversion`, `waits-on-later`, `stale`, `missing-dep`, `missing-parent`, `cycle`, `store` |
| `tickets` | array of strings | the tickets it is about, the main one first; `[]` for `store` |
| `message` | string | |
| `fixes` | array of strings | alternative commands, one is enough; `<...>` is to be filled in (see Known gaps) |
| `safe` | boolean | true when it can be fixed without asking anyone |

### `context --json`

```json
{
  "actor": "Doc Writer",
  "branch": "main",
  "scope": "",
  "in_progress": [ { "...Ticket fields...": "", "started_commit": "f7b0a0c…", "commits_since_start": 0, "last_handoff": { "...Log entry...": "" }, "handoff_due": true } ],
  "to_review": [],
  "next": [],
  "issues": 0
}
```

| field | type | |
|---|---|---|
| `actor` | string | who gtix acts as |
| `branch` | string | current code branch, `""` when detached or outside git |
| `scope` | string | the scope worked in, `""` for none |
| `in_progress` | array | the actor's tickets in progress (all scopes): **Ticket** plus the fields below |
| `to_review` | array of **Ticket** | approvable tickets of others |
| `next` | array of **Ticket** | up to 3 ready tickets |
| `issues` | integer | how many issues `check` would report |

Extra fields of `in_progress` items:

| field | type | |
|---|---|---|
| `started_commit` | string | code commit at the start, `""` when unknown |
| `commits_since_start` | integer | commits on the current branch since then; `-1` when unknown or not on this branch |
| `last_handoff` | **Log entry** or `null` | the newest `handoff` entry |
| `handoff_due` | boolean | worked on since the last handoff |

With `--check-handoff` the same JSON is printed, and the exit status is 1 when any
`handoff_due` is true.

### `scope --json`

Without a name, what scope is in effect and the scopes there are:

```json
{
  "scope": "feat",
  "branch": "main",
  "how": "bound",
  "all": false,
  "scopes": [ { "name": "", "open": 6, "total": 7 } ]
}
```

| field | type | |
|---|---|---|
| `scope` | string | the scope in effect, `""` for none |
| `branch` | string | the code branch. **Omitted when empty** (detached, outside git, `GTIX_SCOPE`) |
| `how` | string | `GTIX_SCOPE`, `bound`, `inherited`, `none`, `unbound`, `detached`, `no git` |
| `from` | string | for `inherited`: the branch it came from. **Omitted when empty** |
| `all` | boolean | `-A` was given |
| `scopes` | array | `{ "name": string ("" for unscoped tickets, listed last), "open": int, "total": int }` |

`scope <name>` and `scope --clear` change the binding and print text, also with `--json`.

### `export`

`gtix export` (default `--format json`) prints JSON with or without `--json`: an array of
**Ticket**, each with a `log` array as in `show --json`, `[]` when empty. Closed tickets only
with `-c`. `gtix import` reads it back.

### `sync --json`

The result of the sync (`store.SyncResult`), with what the remote side changed:

```json
{
  "pulled": 2,
  "pushed": 0,
  "squashed": 0,
  "resolved": [],
  "renamed": [],
  "kept": [],
  "changes": [
    { "ticket": "gt-dfc03d062d", "title": "Render output", "actor": "other", "kind": "blocker",
      "text": "blocker by other: stuck on X", "for_me": true }
  ]
}
```

| field | type | |
|---|---|---|
| `pulled` | integer | commits taken from the remote |
| `pushed` | integer | commits pushed |
| `squashed` | integer | the changes the pushed commit combines (`gtix.squash`, on by default), `0` when the commits went up as they were |
| `resolved` | array of strings | file names whose conflicts were resolved automatically |
| `renamed` | array of strings | local tickets that got a new id, `"<old> → <new>"` |
| `kept` | array of strings | tickets deleted on one side and changed on the other, which sync kept: `"<id> was deleted here but changed in another clone: kept"` (or `deleted in another clone but changed here`) |
| `changes` | array | what came in, one item per event, `[]` when nothing |

Items of `changes` (`store.Change`):

| field | type | |
|---|---|---|
| `ticket` | string | id |
| `title` | string | |
| `scope` | string | **omitted when empty** |
| `actor` | string | who did it; **omitted when unknown** |
| `kind` | string | `new`, `removed`, `status`, `closed`, `approved`, `rejected`, `assignee`, `reviewer`, `handoff`, `blocker`, `decision`, `unblocked`, `needs_review` |
| `text` | string | a short sentence without the id and title |
| `for_me` | boolean | it asks something of the user (their ticket, a review for them, …) |

### `ids --json`

| field | type | |
|---|---|---|
| `short` | boolean | short ids are on for this store (`gtix ids short`) |
| `prefix` | string | the prefix of the next new id |
| `digits` | integer | the hex digits of the next new id |
| `tickets` | integer | the tickets of the store |

### `status --json`

Where the tickets live and the state of this clone, without contacting the remote:

| field | type | |
|---|---|---|
| `where` | string | human-readable place, e.g. `branch gtix of this repository` |
| `root` | string | the store directory |
| `git` | boolean | a git store (false for a plain directory) |
| `branch` | string | the ticket branch, `""` for a plain store |
| `central` | string | URL of the central repository, `""` when the tickets are on a branch of this one |
| `remote` | boolean | the store has an `origin` |
| `tracking` | boolean | the remote branch was fetched at least once |
| `ahead`, `behind` | integer | commits, as of the last fetch |
| `dirty` | boolean | files written but not committed |
| `pending` | array of strings | changes waiting for a commit (`GTIX_DEFER_COMMIT`), `[]` when none |
| `last_sync` | time or `null` | the last successful sync of this clone (second precision) |
| `scope` | object | the scope in effect, as `scope`, `branch`, `how`, `from` of `scope --json` (same omissions) |
| `counts` | object | status → number of tickets, all four statuses always present |
| `in_scope` | object | the same for the scope's tickets; **omitted when no scope is in effect** |

## Known gaps

Places where version 1 does not (yet) follow "every field always present"; scripts should
treat a missing key as the empty value:

- **Log entries** (`show` and `export` → `log`, `context` → `last_handoff`) are printed as stored, with
  empty fields omitted, and so are the lists inside `handoff`.
- **`check`**: the type omits `fixes` when an issue has no fix; every kind gtix reports
  today comes with at least one.
- **`scope`** and `status` → `scope`: `branch` and `from` are omitted when empty.
- **`sync`** → `changes`: `scope` and `actor` are omitted when empty.
- **`status`**: `in_scope` is omitted when no scope is in effect.
- **`scope <name>`**, **`scope --clear`** and every changing command print text only.
