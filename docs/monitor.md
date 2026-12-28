# Monitor

[← README](../README.md)

`gtix mon` is a live terminal dashboard you can leave open next to your agents: what is
next, who works on what branch, what waits for review, the critical path, blocked work, epic
progress and live activity, plus an Insights page of charts and a forecast. Mouse and touch
work too; narrow screens and phones get tabs. `gtix mon --once --width 120` prints a
plain snapshot, `gtix mon --sync 1m` also pulls and pushes.

![gtix mon: a scoped board, a ticket with its handoff, another team's scope and the insights charts](demo.gif)

## Keys

```
tab / shift+tab, ← / → (h / l), [ / ]   panels (tabs)    1..9   jump to a panel
z, or the panel's digit again  zoom: the panel alone on the whole screen, every row in sight;
                             digits and tab go on zoomed, back returns to the board
j / k, ↑ / ↓                 one row; past the last (first) row, or in an empty panel, on to the
                             next (previous) panel; they stop at the ends and at More
g / G                        first / last row
ctrl+d / ctrl+u (d / u)      half page            pgdn / pgup, f / b, space   page
enter                        open                 esc ⌫ q         one step back / clear filter
/                            search               s  sync   r  reload   v  layout   ?  help
                             (a Found panel lists every match, any status or scope, and every
                             panel is filtered; words all match: text, @person, #label, type:bug, p1)
esc ⌫ q twice on the board   quit: on every other screen they go back, step by step (help,
                             ticket, Insights, Settings, More panel, More menu, search); on the
                             board the first says "again to quit" (and warns about uncommitted
                             changes), any other key cancels it. ctrl+c quits at once
U, then U again              updates. With a newer gtix known (the ⬆ button first in the footer),
                             the first U asks, the second runs gtix upgrade in the background (any
                             other key: not now; q waits for it); restart the monitor to use it.
                             A gtix that upgrade cannot replace (Homebrew, a development build)
                             says what to run instead. With none known, the first U says so and
                             the second asks for the latest release now
+ - *                        a row whose ticket has children (▸): show them under it (▾), hide
                             them (on a child without open children: its parent's), every level
                             of the panel; tap ▸/▾ too. While searching, only matching children
                             are shown (those in other scopes tagged)
i                            Insights page (charts and forecast), moved around with the same keys:
                             its boxes are the panels, their items the rows; esc ⌫ q or i back
,                            Settings (also More ▾ → Settings), see below
a / x / R                    approve / reject (asks why) / submit for review the selected ticket
C / O / e                    close (asks why) / reopen / edit it;  M  copy it as markdown
y / Y                        copy its id / add its id to a list and copy the list, space-separated
                             (`gt-1 gt-2`; Y on an id already there takes it out, and leaves the
                             clipboard as it is when the list is left empty; y starts it over)
n                            new ticket (under the selected epic), opened to edit with e
4 E                          Epics panel (E zoomed)
7 S                          Scopes panel (S zoomed), the only place to choose what the board shows: All
                             tickets first, then every scope, (unscoped) last; ▶ marks the view
                             and the cursor opens on it. enter (or a tap) views it for this
                             session, b - set default for the checked-out branch (as gtix scope
                             <name>; on All tickets it clears the default, as gtix scope --clear),
                             / finds a scope: the list narrows as you type its name;
                             either goes back to the board, on Next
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
wheel (a swipe on touch terminals) scrolls the content — 2 rows in a panel, 1 entry in the More
menu, 3 lines in a ticket — and the selection keeps a margin of context from the edge
(lazygit's scrollOffMargin).

On a phone or any terminal under 110×30 the monitor switches to tabs: the primary panels
**Now** (in progress), **Review** and **Next** are stacked, full width and each as tall as its
tickets need (Next at most 8 rows, as on the dashboard, while other panels want room: it
scrolls), so all three stay in sight; the room they leave goes to the other panels with a tab
(Epics, Blocked, …), stacked below in the bar's order, so a tall screen shows more of the
board at once. The tab bar marks the focused one. A wider bar
names the tabs in full and shows the other panels (Epics, Blocked, …) as tabs too while they
fit, More always last. A narrower bar drops the counts first (the panel titles have them),
then shortens Review to Rev and More to ▾, so More keeps its button. A panel with a tab is part of the board: drawn as a box like Now,
Review and Next, `tab` / `→` reach it in the bar's order, and back on it asks to quit, as on
Now. **More ▾** lists only the panels without a tab and opens them one at a time at full
height, in the same box; back there returns to the menu, and back on the menu to the tab
you left for it or for one of its panels (Next when that tab is gone). A screen too short for three panels
shows the primary ones one at a time too. Rows use the width they get: on a wider screen the
Scopes rows draw a longer bar and name the counts (`○ 6 open · ● 0 in progress …`), the Epics
rows and a ticket's children a longer bar. Tap a tab, a ticket
or a menu entry to open it, and swipe a panel to scroll it (`--invert-scroll` or
`GTIX_INVERT_SCROLL=1` if your terminal sends the opposite direction). The footer labels are
buttons. In a ticket, tap a parent, dependency, blocked ticket or child to open it, and `[◀ …]`
to go back. The keys are those of Insights: `j` / `k` (`↓` / `↑`) select the related tickets
in turn (scrolling to them; past the first or last they scroll a line), `enter` opens the
selected one, and back (`esc`) returns to the ticket you came from, still selected, so the
tree is walked down and up. `tab` / `shift+tab` (`→` / `←`, `]` / `[`) move between the
sections: the top, then Relations, Handoff, Acceptance criteria, Description, Log (those the
ticket has); `1`..`9` jump to one (`1` the
top, `2` the first section below it). A child's first
line shows its parents up to the root (`↑ epic › feature`), and a tap there opens its parent;
a related ticket that has children of its own shows how many of them are closed (`▸3/7`). `v` switches
between tabs and the dashboard, the other one on every press (at first the screen's size
chooses). `gtix mon --once --width 48 --height 45 [--focus ready]` prints
exactly one such screen.

Every screen shows In progress (Now), In review and Ready (Next) first, in that order, and the
digits are the same on every screen and at every width: `1` Now, `2` Review, `3` Next, `4`
Epics, `5` Blocked, `6` Critical path, `7` Scopes, `8` Warnings, `9` Activity; a digit whose
panel the screen does not show does nothing. The tab bar, the More menu and the dashboard
order the panels the same way (a search's Found panel comes after Next, Boundary after Scopes,
Closed after Warnings, last in the dashboard's right column and after Activity in More; they
and the More menu have no digit: a search goes to Found, `m` opens More). `?` lists every view
with its key. The wide dashboard fills its two columns top down and left to right
in that order (Now, Review, Next and Epics on the left), with Activity below them at full
width; Next shows at most 8 rows there while a panel in its column wants room, and scrolls. Each panel's frame, and
each box on Insights, shows the digit that jumps to it, as in `╭─(1)───`.

| Panel         | Shows |
|---------------|-------|
| In progress   | assignee, branch, time since the last activity; idle longer than `--stale` (72h) is warned |
| In review     | tickets waiting for a reviewer |
| Ready · next  | open tickets whose dependencies are closed, epics excluded; the first row (▶) is `gtix next`: priority (raised to that of the work waiting on it), work of an epic in progress, an earlier milestone label (`m1`, `x-m2`), how many tickets finishing it unblocks, then age; put-off work ("later" labels such as `deferred`, `optional`, `*-later`) and work whose parent is closed come last |
| Epics         | progress over all descendants of every open epic (`type: epic`); a task with children shows them under it in the other panels (`+`) |
| Blocked       | each blocked ticket with the unresolved tickets it waits on |
| Critical path | the longest chain of unresolved dependencies, first step first, plus the tickets that unblock the most |
| Scopes        | every scope with progress, counts, cross-scope dependencies and bound branches; switch or bind from here |
| Boundary      | in a scope: other scopes' tickets we wait on, and theirs waiting on ours |
| Warnings      | missing references, dependency cycles, stale work, unreadable files |
| Closed        | the tickets of the view closed most recently, newest first; `O` reopens one |
| Activity      | the newest log entries across all tickets and clones |

The header shows the scope: `◇ feature1 · 42 of 635` (`◇ all scopes` while the Scopes panel's All tickets is the view), or a hint when the branch
is not bound. A scope whose tickets are all closed leaves the Scopes panel a day after its
last activity, which a rename or a switch to short ids is not (the Settings below change how long, or never); the panel's title says how many
it hides, `/` there still finds them, and the scope in view or the branch's always stays.

## Settings

`,` (or **More ▾ → Settings**) lists the monitor's settings, one per line with their choices, the
current one marked, and the selected one's explanation below: `j` / `k` select one, `enter` or `→` takes its next value, `←` the previous, a tap that
value; `esc` goes back. A change applies at once and is saved for every repository in the global
git config, as `gtix.monitor.<key>` (the update check as `gtix.updateCheck` and squashing as
`gtix.squash`, which every gtix command reads); a repository's own git config comes before it (the
screen says so when it does), and a flag given to `gtix mon` before both.

| Setting (key)                            | Choices                    | Default |
|------------------------------------------|----------------------------|---------|
| Hide finished scopes after (`hideFinishedScopes`) | never, 1h, 1d, 7d, 30d | 1d |
| Stale after (`stale`, `--stale`)          | 1d, 3d, 7d, 14d            | 3d |
| Sync every (`sync`, `--sync`)             | off, 1m, 5m, 15m           | off |
| Layout at start (`layout`)               | auto, tabs, dashboard      | auto |
| Update check (`gtix.updateCheck`; off: `GTIX_NO_UPDATE_CHECK=1`) | on, off | on |
| Squash on sync (`gtix.squash`): one commit for the changes a sync pushes | on, off | on |
| Short ids (this store): kept on the ticket branch for every clone, not in git config; on asks first (enter or `y` confirms; esc, `n` or `q` cancels), then runs `gtix ids short --yes` (syncs, shortens every ticket's id), off runs `gtix ids long` | off, on | off |
| Invert scroll (`invertScroll`, `--invert-scroll`) | off, on           | off |

`git config --global gtix.monitor.stale 2d` sets one by hand: durations take `d`, `h` and `m`.

## Insights

`i` (on a phone: **More ▾ → Insights**, or the `i stats` button) opens a scrollable page of
charts drawn from the ticket history: the creation and close times plus every logged status
change. On wide terminals (≥120 columns) the panels sit in two columns.
`gtix mon --once --width 200 --height 54 --focus insights` prints it.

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
workload panel to see the board filtered to it (`@ada`, `p1`, `type:bug`, `#ui`). The keys
are the board's: `tab` / `shift+tab`, `←` / `→` (`h` / `l`), `[` / `]` and `1`..`9` move
between boxes, `j` / `k` and the page keys between the items of a box (a chart without any is
one stop, its title), `enter` opens, `/` filters the board. Something is always selected, and
it stays on screen while the page scrolls.

Ids changed in the last two minutes are underlined. The monitor reloads every `--interval`
(2s) and only re-parses files whose size or mtime changed.
