# Where the tickets live

[← README](../README.md)

gtix keeps its tickets in git, not in a database: by default on a branch of the code
repository, optionally in a central repository of their own, or in a plain directory without
git. This page covers how to choose, the layout of a store, and how gtix recovers from
crashes and hand edits. The file format itself is specified in [format.md](format.md).

## Why git

Tickets live on their own branch, `gtix`, checked out in a hidden worktree at `.git/gtix`.
Every change is a commit, and `gtix sync` exchanges commits through `origin`. Every clone,
every worktree and every code branch sees the same tickets, and code diffs never contain
ticket churn.

Each ticket's log is an append-only JSONL file merged by git's `union` driver, so concurrent
notes from different clones never conflict. When two clones edit the same ticket file, sync
keeps the version with the newer `updated` time and keeps both sides of the log.

## The ticket branch (default)

By default on the branch `gtix` of the code repository, checked out in `.git/gtix` and
exchanged through `origin`. In a fresh clone the first gtix command sets the store up from
the clone's `origin/gtix` on its own, so the team's board is there without `gtix init`; run
`init` anyway for its questions about `AGENTS.md` and agent harnesses, or when the repository
has a `.gtix`, which only `init` reads.

On a terminal, the first `gtix init` in a clone asks a few questions: where the tickets live
(the branch `gtix`, another branch, a central repository, a plain directory), whether to add
the gtix section to `AGENTS.md`, and which agent harnesses found on the machine to connect.
It shows a summary and changes nothing until you agree. Flags skip the questions;
`gtix init --wizard` asks again later.

Every change is committed in the clone at once, its own commit. `gtix sync` then pushes the
commits not on `origin` yet as one, whose message names each change (`gtix: 32 changes`, one
line each); that commit is what the rebase replays onto what came in, so a conflict is settled
once. Nothing on `origin` is ever rewritten, and the first push of a branch keeps its history;
a branch in `GTIX_DIR` (its owner's) and commits with a merge among them are pushed as they
are, as they are when the commit cannot be made (a signing key the monitor cannot unlock:
sync says so). One exception: when a rename in one clone meets work in another (or a delete
meets the first log entry of a ticket that had none, as imported ones do), the local commits always become one, a branch in `GTIX_DIR` and a merge included, and sync says so.
The tickets' logs keep every change with its time and actor either way.
`git config --global gtix.squash false` (or the monitor's Settings) pushes each commit instead.

## A central repository

Not every project wants its tickets next to its code: a public repository would publish
them. An open-source project can keep its tickets in a private repository instead, one
branch per project if several share it:

```sh
gtix init --repo git@github.com:acme/tickets.git --branch web --shared
git add .gtix && git commit -m "tickets live in acme/tickets"   # for teammates
```

- `.git/gtix` is then a clone of the central repository of its own. The code repository
  holds no ticket ref at all, so nothing done there — `git push --all`, `--mirror`, a fork —
  can publish a ticket.
- `init` saves what it used to the clone's git config (`gtix.repo`, `gtix.branch`). With
  `--shared` it also writes `.gtix` (git config syntax) for teammates: their `gtix init`
  reads it, says so and pins it. A repository given as a relative path (`--repo
  ../tickets.git`) goes into `.gtix` relative to the repository's top, where it is read from,
  so it works in every clone laid out the same way. gtix reads `.gtix` only on `init` and warns when it changes
  later; a merged change cannot redirect anybody's tickets behind their back. Each clone
  switches when its owner runs `gtix init --adopt`, which refuses while anything of the
  current store is not on origin, and leaves the tickets there where they are.
- `GTIX_REPO` and `GTIX_BRANCH` give the same for one `init`; `--branch` alone picks another
  branch of the code repository.
- gtix never moves tickets on its own. A repository that already keeps tickets on a branch
  is not switched to a central one; copy them over with `gtix export -A -c` and `gtix import`,
then commit a `.gtix` that names the new place for everyone to adopt.
- Stores made by earlier versions, on the branch `gtix.dev` in `.git/gtix.dev`, keep working
  as they are, and a fresh clone of such a repository adopts that branch on first use.

## A plain directory

`gtix init --dir PATH` (or `GTIX_DIR=PATH`) uses a plain directory instead: no git, no sync.
Outside a git repository, commands find a directory named `.gtix-tickets` (the wizard's
default there) in the working directory or the nearest directory above it, as git finds
`.git` (only one you own: someone else's in `/tmp`, say, is passed over); a directory of another name they find only with `GTIX_DIR` (init says so, with the
`export GTIX_DIR=...` line for your shell profile). When the init wizard makes one for a repository, it saves the directory in the clone's git
config (`gtix.dir`), so every command there uses it. (`GTIX_DIR` may also name a checkout of
a ticket branch, one whose commit has the tickets, which then commits and syncs as usual; a
code repository given as `GTIX_DIR` stays a plain store. Telling the two apart takes git,
of any version: a plain store needs git only when its directory is a git checkout.)

Every command, `init` and its wizard find the store in the same order: `GTIX_DIR`, then
`gtix.dir`, then the repository's own store in `.git/gtix`; outside a repository, the nearest
`.gtix-tickets`. `init` refuses to set up a store
the first two would hide (`--repo`, `--branch`, or `--dir` naming another directory), and
says how to stop using the plain store instead.

## Storage format

```
.git/gtix/                 worktree of branch gtix (or a clone of the central repository)
  README.md                  what the branch is, for anyone browsing it
  .gitattributes             *.jsonl merge=union
  .gtix-format               the store format version (1; 2 once ids were shortened)
  .gtix-ids                  "short" when short ids are on (gtix ids short), for every clone
  tickets/<id>.md            YAML frontmatter (all fields) + markdown description
  tickets/<id>.jsonl         append-only log: create, status, review, handoff, progress, ...
```

The format is specified in [format.md](format.md), so other tools can read and write
the same stores, and the `--json` output of every command in [json.md](json.md).

Commits on the ticket branch run without the repository's hooks (they guard code, not
tickets); your signing configuration applies as usual. A gtix that finds a newer format
version reads the tickets but refuses to change them, so an old binary on one machine cannot
damage a store a newer one has upgraded; a store without the marker gets it with its next
change. Stores are written as format 1, which every gtix since the marker reads and writes;
`gtix ids short` makes a store format 2: a gtix that cannot follow renames made in another
clone would bring the old tickets back, so older ones only read it and refuse to sync.

## Removing tickets for good

`gtix delete` removes tickets from the store, not from history: the ticket branch keeps
every version, which is what `gtix restore` reads. (A sync that makes one commit of the local
ones (`gtix.squash`, on by default) adds two or more for tickets changed and then deleted in
them: the tickets as they were last, and their deletion. It does not push a ticket created and
deleted since the last sync, which cannot be restored afterwards. The first sync, and one
with `gtix.squash false`, pushes every commit as it is.) To remove a ticket for good (a secret
pasted into it, say), the ticket branch has to be rewritten; gtix does not do that itself.
`gtix status` gives what the steps need: the branch (`<branch>`, `gtix` unless chosen at
`init`), the store directory (`<store>`, usually `.git/gtix`) and, with a central
repository, its URL; otherwise the URL is the code repository's (`git remote get-url origin`).

1. Everyone syncs (`gtix sync`) and then stops changing tickets until step 3.
2. In a fresh clone of the ticket branch, rewrite it and force-push it, for example with
   [git filter-repo](https://github.com/newren/git-filter-repo):

   ```sh
   git clone --single-branch --branch <branch> <url> purge && cd purge
   git filter-repo --invert-paths --path tickets/<id>.md --path tickets/<id>.jsonl
   git push --force <url> <branch>
   ```

3. Every clone, once `gtix status` says `changes  all committed` and nothing is ahead (a
   change made after step 1 would be lost: note it first), takes the new branch:

   ```sh
   git -C <store> fetch origin "+refs/heads/<branch>:refs/remotes/origin/<branch>"
   git -C <store> reset --hard origin/<branch>
   ```

   A clone that syncs before that rebases its old commits onto the new branch and pushes the
   ticket back.

The old commits stay in each clone's reflogs and objects until they expire. To drop them now,
expire only the ticket branch's reflogs (`--all` would also expire the code branches' in the
default layout, where the store shares the code repository) and prune:

```sh
git -C <store> reflog expire --expire=now HEAD "refs/heads/<branch>" "refs/remotes/origin/<branch>"
git -C <store> gc --prune=now
```

In the default layout `gc` prunes the code repository's shared object store: whatever is
unreachable there goes too. Copies elsewhere (forks, CI caches, the hosting service's own
caches) keep the old commits until purged: a secret that was pushed should be changed, not
only removed.

## Recovery

gtix repairs what a crash or a hand edit leaves behind, says so on stderr (in the monitor:
in the footer), and never guesses where data could be lost. It cleans up git state only after
its own crash: while it changes the store it keeps a marker in the worktree's git directory,
and a rebase or lock found without that marker is somebody's own git work, which gtix
leaves alone (and refuses to change tickets until the rebase is finished). In a store in
`GTIX_DIR` it only puts back what its own sync left half made (never a rebase: finish or abort
that yourself with git, also when a sync was killed in it), and not over other files you changed since: then it says how to do it. Before it puts files back after
a crash, those that are not as a commit has them (your edits since, or what was half written) are
copied to `gtix-saved/` in the store's git directory, and it names them.

| Left behind | What happens |
|-------------|--------------|
| a sync killed in the middle of a rebase | the rebase is undone before the next change or sync, half-written files included; if that fails, nothing is changed |
| a sync or `gtix ids short` killed while it made its commit or took in new ones | the store is put back as it was before the next change or sync; run it again |
| git lock files (`index.lock` and any other in the store's git directory, the ref lock of the branch or of origin's) left by a crashed gtix | removed when older than a minute (a fresh one may belong to a running git: the change fails, and is retried later) |
| files written but not committed | committed by the next change or sync |
| a log line cut short, or not JSON | skipped and reported as a warning; the next entry is written on a line of its own |
| a ticket file that does not parse (conflict markers, bad YAML) | skipped and listed under Warnings; `show` names the error |
| `.git/gtix` deleted | checked out again from the ticket branch, or cloned again from the central repository, on the next command; other worktrees are untouched |
| `.gtix` changed after `init` | not followed: gtix warns and keeps the repository and branch `init` pinned |
| a store written by a newer gtix | read, but not changed: the command says to upgrade |
| a push refused for access (a key, a password) | sync stops at once with git's message, instead of retrying |
| the repository moved or copied | the worktree links are repaired inside this repository; a copy gets its own store and never writes into the original |
| `edit` while somebody else changed the ticket | nothing is saved; your edit stays in the temp file |
| two clones created the same id | `sync` gives the local ticket a new id (its log and the references to it follow) and says so; the same ticket imported in both clones is merged |
| a ticket file names another id, or is a symbolic link | it is reported and never read or written through |
| gtix runs from a git hook or alias | the hook's `GIT_DIR`/`GIT_INDEX_FILE` are ignored: only the ticket branch is touched |
| a commit fails during `sync` (signing, a lock) | the rebase is aborted and nothing is lost; the next `sync` retries |
| a change whose commit fails (a signing key not loaded) | the change is saved and the command says so, with how to unlock the key; the next change or `sync` commits it |
