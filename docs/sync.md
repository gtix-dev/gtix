# Sync and status

[← README](../README.md)

`gtix sync` exchanges ticket commits through `origin` and then tells you what changed for
you; `gtix status` shows where the tickets live and how this clone stands. How concurrent
edits merge is described in [storage.md](storage.md#why-git). A ticket deleted in one clone
and changed in another is kept, so nobody's change is lost, and the sync says so: `<id> was
deleted here but changed in another clone: kept` in the clone that deleted it, `<id> was deleted
in another clone but changed here: kept` in the one that changed it; delete it again if it
should go. A delete
that meets no change reaches every clone with their next sync.

## What came in for you

After every sync gtix says what changed for you, computed from git history alone: no
daemon, no service. It compares the tickets where your branch and the remote diverged with
what was fetched, so only what others did shows up, never your own commits:

```
pulled 6, pushed 0 commit(s)
for you:
  gt-19f6e8b7f0  rejected by alice: needs a test for the expired token  · Fix login timeout
  gt-a500d59550  new task P2 by alice, in review: needs a reviewer  · Rate limit the API
also: 2 change(s) on 2 ticket(s)
  gt-3760cc5cea  new task P2 by alice  · Update docs
  gt-a500d59550  decision by alice: token bucket, 100/min  · Rate limit the API
```

For you are: your tickets changed by someone else, work of others waiting for a reviewer,
reviews asked of you, and your tickets whose dependencies have all closed. Changes in your
scope come first. In the monitor, `s` opens a popup when something is for you; a periodic
`--sync` only notes it in the header until you press `s`. `gtix sync --json` gives the
changes to scripts.

## Status

`gtix status` shows where the tickets live, how far this clone is ahead of or behind origin
as of the last fetch, changes not committed yet, when this clone last synced, the scope and
the ticket counts (`--json`).
