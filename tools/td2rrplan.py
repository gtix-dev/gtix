#!/usr/bin/env python3
"""Convert a td issue database into rrplan import JSON.

    python3 -I tools/td2rrplan.py path/to/.todos/issues.db > td.json
    rrplan import td.json

The database is opened read-only. Mapping:
    issues            -> tickets (ids kept; soft-deleted issues skipped)
    P0..P4            -> priority 0..4
    labels            -> labels;  parent_id -> parent;  created_branch -> branch
    issue_dependencies (depends_on) -> deps
    implementer / reviewer session  -> assignee / reviewer (session name, else id)
    status blocked or other td-only states -> open + label "td-<status>"
    logs, comments, handoffs, reviews -> log entries (kinds kept: progress, decision, ...)
    action_log status changes         -> "status" log entries (from/to), for cycle and review times
"""
import json
import re
import sqlite3
import sys
from datetime import datetime

STATUSES = {"open", "in_progress", "in_review", "closed"}
TYPES = {"task", "bug", "feature", "epic", "chore"}
TIME = re.compile(r"(\d{4}-\d\d-\d\d)[ T](\d\d:\d\d:\d\d)(\.\d+)?\s*(Z|[+-]\d\d:?\d\d)?")


def ts(value):
    """td stores Go time.String() output; turn it into RFC 3339."""
    if not value:
        return None
    m = TIME.match(str(value))
    if not m:
        return None
    date, clock, frac, zone = m.groups()
    zone = zone or "Z"
    if zone != "Z" and ":" not in zone:
        zone = zone[:3] + ":" + zone[3:]
    return f"{date}T{clock}{(frac or '')[:7]}{zone}"


def when(rfc3339):
    return datetime.fromisoformat(rfc3339.replace("Z", "+00:00"))


def text(value):
    return value.decode() if isinstance(value, bytes) else (value or "")


def status_of(data):
    """The issue status in an action_log record; review actions nest the issue under "issue"."""
    d = json.loads(data or "{}")
    if not isinstance(d, dict):
        return None
    return d.get("status") or (d.get("issue") or {}).get("status")


def as_rrplan(status):
    """td-only states such as blocked count as open, as for the current status."""
    if not status:
        return None
    return status if status in STATUSES else "open"


def main(path):
    db = sqlite3.connect(f"file:{path}?mode=ro", uri=True)
    db.row_factory = sqlite3.Row
    names = {r["id"]: r["name"] or r["id"] for r in db.execute("select id, name from sessions")}
    actor = lambda sid: names.get(sid, sid) if sid else ""

    deps, logs = {}, {}
    for r in db.execute("select issue_id, depends_on_id from issue_dependencies where relation_type = 'depends_on'"):
        deps.setdefault(r["issue_id"], []).append(r["depends_on_id"])

    def add(issue, when, who, kind, msg="", **extra):
        if when := ts(when):
            logs.setdefault(issue, []).append({"ts": when, "actor": actor(who), "kind": kind, "msg": msg, **extra})

    for r in db.execute("select issue_id, session_id, type, message, timestamp from logs where issue_id != ''"):
        add(r["issue_id"], r["timestamp"], r["session_id"], r["type"] or "progress", text(r["message"]))
    for r in db.execute("select issue_id, session_id, text, created_at from comments"):
        add(r["issue_id"], r["created_at"], r["session_id"], "comment", text(r["text"]))
    for r in db.execute("select * from handoffs"):
        lists = {k: json.loads(text(r[src]) or "[]") for k, src in
                 (("done", "done"), ("remaining", "remaining"), ("decisions", "decisions"), ("uncertain", "uncertain"))}
        add(r["issue_id"], r["timestamp"], r["session_id"], "handoff", handoff={k: v for k, v in lists.items() if v})
    for r in db.execute("select issue_id, reviewer_session, decision, summary, created_at from issue_reviews"):
        add(r["issue_id"], r["created_at"], r["reviewer_session"], "review", f"{r['decision']}: {text(r['summary'])}".strip(": "))

    # Status history: td records every transition in action_log with the issue before and
    # after (nested under "issue" for review actions); "approve" may leave the new status
    # out, it closes the issue.
    for r in db.execute("select entity_id, session_id, action_type, previous_data, new_data, timestamp "
                        "from action_log where entity_type = 'issue' and not undone"):
        try:
            before, after = status_of(r["previous_data"]), status_of(r["new_data"])
        except ValueError:
            continue
        if r["action_type"] == "approve" and not after:
            after = "closed"
        before, after = as_rrplan(before), as_rrplan(after)
        if before and after and before != after:
            add(r["entity_id"], r["timestamp"], r["session_id"], "status", r["action_type"], **{"from": before, "to": after})

    live = {r["id"] for r in db.execute("select id from issues where deleted_at is null")}
    out = []
    for r in db.execute("select * from issues where deleted_at is null order by created_at"):
        status, labels = r["status"], [l for l in (r["labels"] or "").split(",") if l]
        if status not in STATUSES:
            labels.append(f"td-{status}")
            status = "open"
        prio = str(r["priority"] or "P2").upper().lstrip("P")
        created = ts(r["created_at"])
        t = {
            "id": r["id"],
            "title": r["title"],
            "status": status,
            "type": r["type"] if r["type"] in TYPES else "task",
            "priority": int(prio) if prio.isdigit() and int(prio) <= 4 else 2,
            "labels": labels,
            "parent": r["parent_id"] if r["parent_id"] in live else "",
            "deps": [d for d in deps.get(r["id"], []) if d in live],
            "assignee": actor(r["implementer_session"]) if status != "open" else "",
            "reviewer": actor(r["reviewer_session"]),
            "branch": r["created_branch"] or "",
            "created": created,
            "updated": ts(r["updated_at"]) or created,
            "acceptance": text(r["acceptance"]),
            "description": text(r["description"]),
            "log": sorted(logs.get(r["id"], []), key=lambda e: when(e["ts"])),
        }
        if closed := ts(r["closed_at"]):
            t["closed_at"] = closed
        # td's updated_at can lag behind the newest log entry; rrplan's "updated" is the
        # conflict tie-breaker, so make it at least the last activity.
        if t["log"] and when(t["log"][-1]["ts"]) > when(t["updated"]):
            t["updated"] = t["log"][-1]["ts"]
        out.append(t)
    json.dump(out, sys.stdout, ensure_ascii=False)
    print(f"converted {len(out)} issues, {sum(len(t['log']) for t in out)} log entries", file=sys.stderr)


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    main(sys.argv[1])
