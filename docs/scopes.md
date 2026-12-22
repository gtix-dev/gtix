# Scopes: a feature per team

[← README](../README.md)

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
  expires. A branch created from a remote's branch (`git switch -c x origin/feat1-base`, as
  agents do to start from what was pushed) inherits from the local branch for it: the local
  `feat1-base`, else the local branches that track `origin/feat1-base`. When the parent cannot be told (`git branch x` while worktrees on different
  branches share that commit), the branch stays unbound: run `gtix scope <name>` in it.
  `gtix scope -` binds a branch to the unscoped tickets (those of no feature yet).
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
- **The monitor follows the checked-out branch** (its header names it: `⎇ branch`, then the
  scope). When the branch changes to one without a scope (a new branch with nothing to
  inherit, a detached HEAD), it keeps the scope it showed, and the header says `kept: branch
  has no scope (7 b binds it)`; a branch with a scope takes over, and one bound to no scope
  (`gtix scope --clear`) shows every ticket.
- **The Scopes panel** of the monitor (`S`, or More ▾ → Scopes) lists every scope like
  lazygit lists branches: progress, ○●◎✓ counts, how many tickets are ready and blocked, how many of
  its tickets block us or wait on us, and the local branches bound to it. `enter` (or a tap)
  views a scope for this session without touching any binding — the header then says
  `viewing, branch ◇feature1`; `b` binds the checked-out branch to the selected scope. The list
  starts with `All tickets` (every scope) and ends with `(unscoped)`, to sort unscoped tickets
  into scopes; `▶` marks what the board shows, and the panel opens on it. Choosing what the
  board shows happens here only.

The monitor's Scopes and Boundary panels are described in [monitor.md](monitor.md); every
command's `--scope` and `-A/--all` flags in [commands.md](commands.md).
