#!/usr/bin/env python3
"""Turn new Meego (Feishu Project) to-dos into requests for a Super Agent.

Meego tells a person about work through its own bot, which no other bot can
read. This script reads the same list instead, the signed-in person's to-dos,
and posts what is new to a Super Agent's custom callback trigger:

- "started": a node the person owns is now in progress.
- "assigned" (only with announce_assigned): a node the person owns appeared,
  but its turn has not come yet.

A new work item puts most of its nodes on its owner's list at once, so one run
sends at most one request per work item, naming every node that is news.
The first run only records what is already there, so old to-dos start nothing.
Run it every couple of minutes (see README.md). Python 3.9+, standard library.
"""

import argparse
import fcntl
import hashlib
import hmac
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.request

PAGE_SIZE = 50
# A to-do must be absent this many polls in a row before it is forgotten, so
# one short read cannot make an old to-do look new again.
FORGET_AFTER = 3
SCOPES = ("in_progress", "not_started")
# bytedcli's code for a sign-in that is missing or expired. Every other failure
# seen so far (RPCRequestTimeout, EOF, 429, MEEGLE_AUTH_STATUS_UNAVAILABLE) is
# Meego's server or the network, and passes by itself.
SIGNED_OUT_CODES = {"MEEGLE_AUTH_REQUIRED"}
sleep = time.sleep  # tests replace it


class ReadError(RuntimeError):
    """A to-do page could not be read; signed_out says whether to sign in again."""

    def __init__(self, message, signed_out=False):
        super().__init__(message)
        self.signed_out = signed_out


def log(message):
    print(time.strftime("%Y-%m-%dT%H:%M:%S%z"), message, flush=True)


def load_config(path):
    with open(path, encoding="utf-8") as handle:
        config = json.load(handle)
    for key in ("callback_url", "secret"):
        if not str(config.get(key, "")).strip():
            raise SystemExit(f"{path}: {key} is required")
    config.setdefault("actor", "meego")
    config.setdefault("announce_assigned", False)
    config.setdefault("bytedcli", "bytedcli")
    config.setdefault("site", "https://meego.larkoffice.com")
    config.setdefault("max_events_per_run", 10)
    config.setdefault("max_pages", 20)
    config.setdefault("page_attempts", 3)
    config.setdefault("retry_delay_seconds", 5)
    config.setdefault("state", os.path.join(os.path.dirname(os.path.abspath(path)), "state.json"))
    return config


def error_codes(output):
    """The codes in bytedcli's JSON lines, such as MEEGLE_AUTH_REQUIRED."""
    codes = set()
    for line in output.splitlines():
        try:
            envelope = json.loads(line)
        except ValueError:
            continue
        if not isinstance(envelope, dict):
            continue
        for part in (envelope.get("error"), envelope.get("data")):
            if isinstance(part, dict) and part.get("code"):
                codes.add(str(part["code"]))
    return codes


def read_page(config, scope, page):
    """One page of one scope's to-dos, or a ReadError."""
    command = [config["bytedcli"], "--json", "meego", "todo", "list",
               "--action", "todo", "--todo-scope", scope, "--page", str(page)]
    try:
        done = subprocess.run(command, capture_output=True, text=True, timeout=120)
    except subprocess.TimeoutExpired:
        raise ReadError("bytedcli did not answer within 120 s") from None
    if done.returncode != 0:
        output = (done.stdout or "") + "\n" + (done.stderr or "")
        codes = error_codes(output)
        raise ReadError(f"bytedcli exited {done.returncode} ({', '.join(sorted(codes)) or 'no code'}): "
                        f"{(done.stderr or done.stdout).strip()[:300]}",
                        signed_out=bool(codes & SIGNED_OUT_CODES))
    try:
        envelope = json.loads(done.stdout)
        if envelope.get("status") != "success":
            codes = error_codes(done.stdout)
            raise ReadError(f"bytedcli: {json.dumps(envelope.get('error'), ensure_ascii=False)[:300]}",
                            signed_out=bool(codes & SIGNED_OUT_CODES))
        result = envelope["data"]["result"]
        if result.get("isError"):
            raise ReadError(f"Meego: {json.dumps(result.get('content'), ensure_ascii=False)[:300]}")
        return json.loads(result["content"][0]["text"])
    except (ValueError, KeyError, IndexError, TypeError, AttributeError) as error:
        raise ReadError(f"unexpected bytedcli output: {error}: {done.stdout.strip()[:300]}") from None


def read_page_patiently(config, scope, page):
    """read_page, tried again after a short wait unless the sign-in is gone.

    Meego's server times out, drops the connection or rate-limits a few
    requests in a hundred, and one run reads several pages, so without this
    a blip on any page fails the whole run."""
    attempts = max(1, int(config.get("page_attempts", 3)))
    for attempt in range(1, attempts + 1):
        try:
            return read_page(config, scope, page)
        except ReadError as error:
            if error.signed_out or attempt == attempts:
                raise
            sleep(float(config.get("retry_delay_seconds", 5)) * attempt)


def read_todos(config, scope):
    """Every to-do in one scope, or a ReadError: a partial list is never used."""
    items = []
    for page in range(1, int(config["max_pages"]) + 1):
        body = read_page_patiently(config, scope, page)
        batch = body.get("list") or []
        items.extend(batch)
        if len(batch) < PAGE_SIZE or len(items) >= int(body.get("total") or 0):
            return items
    raise ReadError(f"more than {config['max_pages']} pages of {scope} to-dos")


def todo_key(item):
    work = item.get("work_item_info") or {}
    node = item.get("node_info") or {}
    sub = item.get("sub_task_info") or {}
    parts = [item.get("project_key", ""), str(work.get("work_item_id", "")), node.get("node_state_key", "")]
    if sub.get("id"):
        parts.append(f"sub{sub['id']}")
    return ":".join(parts)


def work_item_of(item):
    return item.get("project_key", ""), str((item.get("work_item_info") or {}).get("work_item_id", ""))


def node_line(item):
    node = item.get("node_info") or {}
    sub = item.get("sub_task_info") or {}
    schedule = item.get("schedule") or {}
    line = f"- {node.get('node_name') or '(unnamed)'} (node_state_key {node.get('node_state_key', '')})"
    if sub.get("id"):
        line += f", subtask {sub.get('name') or '(unnamed)'} (id {sub['id']})"
    if schedule.get("start_time") or schedule.get("end_time"):
        line += f", scheduled {schedule.get('start_time') or '?'} to {schedule.get('end_time') or '?'}"
    return line


def describe(config, events):
    """Title and text of one request about one work item's news.

    events are (key, event, item) for nodes of the same work item."""
    item = events[0][2]
    work = item.get("work_item_info") or {}
    kind = work.get("work_item_type_key") or "story"
    url = f"{config['site'].rstrip('/')}/{item.get('project_key', '')}/{kind}/detail/{work.get('work_item_id', '')}"
    started = [item for _, event, item in events if event == "started"]
    assigned = [item for _, event, item in events if event == "assigned"]
    if started:
        headline = ("A node you own on this Meego work item is now in progress." if len(started) == 1
                    else f"{len(started)} nodes you own on this Meego work item are now in progress.")
    else:
        headline = "This Meego work item now has nodes assigned to you. Their turn has not come yet."
    lines = [
        headline,
        f"Work item: {work.get('work_item_name', '')}",
        f"URL: {url}",
        f"Space: {item.get('project_name', '')} (project_key {item.get('project_key', '')})",
        f"Type: {kind}, work_item_id {work.get('work_item_id', '')}",
    ]
    if started:
        lines.append("In progress now:")
        lines += [node_line(item) for item in started]
    if assigned:
        lines.append("Assigned to you, not started yet:")
        lines += [node_line(item) for item in assigned]
    return work.get("work_item_name", ""), "\n".join(lines)


def group(events):
    """events grouped by work item, those with a started node first."""
    groups = {}
    for event in events:
        groups.setdefault(work_item_of(event[2]), []).append(event)
    ordered = list(groups.values())
    ordered.sort(key=lambda batch: not any(event == "started" for _, event, _ in batch))
    return ordered


def post(config, payload):
    body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
    signature = hmac.new(config["secret"].encode("utf-8"), body, hashlib.sha256).hexdigest()
    request = urllib.request.Request(config["callback_url"], data=body, method="POST", headers={
        "Content-Type": "application/json", "X-AgentMux-Signature": "sha256=" + signature,
    })
    # The callback is on this machine; a proxy from the environment must not see it.
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    with opener.open(request, timeout=15) as response:
        return json.loads(response.read() or b"{}")


def load_state(path):
    try:
        with open(path, encoding="utf-8") as handle:
            return json.load(handle)
    except FileNotFoundError:
        return {"baseline": False, "todos": {}, "failures": 0}


def save_state(path, state):
    temporary = path + ".tmp"
    with open(temporary, "w", encoding="utf-8") as handle:
        json.dump(state, handle, ensure_ascii=False, indent=1)
    os.replace(temporary, path)


def plan(state, current, now, announce_assigned=True):
    """Update state["todos"] from the current lists and return the events due.

    current maps key -> (scope, item). An event is (key, event, item). Without
    announce_assigned a node waiting for its turn is news only once it starts."""
    todos = state["todos"]
    events = []
    for key, (scope, item) in current.items():
        known = todos.get(key)
        if known is None:
            # Before the baseline everything counts as already announced.
            todos[key] = {"scope": scope, "since": now, "missing": 0, "sent": None if state["baseline"] else scope}
            if state["baseline"] and scope == "in_progress":
                events.append((key, "started", item))
            elif state["baseline"] and announce_assigned:
                events.append((key, "assigned", item))
            continue
        known["missing"] = 0
        if known["scope"] != scope:
            known["scope"], known["since"] = scope, now
            if scope == "not_started" and known.get("sent"):
                # Rolled back: its next turn is news again.
                known["sent"] = "not_started"
        # A node whose turn came after it was announced as assigned is news too.
        if scope == "in_progress" and known.get("sent") != "in_progress":
            events.append((key, "started", item))
        elif known.get("sent") is None and announce_assigned:
            events.append((key, "assigned", item))
    for key in [key for key in todos if key not in current]:
        todos[key]["missing"] = todos[key].get("missing", 0) + 1
        if todos[key]["missing"] >= FORGET_AFTER:
            del todos[key]
    return events


def failure_report(config, error, failures, now):
    """The one request that tells the agent polling has stopped working."""
    if getattr(error, "signed_out", False):
        cause = ("The Meego sign-in on this machine is missing or has expired. "
                 "Tell the owner to sign in again with `bytedcli meego login`.")
    else:
        cause = ("Meego's server keeps timing out, dropping the connection or rate-limiting, "
                 "although every page is already retried. The sign-in is fine: nobody needs to log in again. "
                 "Tell the owner new to-dos are delayed; the poller keeps trying and says when it recovers.")
    return {
        "id": f"read-failure:{now}", "thread": "poller", "actor": config["actor"],
        "title": "Meego to-do polling is failing",
        "text": f"The Meego to-do poller on this machine has not been able to read the to-do list for "
                f"{failures} runs in a row, so new Meego work is not arriving. {cause} "
                f"Do not start other work for this.\nLast error: {error}",
    }


def run(config, dry_run=False):
    state = load_state(config["state"])
    now = int(time.time())
    try:
        current = {}
        for scope in reversed(SCOPES):  # in_progress last, so it wins a tie
            for item in read_todos(config, scope):
                current[todo_key(item)] = (scope, item)
    except Exception as error:  # the list is unknown: change nothing
        state["failures"] = state.get("failures", 0) + 1
        log(f"read failed ({state['failures']} in a row): {error}")
        # Say so once, after it has clearly stopped being a blip.
        if state["failures"] == int(config.get("report_failures_after", 5)) and not dry_run:
            try:
                post(config, failure_report(config, error, state["failures"], now))
                state["reported"] = True
            except Exception as post_error:
                log(f"could not report the failure: {post_error}")
        if not dry_run:
            save_state(config["state"], state)
        return 1
    if state.pop("reported", False) and not dry_run:
        # The agent told the owner new to-dos were stuck; close that loop.
        try:
            post(config, {
                "id": f"read-recovered:{now}", "thread": "poller", "actor": config["actor"],
                "title": "Meego to-do polling works again",
                "text": f"The Meego to-do poller on this machine can read the to-do list again after "
                        f"{state.get('failures', 0)} failed runs. New Meego work arrives as usual; to-dos that "
                        "appeared meanwhile come in this run or the next. Tell the owner briefly; do not start other work for this.",
            })
        except Exception as post_error:
            log(f"could not report the recovery: {post_error}")
    state["failures"] = 0
    first_run = not state["baseline"]
    events = plan(state, current, now, bool(config.get("announce_assigned")))
    state["baseline"] = True
    if first_run:
        log(f"first run: recorded {len(current)} existing to-dos, nothing sent")
    batches = group(events)
    sent = 0
    for batch in batches:
        if sent >= int(config["max_events_per_run"]):
            log(f"{len(batches) - sent} more work items wait for the next run")
            break
        title, text = describe(config, batch)
        project_key, work_id = work_item_of(batch[0][2])
        event = "started" if any(event == "started" for _, event, _ in batch) else "assigned"
        # The same news gets the same id, so a retry after a lost answer is
        # dropped by the trigger as a duplicate.
        news = sorted(f"{key}:{kind}:{state['todos'][key]['since']}" for key, kind, _ in batch)
        digest = hashlib.sha256("\n".join(news).encode("utf-8")).hexdigest()[:16]
        payload = {
            "id": f"{project_key}:{work_id}:{event}:{digest}", "thread": f"{project_key}:{work_id}",
            "actor": config["actor"], "title": title, "text": text,
        }
        if dry_run:
            log(f"would send {event} ({len(batch)} nodes): {title} [{payload['id']}]")
            continue
        try:
            answer = post(config, payload)
        except (urllib.error.URLError, OSError, ValueError) as error:
            log(f"callback failed, will retry next run: {error}")
            break
        for key, _, _ in batch:
            state["todos"][key]["sent"] = state["todos"][key]["scope"]
        sent += 1
        log(f"sent {event} ({len(batch)} nodes): {title} [{payload['id']}] accepted={answer.get('accepted')}")
    if not dry_run:
        save_state(config["state"], state)
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    parser.add_argument("--config", default=os.path.expanduser("~/.agentmux/meego-todo/config.json"))
    parser.add_argument("--dry-run", action="store_true", help="read and compare, but send and save nothing")
    args = parser.parse_args()
    config = load_config(args.config)
    lock = open(config["state"] + ".lock", "w")
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except OSError:
        log("another run is still going; skipping")
        return 0
    return run(config, args.dry_run)


if __name__ == "__main__":
    sys.exit(main())
