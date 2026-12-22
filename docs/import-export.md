# Importing and exporting

[← README](../README.md)

`gtix import` reads tickets from gtix JSON or GitHub issues (as `gh` prints them), all
checked before anything is written; `gtix export` writes JSON (a full backup), Markdown
or a self-contained HTML page for people who do not use the terminal.

## Import

`gtix import <file>` adds tickets from a file. The whole file is checked first (ids,
statuses, types, priorities, scopes, labels, log entry kinds, sizes, times), nothing is written when something is
wrong, and the import is one commit. A ticket whose id exists stops the import;
`--skip-existing` skips it. The importers only read files: nothing is fetched.

- `--from gtix` (default): a JSON array, each element a ticket as `gtix query --json` prints
  it, plus a `log` array of entries: what `gtix export` writes.
- `--from github`: issues as `gh` prints them (`gh issue view N --json ...` for one):

  ```sh
  gh issue list --state all --limit 10000 \
    --json number,title,body,state,labels,assignees,author,createdAt,updatedAt,closedAt,milestone,comments,url > issues.json
  gtix import --from github issues.json
  ```

  Issue 12 becomes `<prefix>-gh12` (`show gh12` finds it). Labels like `bug`, `enhancement`,
  `type: chore` set the type, `P1` or `priority: high` the priority; the other labels and the
  milestone become labels (a milestone named like `m1` ranks the work; spaces, commas and
  semicolons become dashes, a label of nothing else is dropped, and one gtix still cannot
  keep, such as one longer than 100 bytes, is left out with a note). The first assignee
  is the assignee, the issue URL a link, and the log has the creation, the comments and the
  closing with their authors and times. Run it again with `--skip-existing` to add only the
  issues opened since: imported issues are recognised by their URL. A second repository
  into the same store needs its own `GTIX_PREFIX`.

## Export

`gtix export` writes the tickets of the scope (`-A` every scope, `-c` closed ones too) to
stdout or to a file (`-o`):

- `-f json` (default): every field and the whole log of each ticket, the format
  `gtix import` reads. `gtix export -A -c -o all.json` is a full backup.
- `-f md`: one Markdown document: counts by status, then the tickets by status.
- `-f html`: one self-contained page (no scripts, nothing loaded from elsewhere, light and
  dark, readable on a phone) for people who do not use the terminal: counts, the critical
  path, epic progress and a board where each ticket opens to its description, acceptance
  criteria, dependencies and latest log entries.

The counts, the critical path and epic progress cover the whole plan; closed tickets left
out without `-c` still count.
