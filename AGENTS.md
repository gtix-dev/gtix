<!-- gtix-agent-instructions:start -->
<!-- gtix-agent-instructions:version=7 -->

## Working with gtix

gtix keeps tickets and their history in git (on a branch of their own), so task context survives
across agent sessions and clones. At the start of a new context, run `gtix sync` and then
`gtix context`: your work in progress with its last handoff, what awaits your review, and what is
next (`gtix next` is the best ticket to take). `gtix show <id>` gives a ticket with its
dependencies, log and last handoff; `gtix search <words>` finds tickets of any status by text.
Before you end a session, `gtix context --check-handoff` says which tickets need a handoff.
`gtix check` lists what wants fixing (work left under closed parents, high-priority work waiting
on low-priority or put-off work, stale work, broken references), each with the commands that would
fix it. Fix the issues marked safe; propose the others to the user (closing, re-prioritizing or
re-parenting someone's work is their decision) rather than applying them on your own.

Before your first change for a ticket, run `gtix claim <id>`, also when the user names the work
without its id (find it with `gtix search`). If no ticket fits substantive work, create one first.
Log each decision, result and blocker when it happens, not at the end. After a context summary,
run `gtix context` again. Only questions and trivial edits need no ticket.
In a repository without a remote, use `gtix start <id>` instead of claim.

The commands:

- `gtix claim <id>` takes a ticket (sync, start, sync) so no other agent works on it too.
- `gtix log <id> "..."` records progress; `-k decision`, `-k blocker` or `-k result` for the others.
- `gtix handoff <id> --done ... --remaining ... --decision ... --uncertain ...` before you stop
  with the work unfinished.
- `gtix link <id> <commit|#PR>` records where the work is, for the reviewer.
- `gtix review <id>` submits finished work; someone else approves it. Only when the user
  explicitly allows self-approval: `gtix approve <id> --self-review --reason "..."`.
- `gtix create "title" -p P2 -t task --parent <epic>` and `gtix dep add <id> <dep>` file new work.
- `gtix defer <id> -r "why"` puts work off (a note in the log alone does not);
  `gtix update <id>... --parent <epic> --log "why"` changes many tickets in one commit.
- `gtix sync` after changes, so the other clones see them.

Lists show the scope the current branch is bound to (`gtix scope`); `-A` shows every ticket.
Act under your own name: set `GTIX_ACTOR` (for example to your agent and session) when several
agents share one git identity. Add `--json` to reading commands for machine-readable output. Run `gtix <command> --help` for details.

<!-- gtix-agent-instructions:end -->
