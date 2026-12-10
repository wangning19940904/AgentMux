# Agents

AgentMux has one kind of agent. An agent has an identity, a home with its
memory and Tickets, a **brain**, its **sources**, and a **worker policy**. The
brain answers directly when it can and starts workers, as Tickets, when it
cannot. Older versions had two kinds: regular Agents bound to channels, and
Super Agents, persistent routers. Both are now this one kind, and the rest of
this document still says "Super Agent" for the parts that only routed agents
used before. The design follows DeepSeek's
[dsh-superagent](https://github.com/deepseek-ai/dsh-superagent-prototype)
prototype, simplified to run inside the AgentMux daemon.

## One kind of agent

- **Record.** An agent is a `super_agents` row (`core.SuperAgent`).
  `router_agent_id` names its brain: an Agent instance (`agent_instances`) with
  the framework, model, approval mode, working directory, MCP servers and skills
  the brain runs with.
- **Creating an agent** in the Console or with `POST /api/v1/agent-instances`
  saves the brain and an agent record with **the same id**, in act mode and with
  no worker policy. Channel bindings, grants, `/api/v1/invocations` and
  `/v1/responses` keep naming that id. Nothing creates a regular agent any more.
- **Upgrading.** When the daemon starts, every Agent instance that is no agent's
  brain gets a record with its id: act mode, enabled as the instance was, and no
  workers. Router agents (`sar_*`) and auto workers (`saw_*`) belong to their
  agent and get none, and an ordinary Agent a Super Agent already routed with
  stays that Super Agent's brain. The step only inserts, so starting again
  changes nothing and no instance, channel binding, conversation or grant changes.
- **Channel sources.** Each channel bound to the brain (`channels.agent_id`) is a
  source of kind `channel`, with id `channel:<channel id>`. It is read from the
  binding every time and never stored; bind channels in the agent's settings. The
  channel's own reply scope decides who reaches the brain, exactly as before:
  there is no allowed list, and observe mode does not hold back the brain's reply.
- **Chats run through the channel engine.** A message on a bound channel is a
  normal channel turn, with streaming replies, the per-conversation queue,
  steering, approval cards and `/` commands. When the agent has a worker policy
  (worker frameworks or a roster), the engine puts a brief before the message: the
  roster, the conversation's Tickets, the operator's rules, the memory index and
  how to start a worker. The brain ends its reply with an action block to act; the
  block is hidden from the chat while the reply streams, and AgentMux carries it
  out after the turn completes, with the same checks as a router's. A turn that
  is stopped or times out starts nothing. An agent with no worker policy gets no
  brief, so its turns are what they were before agents could start workers.
- **Tickets from a chat** report back to that chat: when a worker finishes a
  turn, the brain gets a ticket update, as a router turn outside the chat's
  conversation, and its reply is posted in the chat's thread.
- **Deleting** an agent with `DELETE /api/v1/agent-instances` or
  `DELETE /api/v1/super-agents` stops its Tickets, removes its records and its own
  brain, and leaves its channels without an agent. Its home stays on disk.
- **The Console** has one Agents page. Each row shows what the agent does besides
  chatting, and opens its workers, triggers and Tickets. Agents that answer with a
  router agent, as Super Agents did, are rows of their own.

## Flow

```
Trigger source -> gate (allowed list) -> stored once -> router turn -> reply, and an action
  accept  -> new Ticket -> worker (local or remote) -> reply where it came from
  attach  -> input to a Ticket on the same thread
  stop    -> cancel a Ticket on the same thread
  none    -> only the router's reply, if it wrote one ("answered"), or nothing ("ignored")
```

An addressed event from a sender who is not allowed is recorded with its reason, and stops there. Ordinary traffic that addresses nobody and belongs to no Ticket is not stored.

When no available worker can do the work, the router tells the sender. An action the host rejects, such as a worker that is not on the roster, fails the event and also tells the sender.

## The router's turn

- **One conversation per thread.** Events on a thread go, one at a time, to the same
  router conversation, so it remembers what was said there. What should outlive a thread
  belongs in its memory.
- **The charter comes with every event**, not as a system prompt, which Cursor and Gemini
  ignore. It says what the router is for, what its directory holds, how to keep its
  memory, how to treat untrusted text, and how to answer. The operator's routing rules,
  the roster, the thread's Tickets with their folders, `memory/MEMORY.md` (up to 8,000
  characters) and the event follow it. The charter is built from prompt parts; see
  [Prompt parts](#prompt-parts).
- **The final message is the reply**, sent where the event came from. An empty message
  sends nothing. To have AgentMux act, the router ends the message with one block, which
  is removed before the reply is sent:

  ```
  <agentmux-action>
  {"action":"accept","worker_id":"auto:codex","title":"…","instructions":"…","reason":"…"}
  </agentmux-action>
  ```

  `accept` starts a Ticket, `attach` passes the event to a Ticket on the thread with the
  router's optional note, and `stop` stops one. An `accept` may say what done means, and
  `review` judges a Ticket whose worker finished a turn; see
  [Owning a Ticket](#owning-a-ticket). `follow_up` and `cancel_timer` set
  and withdraw a wake-up; see [Follow-ups](#follow-ups). An `accept` may say where it
  may run (`machine_policy`, see [Placement](#placement)), and `plan` proposes several
  Tickets for the requester's approval; see
  [Plans](#plans-cost-tiers-and-remembered-approvals). `race` starts several attempts
  at the same work and `pick` keeps the best one; see [Races](#races). `post` may carry
  `questions` with options; see [Questions with options](#questions-with-options).
  `answer` answers a question a worker asked mid-turn; see
  [Worker questions](#worker-questions). An `accept` may name `skills`, `context`
  and `mcp_servers` for its worker; see [Shared library](#shared-library). `reason` goes to the audit log. A JSON-only
  answer in the form routers used before is still read as an action.
- **Memory** is files in `memory/`, indexed by `memory/MEMORY.md`, which the router
  keeps. A read-only router can read it but not change it.
- **Persona.** `PERSONA.md` in the agent's home is its standing character and role. AgentMux
  seeds it when it is missing and never overwrites it; the router may edit it, and a
  person reads and edits it on the agent's page in the Console
  (`GET`, `PUT /api/v1/super-agents/persona`, at most 6,000 characters). Once someone
  wrote it, the router and the chat brain are shown it with every event, after the
  charter and the operator's routing rules, under a note that it ranks below them and
  below AgentMux's checks; the seed itself is not shown. Its first paragraph (past
  headings, at most 300 characters) is the default `description` of the agent's network
  card when neither the agent nor the card's owner wrote one, on creating the card or
  saving it with an empty description; the owner's text always wins, and the card keeps
  its visibility (new cards start private), so nothing is published by writing a persona.
  An agent on another machine of the fleet does not lend its persona to a card.
- **Memory guardrails.** The brain writes its memory with its own tools, so AgentMux checks
  around each brain turn (router and chat) instead of each write. It compares `memory/*.md`
  and `PERSONA.md` with how it last left them, then:
  - **tags** each line the turn added or changed in `memory/` with ` · from: <who>
    (<source>)` when the turn was not the owner's. The owner's turns are requests from the
    Console and events from an actor listed in the agent's `memory_owners` (the
    triggers' own identities: Feishu open_ids, Slack user ids, GitHub logins, email
    addresses; set in the form's advanced settings). AgentMux's own events speak for
    whoever asked for their Ticket's work; a party of another owner is tagged as such.
    Blank lines, headings, code blocks and lines already tagged are left as they are.
    When turns of one agent overlap, a line stays untagged only if every turn that could
    have written it was the owner's.
  - **keeps the earlier version** of every file a turn changed, and of `PERSONA.md`
    saved in the Console, in `<state>/memory-history/<agent>/`, outside the home where the
    brain works: at most 50 per file, for 90 days. The agent's page lists them under
    Memory history (`GET /api/v1/super-agents/memory/history?agent_id=&file=[&version=]`)
    and restores one (`POST /api/v1/super-agents/memory/restore`
    `{agent_id, file, version}`); what the file held is kept as a version first.
  - AgentMux never rewrites what a topic says beyond the tags.
- **Forgetting.** The index travels with every event, so a topic nobody needs any more
  costs context for ever. The memory therefore has two tiers: `memory/<topic>.md`, whose
  line is in `memory/MEMORY.md` and shown with every event, and `memory/cold/<topic>.md`,
  whose line is in `memory/cold/MEMORY.md` and not shown. Below the index the brain is
  told how many topics are cold and where their index is.
  - A topic is **used** when the brain opens it (a tool call of the brain whose input
    names `memory/<name>`, whatever the tool) or changes it. At the end of a brain turn,
    with no other turn of the agent running, a hot topic unused for `cool_after_days`
    (30) **goes cold** with its index line, and a cold topic used since **comes back**.
    A topic whose index line holds `#keep` never goes cold: use it for a topic whose line
    alone says what to do, which the brain follows without ever opening the file.
  - Time alone forgets nothing. The brain must also have worked, on a third as many
    days as the period has (10 of 30), without using the topic, so an agent nobody wrote
    to for a while does not come back to an empty index.
  - Nothing is deleted unless the agent sets `delete_after_days`: a topic cold and
    unopened that long is then removed, and its last version stays in the memory history
    for 90 days. Every move is in the history too, so a person can see why and undo it.
  - The agent's `memory_forgetting` (`{disabled, cool_after_days, delete_after_days}`,
    in the form's advanced settings) sets the pace or turns it off.
  - Opening is seen on the observation bus. With observability off, or while no tool
    call of the brain has arrived with its input for `cool_after_days`, nothing goes cold
    or is deleted, since every topic would look unused; when tool calls are seen again,
    every clock starts again. A search across the whole folder names no file and counts
    for none.
  - The agent's page lists the topics by tier with when each was last used
    (`GET /api/v1/super-agents/memory/topics?agent_id=`), and a person can send one to
    cold storage or bring it back (`POST /api/v1/super-agents/memory/topics/move`
    `{agent_id, file, cold}`).

## Follow-ups

An agent can act because time passed. The router sets a follow-up for itself, and
AgentMux wakes it on the same thread when the follow-up is due:

```
<agentmux-action>
{"action":"follow_up","in":"18h","note":"Check whether Li approved the migration.","ticket_id":"tkt_…"}
</agentmux-action>
```

- **When.** `in` takes minutes, hours or days (`30m`, `18h`, `3d`, `1d12h`). `at`
  takes a time with an offset, such as `2026-11-15T09:00:00+08:00`; a time without
  one is read in the daemon's zone. Exactly one is given. Every event tells the
  router the daemon's time as `NOW`.
- **What.** `note` is required: it is what the router reads when it is woken.
  `ticket_id` is optional and names the Ticket the follow-up is about.
- **A due follow-up is an event**, never a turn of its own. AgentMux stores it as a
  Trigger of kind `timer` on the thread it was set on, so it runs in that thread's
  router conversation, in order with the thread's other events, and the router's
  reply goes where the thread's replies go. An empty reply sends nothing. A
  follow-up that fires more than two minutes late says how late it is.
- **Still set.** Each event lists the follow-ups still set on its thread under
  `TIMERS ON THIS THREAD`. `{"action":"cancel_timer","timer_id":"stm_…"}` withdraws
  one of them; a timer on another thread is refused, and one that already fired or
  was cancelled is left as it is.
- **Fired once.** A daemon that stops while a follow-up fires stores no second
  event when it starts again. Follow-ups that came due while the daemon was down,
  or while the agent was disabled, fire late.
- **Stopping a Ticket** cancels the follow-ups about it.
- **Observe mode** records "would follow_up" and sets nothing.
- **The Console** lists an agent's follow-ups between its Tickets and its events,
  once it has any: those still set, each with a cancel button, then those that
  fired or were cancelled in the last 72 hours.
- **When the router fails** on a follow-up after its retries, the event is recorded
  as failed. Nothing is sent, and the note is not passed to a worker.
- **In a chat**, a brain with a worker policy sets follow-ups the same way. The
  follow-up reaches it as a router turn outside the chat's conversation, like a
  ticket update, and its reply is posted in the chat's thread.

The host limits them, whatever the router asks for:

| Limit | Value |
| --- | --- |
| Follow-ups set on one thread | 5 |
| Follow-ups set by one agent | 50 |
| Shortest delay | 1 minute |
| Longest delay | 90 days |
| Note length | 2,000 characters; longer notes are cut |
| Follow-ups fired per agent in 24 hours | 200; further ones wait, and the activity response says so in `timer_warning` |

A follow-up may set another, which is how "check every hour until it merges"
works. The 24-hour limit is what bounds such a chain.

## Daily reports

An agent can write a report of its day. The agent record's `daily_report`
says when and where:

```json
"daily_report": {"enabled": true, "at": "09:00", "timezone": "Asia/Shanghai", "to": "chat:oc_…", "always": false}
```

- **When.** `at` is a local time, `HH:MM`, 09:00 when empty, in `timezone`, the
  daemon's zone when empty. A report covers the time since the previous one: a
  day, or up to a week after a gap. One that comes due while the daemon is down is
  sent late, but not more than 6 hours late; the next report then covers the time.
  Turning the report on after today's time starts with tomorrow's.
- **Where.** `to` is a place as a post names it: `chat:<id>` for a Feishu group,
  or for another Feishu chat where a person has written to the agent, such as a
  direct chat with its bot; `person:<login>` or `agent:<id>` for an AgentMux
  direct message; or
  `github:<owner/repo>#<number>`. It is resolved when the report is sent; a place
  that cannot be reached is named in the report, which stays in the activity.
  Without `to`, the report stays in the activity only.
- **What.** AgentMux gathers the facts from its own records: every Ticket that
  finished, failed, stopped or is still open, with its outcome; people's events by
  outcome and the events that failed; what allowed senders said on each thread and
  what the agent answered; work sent back for rework and blocking independent
  reviews; the files the brain changed in its `memory/`, as they are now; the
  lessons of earlier reports that people confirmed or rejected; what needs a
  person (failed Tickets, Tickets waiting on a person's decision, stalled or
  orphaned Tickets, plans waiting for approval, asks waiting for an answer,
  replies that could not be delivered, lessons nobody has decided for up to a
  week); the follow-ups due in the next 24 hours; and frameworks that are failing
  or at a usage limit. It stores them as an event of kind `daily_report` on the
  thread `report:daily`, so the brain sees its earlier reports there.
- **The report's parts.** The brain answers with one `report` action:

  ```json
  {"action": "report",
   "summary": "…",
   "tasks": [{"title": "…", "status": "done|in_progress|waiting|failed|stopped", "next": "…", "detail": "…", "ticket_ids": ["tkt_…"]}],
   "lessons": [{"kind": "rule|procedure|preference|fact", "title": "…", "when": "…", "detail": "…", "why": "…", "source": "…", "file": "memory/….md"}],
   "needs_attention": [{"title": "…", "who": "…", "action": "…", "detail": "…", "ticket_ids": []}],
   "other": ["…"]}
  ```

  The short fields are what a chat shows: `summary` (three sentences at most),
  every `title`, a task's `next`, a lesson's `when`, and an item's `who` and
  `action`. The brain writes them for someone outside the Tickets: things by
  what they are instead of ticket and merge request numbers, versions and
  hashes; nothing about how the work was checked; one fact per sentence. Each
  `detail` is for the Console.
  - `tasks` has one entry per piece of work as a person would name it, with the
    Tickets that belong to it in `ticket_ids`; a Ticket of the time that no task
    names is added from AgentMux's records.
  - `lessons` are rules that should change how the agent acts, five at most
    (AgentMux keeps eight): `title` is the rule as an instruction, `when` the
    situation it applies to, `detail` what to do (every step of a procedure),
    `why` the reason. What happened that day is a task, not a lesson. `file`
    names the memory file of a lesson the brain has already saved; a lesson
    without one is in nobody's memory yet.
  - `needs_attention` is only what a person must do, decide or answer: `action`
    says exactly what, and `detail` gives the background.

  An answer without a `report` action is kept and sent as plain text.
- **Kept reports.** AgentMux keeps an agent's last 60 reports in its settings,
  and the Console shows them in full under the agent's **Reports**: every task
  with its state and detail, each lesson with when it applies, what to do and
  why, and what needs a person with its background and the Tickets and plans it
  names.
- **As a card.** A report with parts goes to a Feishu chat as a short card: the
  summary over the counts of tasks by state, up to 5 things that need a person
  with what each should do, the tasks by name (up to 8 that are not done,
  failures first, then up to 5 that are), up to 5 lessons by their rule and when
  it applies, each with its buttons, and a link to the full report in the
  Console (`<console>/#agents?agent=<id>&report=<id>`). What does not fit is
  counted ("7 more in AgentMux"). `<console>` is `[server] console_url`, or this
  machine's own address, `http://127.0.0.1:<port>`, when that is empty. A card
  Feishu refuses is sent again in a plain layout of text, rules and full-width
  buttons. Elsewhere, and when the chat refuses that too, the report is sent as
  text that names the same things and gives the link.
- **Lessons are decided by people**, once each, on the card or in the Console.
  Confirming a lesson that is not in memory writes it to
  `memory/lesson-<date>-<name>.md` as the rule: its title, `When:`, what to do,
  `Why:`, then its kind, source and who confirmed it. Its line in
  `memory/MEMORY.md` says when to open it. Rejecting
  one leaves it out; rejecting one the brain had already saved (the buttons read
  Keep and Remove) raises an event of kind `report_feedback` on the report
  thread that tells the brain to take it out of its memory. On a card, only an
  allowed sender of one of the agent's Feishu message sources on that channel can
  press; a card that went out through a bound channel shows no buttons, and its
  lessons are decided in the Console. A decided lesson shrinks to one line on the
  card. Later report events name the lessons people decided, so the brain does
  not bring them up again.
- **Quiet days** are skipped unless `always` is true.
- **No other actions.** A report event takes one `report` action and nothing
  else, and a `report_feedback` event takes none; an answer with any other action
  is refused and the router asked again. A `report` action anywhere else is
  refused too.
- **When the router fails** after its retries, the facts are sent as they are,
  and kept as the report.
- **Later.** When the nightly memory pass exists, the rules it learned are one more
  fact, and the report time should come after it.

## Owning a Ticket

The brain owns the completion and quality of the Tickets it starts, instead of only
relaying a worker's last answer.

### Acceptance criteria

```
<agentmux-action>
{"action":"accept","worker_id":"auto:codex","title":"Decimal pricing","instructions":"…",
 "done_when":["go test ./pricing/... passes","no float64 left in pricing/"],"expect_minutes":30}
</agentmux-action>
```

- `done_when` is optional: up to 6 criteria, each one line of at most 300 characters,
  none repeated. `expect_minutes` is optional: how long the brain expects a turn to take,
  from 1 to 360 (the longest a worker's turn may run).
- Malformed values are refused before anything is carried out, like any other action the
  host rejects: the router is told why and answers again.
- The Ticket keeps them (`done_when`, `expect_minutes`, with the `instructions` it was
  accepted with), and `ticket.json` records them. The worker's first input lists them
  under `DONE WHEN`, with a request to end its report with one line per criterion:
  whether it is met, and the evidence. The brain sees them with the Ticket in OPEN TICKETS.
- An `accept` without them starts a Ticket exactly as before.

### Supervision

About every 30 seconds AgentMux looks at the running Tickets of every enabled agent and
derives **signals** from records it already has. It calls no model.

| Signal | When |
| --- | --- |
| `stalled` | The worker showed no progress (a tool call, or output, as `progress.md` records it) since its turn began or its last step, for longer than max(20 minutes, 1.5 × `expect_minutes`). |
| `orphaned` | The Ticket is marked running but nothing on this machine runs it, or its worker's machine does not answer a status check. Either must hold for a minute before it counts. |

- **Once per stretch.** A signal is recorded on the Ticket (`signals`: `kind`, `detail`,
  `since`, `at`, `woke_at`, `cleared_at`, and in `ticket.json`) when its condition begins,
  and closed when it ends: progress ends a stall, and whatever stops the Ticket running
  ends all of its signals. While it lasts it is told once. A retry of the same turn that
  finds the same condition reopens the same signal. The record is the dedupe state, so a
  daemon that restarts finds the signals it already told and does not tell them again.
  Recording a signal does not change the Ticket's `updated_at`.
- **Modes.** The agent's `supervision` setting: `observe` (the default, also when empty)
  records signals on the Ticket and wakes nothing, so an agent that does not choose a mode
  behaves as before; `act` also wakes the brain; `off` records nothing.
- **Waking the brain** (act). Signals are an event of kind `supervision` on the Tickets'
  thread, stored like a ticket update and taken by the router like any other event, in
  order with the thread's other events. All untold signals on a thread go in one event,
  and a thread gets at most one such event every 10 minutes; signals that come up in
  between wait and go together. The event's dedupe key names its signals, so a daemon
  that stops between storing it and marking them told stores no second one. In act mode
  OPEN TICKETS also lists each Ticket's open signals under `signals`.
- The brain decides what to do: ask the worker how it stands with `attach`, stop the
  Ticket and accept the work again, tell the people waiting, or nothing; an empty reply
  sends nothing. When the router fails on a supervision event after its retries, the
  event is recorded as failed and nothing is sent.

### Stop reasons

When a turn ends without the work moving on as it should, or AgentMux loses it, the host
tells the brain why with a fixed **stop reason**, whatever the supervision mode. Each rests
on something AgentMux saw; a worker that only goes quiet is `stalled`, never taken for
one that exited.

| Reason | When | How the brain hears it |
| --- | --- | --- |
| `finished_without_report` | The turn ended without error and without a final message (before, nobody heard of it) | A `supervision` event on the Ticket's thread |
| `errored` | The turn failed with an error that fits nothing below | A line in the ticket update |
| `exited` | Its error says the worker's process exited (`exit status`, a fatal signal) | A line in the ticket update |
| `usage_limit` | Its error is the framework's usage-limit message | A line in the ticket update |
| `start_unconfirmed` | It failed before the worker showed any sign of starting: no progress since the turn began and no turn named | A line in the ticket update |
| `needs_input` | Its report says `DECISION NEEDED`, or the brain [told it](#worker-questions) a person must answer | A line in the ticket update |
| `lost` | AgentMux had it running but its worker no longer has it, as after a restart that it did not survive; the Ticket is queued again | A `supervision` event |

A retried failure is not reported until it fails for good. Each stop is recorded on the
Ticket (`stops`: `id`, `reason`, `detail`, `at`, `woke_at`) under an id made from the
Ticket, the turn's start and the reason, which is also the event's dedupe key, so seeing
the same end again records and sends nothing. At most 20 are kept.

### Review

After a worker finishes a turn, the brain gives its verdict with a `review`:

```
<agentmux-action>
{"action":"review","ticket_id":"tkt_…","verdict":"rework",
 "checks":[{"criterion":"go test ./pricing/... passes","met":false,"evidence":"TestTax fails"},
           {"criterion":"no float64 left in pricing/","met":true,"evidence":"grep finds none"}],
 "note":"Also keep the old rounding behind a flag."}
</agentmux-action>
```

| Verdict | What the host does |
| --- | --- |
| `accepted` | Records it. The Ticket stays ready: its work is done. Refused while a check is unmet. |
| `rework` | Sends the itemized gaps (unmet checks with their evidence, then the note) to the same worker conversation and counts a round. Needs an unmet check or a note. A third `rework` of a Ticket is refused: it is recorded with `refused`, and the people on the thread are told, in AgentMux's words, that the Ticket needs a decision, with what is still open. |
| `needs_user` | Needs a `note` saying what must be decided. Records it, and tells the people on the thread, in AgentMux's words: "“<title>” needs a decision from you: <note>". |

- The host enforces it like any other action: the Ticket must be this agent's and on the
  event's thread, its worker must have finished a turn (the Ticket is ready; `needs_user`
  also takes a failed one), and an answer reviews each Ticket at most once. Otherwise the
  decision is refused before anything is carried out and the router is told why.
- At most 12 checks, each naming its criterion (at most 300 characters); evidence is cut
  at 1,000 characters and the note at 2,000.
- Every review is recorded on the Ticket (`reviews`: `verdict`, `checks`, `note`, `round`,
  `refused`, `trigger_id`, `at`; `rework_rounds` counts the rounds) and in `ticket.json`.
  OPEN TICKETS shows the latest under `review`.
- AgentMux's own message goes after the brain's reply, as a message of its own.
- A ticket update for a Ticket with `done_when` asks the brain to check the report against
  them and answer with a review, and says how many rework rounds are used. A Ticket
  without them is reported as before, and nothing requires a review.

| Limit | Value |
| --- | --- |
| Rework rounds per Ticket | 2 |
| Checks per review | 12 |

### Review notes from a person

A person can read a Ticket's change on the agent's page (under the Ticket, "Review the
change") and send notes on its lines back to the worker in one batch.

- **The change** (`GET /api/v1/super-agents/tickets/diff?id=`) is read from the worker's
  directory on this machine without touching its index or files: the committed work
  against the Ticket's base (where it left its base Ticket's last commit, or the
  repository's main checkout) plus what is not committed yet, untracked files included,
  cut at 400 KB and 200 files, as files, hunks and lines with their old and new numbers.
  **Not covered:** a worker on another machine (its directory is not here; the answer
  says so under `unavailable`) and a directory that is not a git repository.
- **Per turn** (`GET /api/v1/checkpoints?ticket_id=`, `/checkpoints/diff?ticket_id=&number=`)
  the worker's directory is snapshotted after every turn as a hidden git ref, so each
  turn's change can be read on its own, and a worktree-mode worker's files can be put
  back with `POST /api/v1/checkpoints/restore` (files only, never while it runs). See
  [turn checkpoints](../docs/architecture/turn-checkpoints.md).
- **Notes** (`POST /api/v1/super-agents/tickets/notes`
  `{id, summary, notes: [{file, line, side, text}]}`, at most 50) name a line by its
  number in the new version, or in the old one with `side` `old` for a removed line.
  AgentMux fills each note's `code` from the change as it is now. They reach the worker
  as a rework round written by the signed-in person: a `rework` review on the Ticket with
  `by` and `notes`, and an input that quotes each line with its note. A Ticket that is
  not running is queued; a running one gets them after its turn; a stopped one refuses
  them (`409`). A person's round **does not count** against the brain's two rework
  rounds, and OPEN TICKETS shows it as the person's.

### Independent review

Optional, and off unless the agent's `review_runtime` names a framework. It must be
installed on the agent's machine and offer the read-only `plan` approval mode.

- **When.** A local worker whose Ticket has its own git worktree (a worker in worktree
  mode, or an auto worker in a repository) finishes a turn without failing. The review
  runs before the brain's ticket update, while the Ticket still holds its place among
  the running ones. Stopping the Ticket stops the review and sends no update.
- **The copy.** AgentMux stages the worker's files, uncommitted and untracked ones
  included (ignored ones not), into a separate index, commits that tree on top of the
  worker's `HEAD` as an unreferenced commit, and checks it out, detached, at
  `tickets/<id>/.review`. The worker's own index, branch and files are untouched. The
  copy is removed with `git worktree remove` when the review ends, whatever its outcome,
  and one left by a daemon that stopped mid-review is removed before the next.
- **The reviewer** is a fresh conversation of the Agent instance
  `saw_<agent id>_<framework>_review`, in `plan` mode, working in the copy. Like an auto
  worker, it takes the brain's model and environment when it shares its framework, and is
  removed with the agent. It is told only the Ticket's title, `instructions`, `done_when`
  and the diff from the base to the copy (cut at 60,000 characters; it can run `git diff`
  for the rest), never the worker's transcript or answer. The base is where the worker's
  branch left its base Ticket's work, or else the repository checkout it was cut from.
- **Findings** are one per line with a severity (P0 blocks, P1 likely wrong or untested,
  P2 minor) and `path:line` evidence, followed by a counts line that AgentMux reads and
  removes. They go with the ticket update, after the worker's report, cut at 6,000
  characters, and are recorded on the Ticket as `auto_review` (`runtime`, `findings`,
  `count`, `blocking`, `error`, `at`). A review that cannot run says why in the same place,
  and the update still goes out. The review is advice for the brain: AgentMux does not act
  on it.
- **Not yet:** remote workers, whose files are on another machine, and workers that share
  a directory with other Tickets are not reviewed. A review takes at most 30 minutes.

### Races

For work a check can judge, such as a bug with a failing test or a real choice
between two designs, the brain can ask for 2 to 4 attempts at once and keep the best.
The design is in
[docs/architecture/ticket-racing.md](../docs/architecture/ticket-racing.md).

```
<agentmux-action>
{"action":"race","ref":"r","title":"Fix rounding","instructions":"…",
 "done_when":["`go test ./pricing/...` passes"],"expect_minutes":30,
 "attempts":[{"worker_id":"auto:codex","approach":"Fix it in Round(), keep the API."},
             {"worker_id":"auto:claudecode","approach":"Switch pricing to decimal."}]}
</agentmux-action>
```

- **Attempts.** Each attempt is a Ticket made as an `accept` would make it, by its own
  worker in its own worktree, with the race's `title` (as "<title> (attempt i of N)"),
  `instructions`, `done_when`, `expect_minutes`, `depends_on` and `base_ticket`. Its
  first input adds its attempt number and `approach`, and tells it to commit on its
  branch and not to push or open a pull request. Every local attempt starts from one
  commit, pinned when the race opens: the base Ticket's latest, or else the `HEAD` of
  the repository the attempts' worktrees are cut from.
- **The record.** Each attempt carries `race` (`id` `rce_…`, `title`, `attempt`, `of`,
  `approach`, `attempts`, `base_commit`, `deadline`, `state`, `judging_at`,
  `judged_because`, `winner`, `decided_at`, `comparison`, `outcome`, `reason`,
  `archive`), in the Tickets the Console reads and in `ticket.json`. `state` is
  `racing`, `judging`, `needs_user` or `decided` on every attempt; `outcome` is `won`
  or `lost` once decided. OPEN TICKETS shows each attempt's place under `race`.
- **One wake-up.** An attempt that finishes a turn wakes no one and gets no
  [independent review](#independent-review). The race is put to the brain once, in one
  ticket update on its thread, when every attempt is ready, failed or stopped, or when
  its `deadline` (when it opened plus twice `expect_minutes`, 30 when not given) passes
  with at least one ready. An attempt still running then keeps running.
- **The evidence.** For each ready attempt: its folder and branch, its commits and
  `git diff --stat` against the base commit, and its report (cut at 3,000 characters);
  for the others, why they failed or stopped. Commands the criteria name in backticks
  are listed. With a `review_runtime`, a fresh reviewer in `plan` mode first sees every
  local candidate's diff side by side, each in a detached copy as an independent review
  makes it, with the criteria but none of the reports; it runs the commands in each copy
  and ranks the candidates. Its findings go with the update and onto the race as
  `comparison`. Without one, the brain runs the commands itself in each `work/`.
- **Remote attempts.** An attempt on another machine has no diff here: the update says
  its files are on that machine, the reviewer is told only that another attempt exists,
  and the brain judges it from its report or `attach`es to ask its worker for more. Its
  worktree is cut from that machine's checkout, not from the pinned commit.
- **The pick.**

  ```
  <agentmux-action>
  {"action":"pick","race_id":"rce_…","verdict":"accepted","ticket_id":"tkt_…",
   "checks":[{"criterion":"`go test ./pricing/...` passes","met":true,"evidence":"ok in 4s"}],
   "why":{"tkt_…":"Changes the public API."}}
  </agentmux-action>
  ```

| Verdict | What the host does |
| --- | --- |
| `accepted` | `ticket_id`, a ready attempt, wins; every check must be met, as for a review. |
| `rework` | None passes; `ticket_id` is the closest. It wins and goes back to its worker with the gaps, as a review's rework (and its two rounds). |
| `needs_user` | None passes and a person decides; needs a `note`. Nothing is closed: the race waits in `needs_user`, the thread is told, and a later `pick` decides it. |

- **Closing.** The winner gets the race's title, its review is recorded, and it carries
  on as an ordinary Ticket: its next turn is reviewed as usual. Queued Tickets that
  named the race id in `depends_on` or `base_ticket` are pointed at the winner and told
  so; a race id named after the pick means its winner. Every other attempt is stopped,
  if it is not already, with "lost race rce_… to tkt_…: <why>", and keeps `outcome`
  `lost` with the reason. Once its turn has ended, a local loser's `work/` is archived
  and removed as a ticket folder is: commits on no remote go into a bundle and
  uncommitted changes into a patch, in `<state>/ticket-folders/<agent>/archive/<ticket>.race.tar.gz`
  (`race.archive`), and the worktree is removed through its repository, whose branch
  stays. `result.md` says so. A remote loser's worktree stays on its machine.
- **Later turns.** An attempt that finishes after the race was put to the brain, a
  straggler or one the brain asked something with `attach`, sends a short update of its
  own; the race is not judged again.

| The host refuses a race… | |
| --- | --- |
| with fewer than 2 or more than 4 `attempts` | |
| without `done_when` | there is nothing to judge by |
| with two attempts of the same worker and the same approach | |
| with more attempts than the agent's `max_concurrency` | they would not run in parallel |
| with an attempt whose worker shares its directory with other Tickets, or whose isolation cannot be told | a race needs each attempt in its own worktree or folder; a remote directory that is not a git repository refuses the race when it opens, before any Ticket exists |
| with `machine_policy` `flexible`, or `worker_id` outside `attempts` | |
| whose `base_ticket` or `depends_on` names an attempt of an undecided race, or a losing one | no race inside a race: name the race id |
| that needs approval | a race's tier is its dearest attempt's, one step up; propose it as a plan item with `attempts` |

A `review` of an attempt of an undecided race is refused, and so is a `pick` of a race
still racing, already decided, on another thread, naming a winner that is not a ready
attempt, or leaving a ready loser without `why`.

## Placement

Where a new Ticket runs takes each machine's [framework health](../docs/architecture/framework-health.md)
into account. Placement reads stored records; it never runs a check of its own.

- **The roster marks health.** A roster entry whose framework is `failing` or
  `usage_limit` on its machine gets `"health"`, such as `"usage-limited until
  2026-11-15T09:00:00Z: …"` or `"failing: not signed in"`. `ok` and `unknown` add
  nothing; `unknown` never holds work back. This machine's frameworks come from its own
  records, another machine's from that machine's `GET /api/v1/frameworks/health`,
  reached the way its workers are (SSH, the node link, or the hub relay, which carries
  this call). A machine's answer is reused for up to a minute. A roster worker's
  framework is the one its Agent reports. When an entry is marked, or work can go to
  another machine, the brain gets a short `PLACEMENT` note explaining the marks and
  `machine_policy`.
- **`machine_policy`** on an `accept`:

  ```
  {"action":"accept","worker_id":"auto:codex@studio","machine_policy":"flexible","title":"…","instructions":"…"}
  ```

  `fixed`, the default and what an accept without it means, runs the Ticket exactly where
  the brain named. If that machine cannot be reached, the framework is not installed
  there, or its health is `failing` or `usage_limit`, the action is refused before
  anything is carried out, with the reason, and the brain answers again. `flexible` lets
  AgentMux move the Ticket to another entry of the same roster that can take it: first
  the same directory with another framework, then the same framework elsewhere, then the
  rest in roster order. Nothing outside the roster is ever chosen. When no entry can
  take it, the action is refused with what was tried. Another value is refused.
- **A moved Ticket** records `placement` (`policy`, `requested_worker_id`, `worker_id`,
  `host_id`, `machine`, `reason`, `at`). The Trigger's reason says where it went, the
  brain sees it under `moved` in OPEN TICKETS, and the Console shows it on the Ticket.
- **Failed runs feed health.** When a turn fails for a reason the framework owns (see
  the classification in the health document), a worker on this machine stores it with
  `RecordFailure`, unless periodic checks are on, in which case the engine already
  learned it and confirms it with a recheck. A failure on another machine marks that
  framework here for up to an hour, or until that machine's own record is newer.
- **The Console** shows a mark beside each failing or usage-limited framework on the
  agent's roster (`runtime_health` in the activity response), and the move on a Ticket.

## Workspace claims

Two Tickets never write in the same directory at once.

- **What is claimed.** A Ticket records where its worker writes (`workspace`: `host_id`,
  `dir`, `isolated`, `held_since`) when it is accepted. A worker that gets its own copy
  holds nothing: an auto worker or roster Agent in a git repository (a per-conversation
  worktree), an auto worker given no directory (each Ticket's own `work/` folder), and a
  roster Agent whose workspace mode is `worktree`. On another machine, whether the
  directory is a git repository is what that machine says when it launches the worker.
  A roster Agent whose directory cannot be read holds nothing.
- **Keyed by machine and directory.** The machine is its machine UID when known, so a
  computer reached over SSH, the node link and the hub relay counts once; otherwise the
  way this machine reaches it. A directory here is compared expanded; one on another
  machine as the operator wrote it, and an empty one as that machine's default worker
  directory.
- **How long.** From the start of the Ticket's first turn until it is ready, failed or
  stopped. Retries, follow-ups during a turn, and a daemon restart keep the claim:
  claims are read from the stored Tickets, with no table of their own. A ready Ticket
  that gets new input claims the directory again when its next turn starts.
- **An accept for a held directory is refused** before anything is carried out, naming
  the holding Ticket (any agent's on that machine) and when it took the directory, so the
  brain can give the new Ticket `depends_on` that Ticket, choose another worker, or wait.
  An accept that depends on the holder, directly or through other Tickets, is allowed.
  Two accepts in one block for the same directory are refused unless the second depends
  on the first's `ref`. With `machine_policy` `flexible`, a held directory is one more
  reason to move the Ticket.
- **A queued Ticket whose directory is held waits** until it is free, as a Ticket with
  unmet dependencies does.
- **What the brain sees.** `DIRECTORIES IN USE` lists each held directory on the agent's
  machines (`dir`, `machine`, `ticket_id`, `title`, `agent` when another agent's, `since`),
  and a holding Ticket shows `holds` in OPEN TICKETS. The Console shows the same list as
  "Directories in use" (`workspace_claims` in the activity response) and the directory on
  the holding Ticket.
- **Not covered:** two different spellings of one directory on another machine (`~/code`
  and `/Users/me/code`) are two directories; claims of agents on other machines are not
  seen.

## Plans, cost tiers and remembered approvals

### Cost tiers

Every roster entry shows a `cost_tier`, `low`, `medium` or `high`: roughly what a turn
there costs. It comes from the framework and model: a model name with `haiku`, `mini`,
`nano`, `flash`, `lite` or `small` is low, one with `opus`, `-pro`, `ultra`, `max` or
`o3` is high, any other named model is medium, and without a model Claude Code is high
and other frameworks medium. An auto worker of the brain's own framework on this machine
uses the brain's model. The operator can set `cost_tier` on a roster worker to override
it. A worker profile's tier moves one step up for a `high`, `xhigh`, `max` or `ultra`
reasoning effort and one down for `none`, `minimal` or `low`, and its own `cost_tier`
overrides all of that. The Console
shows the tier on each roster entry (`cost_tiers` in the activity response).

### The plan action

```
<agentmux-action>
{"action":"plan","title":"Fix and document","text":"Why, in a sentence or two.",
 "tickets":[{"ref":"a","worker_id":"auto:codex","title":"Fix it","instructions":"…","done_when":["…"]},
            {"ref":"b","worker_id":"auto:claudecode","title":"Document it","instructions":"…","depends_on":["a"]}]}
</agentmux-action>
```

- A plan proposes up to 8 Tickets without starting any. Each has an accept's fields
  (`worker_id`, `title`, `instructions`, `done_when`, `expect_minutes`, `depends_on`,
  `base_ticket`, `machine_policy`, `skills`, `context`, `mcp_servers`, `ref`); refs are the plan's own and work in its
  `depends_on`. An item with `attempts` instead of `worker_id` is a [race](#races): each
  attempt counts toward the 8, its tier is the race's, and approving the plan opens it. Each is checked as an accept would be, including
  [placement](#placement) and [workspace claims](#workspace-claims), and the host
  records its tier and where it would run now (`where`, and `placed_worker_id` when
  flexible placement would use another entry). The plan's `tier` is its highest.
- AgentMux stores the plan (`pln_…`) and, after the brain's reply, sends it where it can
  be decided (see [Plan cards](#plan-cards)): as a Feishu card with Approve and Decline
  buttons when one can go to a chat, otherwise as text to the thread it came from, each
  Ticket with its worker, machine, tier and what it waits for, and that approval happens
  in the Console. The Console shows it as a card on the agent's page. Pending plans are
  listed to the brain under `PLANS WAITING FOR APPROVAL` so it does not propose them
  twice. A plan nobody decides expires after 7 days.
- **Approve** starts the Tickets through the normal accept path, in order, with refs
  resolved, as Tickets of the original request (its sender is their actor). The checks
  run again; when the Tickets cannot start now, the plan stays pending and the Console
  shows why. The thread is told how many started, by the redrawn card when it is in the
  thread's own chat and by a message otherwise; the brain sees them with its next event,
  without a turn of its own.
- **Decline** starts nothing and wakes the brain with an event of kind `plan` on the
  plan's thread, with the person's note and who declined, so it can answer the
  requester.

### When a plan is required

The agent's `plan_approval` setting:

| Value | An accept |
| --- | --- |
| `off` (default, also empty) | starts at once, as before |
| `always` | needs a plan |
| `above_low` | of medium or high tier needs a plan |
| `above_medium` | of high tier needs a plan |

Each trigger (Source) can override it with its own `plan_approval` config value: empty
follows the agent, `off` starts work at once whatever the agent says, and the other
values work as above. So a Feishu chat can start work at once while a GitHub or callback
trigger asks first. The value that applies is the one of the Source the event came from;
AgentMux's own events about a Ticket (`ticket_update`, `supervision`) and follow-up timers
carry the Source of the work they are about, so follow-on work is asked for the same way.
Channel sources are the brain's channel bindings and have no config, so they follow the
agent.

An accept that needs a plan is refused before anything is carried out, with the reason,
and the brain answers again, usually with a plan. While a plan is required for its event,
the brain gets a `PLANS` note explaining the plan action. A plan may be proposed when
none is required too. The requester is the event's sender; for AgentMux's own news about
a Ticket, whoever asked for that Ticket.

### Plan cards

A pending plan goes to a Feishu chat as a card, through that chat's channel: the
Source's approval chat (`approval_channel_id` and `approval_chat_id`, both or neither)
when it has one, otherwise the chat the event came from or its results chat
(`notify_chat_id`) for a Feishu document or callback trigger. A trigger whose replies go
elsewhere, such as GitHub or email, gets plan cards only from an approval chat; when the
approval chat is not the event's thread, the `PLANS` note tells the brain the plan goes
there, so it does not announce it on the thread. Where no card can go, or the chat
refuses it, the thread gets the text version. Cards are approval requests and are sent
outside [delivery rules](#delivery-rules), as daily report cards are.

The card shows the plan's title, the person or system that asked, its tier, the summary
and each Ticket, in Chinese when the plan is written in Chinese. When the card goes to
the event's own chat, the brain's reply to the event is the card's first line (`reply` on
the plan, Feishu mentions turned into card mentions) instead of a message of its own, so
a plan costs one message; the `PLANS` note tells the brain so, and to write only what
the person needs besides the plan. The event's recorded answer still holds the reply. A
reply that already went out, such as before a `post`, or that belongs in a request's
status message, stays where it was. A press is decided by
AgentMux, never by the brain, so text in an event cannot approve its own plan: only an
allowed sender of one of the agent's enabled Feishu message triggers on the card's
channel may press, and anyone else is told so in the chat. Approve from a card does not
remember the approval; "don't ask again" stays in the Console. A decision, from the card
or the Console, redraws the card without buttons, with who decided and what started. A
press on a plan that was already decided or expired redraws the card in that state. The
card's place is kept on the plan (`card`: `channel_id`, `chat_id`, `message_id`).

### Questions with options

A `post` may carry `questions` for the people it goes to: 1 to 5, each
`{"question": "…", "options": ["…", …]}` with up to 8 options (at most 300 and 80
characters, no option twice, never an answer). AgentMux checks the shape before anything
is carried out, and a post with questions needs no `text`. Where a card can go (a Feishu
chat, by the same rules as [plan cards](#plan-cards)), the questions go as a card with a
button per option; elsewhere as numbered text (`1. …` with `A. … B. …`) asking for a
reply such as `1A` or the person's own words. Free-text posts are unchanged.

The post is remembered as a question asked on behalf of the thread (`id` `qa_…`,
`questions`, `card`), like any post to another place, and also when it goes to the
event's own place. Under QUESTIONS YOU ASKED HERE the brain sees each question with its
lettered options and any answers so far, so a reply in words still works as before.

- **A press** answers its question at once. As with plan cards, only an allowed sender
  of one of the agent's enabled chat triggers on the card's channel may press; anyone
  else is told so. A question keeps its first answer.
- **The Console** lists the waiting posts on the agent's page (`questions` in the
  activity, or `GET /api/v1/super-agents/questions?agent_id=`), each question with a
  button per option and a box for words of one's own:
  `POST /api/v1/super-agents/questions/answer` with
  `{agent_id, ask_id, answers: [{index, choice | text}]}` (`index` from 0, `choice` from
  1), answered as the signed-in account; `409` when every question named already has an
  answer.
- **Once every question has an answer**, the post is settled, its card is redrawn without
  buttons, and the thread that waits gets an `ask_answer` event from AgentMux listing
  each answer, its option letter or "in their own words", and who gave it.

Posts with questions are kept in the agent's `asks.json` with the other asks, for 72
hours.

### Remembered approvals

Approving with "don't ask again" keeps (agent, requester, the plan's tier); a later
approval keeps the higher tier. Work for that requester at or under the tier starts
without a plan: an accept goes through, and a plan starts at once, recorded as approved
by `remembered trust`. The Console lists remembered approvals on the agent's page and
can revoke each. Plans and remembered approvals are stored as settings of this machine
(`super_agent_plans:<agent>`, `super_agent_trust:<agent>`), never in the agent's home,
which its brain can write, and are deleted with the agent.

## Delivery rules

Messages an agent sends without a person asking in that turn (Ticket reports,
follow-ups, supervision, replies to document edits and to messages that did not
address it) follow the agent's `delivery` setting. A reply to a person's message
always goes at once. Each rule is off until set:

- `quiet_start`, `quiet_end` ("HH:MM") and `time_zone` (IANA, empty is the
  machine's): such messages are held during quiet hours; a start after the end
  crosses midnight.
- `daily_cap`: at most this many per chat or recipient per day in that zone.
- `quiet_chat_minutes`: held until nothing was said in the chat for this long.
- `held`: `queue` (the default) sends held messages one by one when the window
  opens, folding what the cap does not allow into one digest; `digest` sends one
  digest per chat.
- `once_per_day`: one message per day about one Ticket or thread in one state
  (a follow-up, a supervision signal, a document edit). Reports are never dropped.

Held messages, today's counts and the last dropped messages are a setting of this
machine (`super_agent_delivery:<agent>`), deleted with the agent, and listed in the
agent's activity (`delivery`). The Trigger's reason says when its reply was held.
See [docs/architecture/agent-notification-rules.md](../docs/architecture/agent-notification-rules.md).

## Helpers

Optional, and off unless the agent's `dispatch` setting is on. A worker running a Ticket
may then hand a self-contained sub-task to another of the agent's workers, a **helper**,
and read its result, so the brain is not the only thing that can split work.

- **Being told.** A new Ticket whose worker can reach this machine gets a token (also
  used for [worker questions](#worker-questions)). When the setting is on, its
  worker's first input ends with a `HELPERS` paragraph: the two calls with the token,
  the workers it may name and the limits below. When it is off, the input says nothing
  of them and the token is refused for helpers (`403`). The paragraph is fixed text, not a prompt part. A worker on
  another machine is offered helpers only when this machine has a hub to reach it through.
- **Starting one.** `amux dispatch start --token <token> --worker <id> --title "…"
  --instructions "…"` (or `--instructions-file`, `--runtime <framework>` for
  `auto:<framework>`) prints the helper's id. It runs one turn, in a conversation of its
  own (`superagent-hlp_…`), on that worker in the worker's own directory, and is told
  only that it helps another worker of this agent on the Ticket's title, and the
  instructions. Its final message is its result.
- **Reading one.** `amux dispatch read --token <token> [--wait 10m] <helper id>` prints its
  state (`running`, `done`, `failed`, `stopped`) and, once done, its result.
- **The route.** Both commands call the worker's own machine:
  `POST /api/v1/super-agents/dispatch/start` and `/read`, with the token in the body.
  The routes take no account credential; the token is the credential. A worker on this
  machine whose `amux` cannot be found is given the same calls as `curl` lines. A machine
  that does not hold the Ticket passes the call up its hub link: through the worker relay
  to the agent's machine, or to `POST /uplink/v1/dispatch/start` and `/read` on the hub
  when the agent lives there.
- **Recorded.** Helpers are kept on their parent Ticket (`helpers`: `id`, `worker_id`,
  `worker`, `title`, `instructions`, `status`, `result`, `error`, `created_at`,
  `finished_at`). The Console shows them under the Ticket with their state and result,
  and OPEN TICKETS lists the helpers still running under `helpers`. The Ticket keeps only
  the SHA-256 of its token (`dispatch_key`).

The host enforces, whatever the worker asks for:

| Limit | Where |
| --- | --- |
| The agent's `dispatch` setting is on | Every call; turning it off refuses the next call (`403`) |
| The token is the Ticket's own; it names one Ticket, whose agent's setting and roster apply | Every call: an unknown or altered token is `401`; another Ticket's helper is `404` |
| One level: a helper is never given a token, and a token never names a helper | Token check (`401`) |
| The Ticket's turn is running | Start (`409`) |
| At most 3 helpers run at once for a Ticket | Start (`409`) |
| At most 12 helpers are started for a Ticket in all | Start (`409`) |
| The worker is on the agent's roster, or an `auto:` worker it may launch | Start (`403`) |
| Instructions are required, at most 20,000 characters | Start (`400`) |
| Helpers still running stop when the Ticket's turn ends, however it ends: finished, failed, stopped, or the daemon stopping | Recorded as `stopped` with the reason |

- A helper's result is cut at 60,000 characters. A read waits at most 30 seconds per call;
  `--wait` repeats it.
- Helpers do not count toward `max_concurrency`, are not reviewed, and do not wake the
  brain; the Ticket's worker reports what it used.
- **Not yet:** a worker on a machine reached only over SSH cannot reach the agent's
  machine, so it is not offered helpers. After a hub failover, a Ticket on the old
  primary is no longer `hub` to the new one.

## Worker questions

A worker that needs an answer it cannot find itself asks the brain without ending its
turn. Before this, a worker could only end its turn with `DECISION NEEDED:`.

- **Being told.** Every Ticket whose worker can reach this machine (a local worker when
  this machine knows its own address or `amux` command; a remote one when this machine
  has a hub) gets a token, and its first input carries an `ASK THE ROUTER` paragraph:
  `amux ask --token <token> "<question>"` (or the two `curl` calls). The built-in worker
  brief tells workers to use it before ending a turn with `DECISION NEEDED`.
- **Asking.** `amux ask` records the question on the Ticket (`worker_asks`: `id`,
  `question`, `status`, `answer`, `asked_at`, `deadline`, `answered_at`, `trigger_id`,
  `turn_start`) and wakes the brain with a `worker_ask` event on the Ticket's thread.
  It waits 10 minutes, or `--wait` up to 30m, and prints the answer, or what to do
  without one.
- **The brain's turn.** Its reply to a `worker_ask` event is the answer, given to the
  worker and never sent to the thread. An `answer` action does the same explicitly:
  `{"action":"answer","ticket_id":"tkt_…","text":"…"}`, from any event. When a person
  must decide, the brain asks them with `post` (remembered as a question it asked, so
  the person's answer comes back under QUESTIONS YOU ASKED HERE) and adds
  `"escalate": true`: the worker is told to finish what does not depend on it and end
  its turn with `DECISION NEEDED`. An empty reply tells the worker there is no answer.
- **States.** `waiting`, `answered`, `escalated`, `expired` (no answer by the deadline,
  an empty answer, or the brain failed), `closed` (the turn ended first). An answer that
  comes after the worker stopped waiting reaches the Ticket as a note, like `attach`.
- **The route.** `POST /api/v1/super-agents/ask/start` and `/read`, with the token in the
  body, passed up the hub link like [helpers](#helpers) (`/uplink/v1/ask/start`, `/read`).

| Limit | Where |
| --- | --- |
| The token is the Ticket's own | Every call (`401`) |
| The Ticket's turn is running | Start (`409`) |
| One question waits at a time | Start (`409`) |
| At most 3 questions in one turn | Start (`429`) |
| A question is at most 4,000 characters; an answer is cut at 8,000 | Start (`400`) |
| The worker waits at most 30 minutes; a read waits at most 30 seconds per call | Deadline kept on the question |

A worker waiting on a question counts as making progress, so [supervision](#supervision)
does not call it stalled.

## Needs you

The Console's **Needs you** page, and `GET /api/v1/needs-you`, list in one place what
waits on the signed-in person, oldest first. It is a view over records kept elsewhere;
nothing is stored for it. Each item (`kind`, `id`, `title`, `detail`, `waiting`, `where`,
`since`, `action`, `agent_id`, `agent_name`, `ticket_id`) says what it is, who waits,
since when and what to do:

| Kind | From | Action |
| --- | --- | --- |
| `plan` | A plan waiting for approval | `approve`: approve or decline on the page |
| `questions` | A post with [questions](#questions-with-options) not all answered | `answer`: on the agent's page |
| `ask` | Another question the brain asked on behalf of a thread | `reply` in the place it was asked |
| `decision` | A Ticket, ready or failed, whose latest review is `needs_user`, or a rework refused because the rounds ran out | `reply` on the Ticket's thread |
| `paused_thread` | An Agent Network thread with another owner's party that paused and that the person may extend | `extend` on the page |
| `contact_request` | A contact request waiting for a side the person owns | `accept` on the page |

The agents' items are shown to administrators, for this machine's agents; members see
only the network items of what they own. A part that cannot be read is named under
`problems` and the rest of the list is still given. **Not yet:** agents on other
machines of a fleet are not gathered; open that machine's Console.

## What the host enforces

The router reads untrusted text. What limits the harm a crafted event can do:

- **Allowed senders** are checked before the router sees an event, and an empty
  list admits nobody. `*` is accepted only for Feishu messages. This is the only hard
  limit on who can reach the router. Channel sources have no list: whoever the
  channel lets reach the bot reaches the brain, as with any bound channel.
- **A helper** a worker starts is held to the same roster, its Ticket's token and the
  limits under [Helpers](#helpers).
- **An action** can only name a worker on this Super Agent's roster, `auto:<framework>`
  or `auto:<framework>@<path id>` for one of its worker frameworks, and a Ticket already
  on the event's thread.
- **The router** is a [router agent](#router-agents): it runs on this machine in its
  framework's default router mode, `auto`, where the framework approves what looks safe
  and declines the rest. Its charter, not a sandbox, is what tells it to treat event text
  as data, so the triggers' allowed senders are still the limit on who can reach it.
- **A direct message from a party of another owner** runs a restricted turn: posts go only
  to its sender and the agent's owner, and under the contact's default grant, `ask`, no
  other action is carried out. See [Direct messages](#direct-messages).
- **Observe mode** is the default for a Super Agent saved through
  `POST /api/v1/super-agents` without a mode. It records the router's reply and action without
  running work or messaging anyone, and tells the router to change nothing; its approval
  mode still applies. Switch to Act when the decisions look right. Agents created as
  Agents, and Agents upgraded from before, act. In a chat, observe mode records the
  brain's actions without carrying them out; the chat still gets its reply.

Workers run unattended, and an approval nobody can answer is declined. Give them
a non-manual approval mode, and per-conversation worktrees so parallel Tickets
stay apart.

## Triggers

| Trigger | Connection | Who counts as the sender | Reply |
| --- | --- | --- | --- |
| Feishu message | A Feishu channel's long connection | `open_id` | In the thread of the message |
| Feishu document update | The same connection, plus a file subscription | `open_id` of an editor | The configured notify chat |
| Email | IMAP over TLS, polled every minute | Authenticated `From` address | SMTP over TLS, in the same thread |
| GitHub webhook | `POST /hook/super-agent/github/{source_id}` | `sender.login` | A comment, with a token |
| GitHub notifications (`delivery=poll`) | The agent account's notifications, read about once a minute | The comment's or assignment's author | A comment, with the same token |
| Custom callback | `POST /hook/super-agent/callback/{source_id}` | The request's `actor` (`callback` when empty) | The configured notify chat |

- **Feishu messages:** mentions and direct messages are claimed, so the channel's
  own Agent does not also answer. `/` commands stay with the channel. Follow-ups
  in a thread with a Ticket reach the router without another mention.
  A mention or direct message from an allowed sender gets the channel's ack
  reaction as soon as it is taken, and loses it once the router has answered
  (or chosen not to). Any other message is marked only when the router writes a
  reply, until that reply is sent. The channel's `ack_reaction_enabled` and
  `ack_reaction_emojis` apply, as for a channel turn.
- **Feishu documents:** the channel's app needs access to each document, and the
  app must subscribe to `drive.file.edit_v1` (the Console's second scan adds it
  with the document read scopes). Edits within the debounce window
  (10 minutes by default) are one event. An edit counts only when an allowed
  editor made it, which is also what stops a worker's own edits from looping.
- **Email:** a new source starts from now and never reads old mail. A sender counts
  only when the receiving server's topmost `Authentication-Results` shows DMARC
  or aligned DKIM passing. Set `trust_from_header=true` only if your mail server
  already rejects forged senders. Auto-replies and bulk mail are dropped.
- **GitHub:** in the repository's webhook settings use content type
  `application/json` and the source's secret, and send Issues, Issue comments,
  Pull requests and Pull request review comments. Asking means mentioning the
  agent's login or assigning it. Comments by the agent's own login and by bots are
  dropped. A webhook needs GitHub to reach the daemon; it listens on loopback by
  default. On a single machine, `gh webhook forward` (the `cli/gh-webhook`
  extension) relays one repository's deliveries to the loopback address. Otherwise
  use a reverse proxy that exposes only `/hook/`: with the bridge token off, the
  rest of the port is the unauthenticated Console API.
- **GitHub notifications:** with `delivery=poll` the source reads the agent
  account's notifications with `github_token` instead (a classic or OAuth token;
  fine-grained tokens cannot read notifications), so GitHub never has to reach
  the daemon and no webhook secret is needed. It sees what that account takes part
  in: mentions, assignments to it, and new comments on Issues and pull requests it
  has commented on, not every new Issue in the repository. It honors GitHub's
  `X-Poll-Interval`, starts from now, and reads on GitHub's clock with a minute of
  overlap; dedupe keys drop the repeats. It never marks notifications read. Give
  the agent its own account: its own comments never trigger it.

- **Custom callback:** an address for any system AgentMux has no trigger for, such as
  a script that watches a tracker. The body is JSON:
  `{"id","thread","actor","title","text"}`, and only `text` is required. `id` makes a
  repeated request harmless (it defaults to the body's digest), `thread` keeps events
  about one subject, and the Tickets they start, on one thread (it defaults to `id`),
  and `actor` must be on the trigger's allowed list, where `*` is refused. The caller
  proves itself with the trigger's secret: `X-AgentMux-Signature: sha256=` plus the
  hex HMAC-SHA256 of the body, or `Authorization: Bearer <secret>` when it cannot
  sign. The answer is `202 {"ok":true,"accepted":true}`; `accepted` is false for a
  repeat, and while the agent or the trigger is off. `400` means the body is not a
  request, `401` a wrong secret. `instructions` is added to every request's text.
  With `channel_id` and `notify_chat_id` the agent reports in that Feishu chat;
  without them results are only recorded. The daemon listens on loopback by default,
  so the caller runs on the same machine unless `/hook/` is exposed as for GitHub.

### Events that arrive together

A trigger's `batch_seconds` (0 to 600; empty or 0 is off, the default) holds each of
its events that long after it arrives. Then every pending event of that trigger that
replies to the same place (the same reply target, such as a callback's results chat)
goes to the router in one turn, on the first event's thread: that event's title
becomes "N events: …" and its text lists each event with its title, sender and own
thread, so the router answers them all with one reply, and Tickets it starts belong to
that thread. The others are finished as `batched`, with the first event's id in their
reason; each keeps its dedupe key, so a redelivery is still a repeat. A batch holds
at most 20 events, and an event whose thread is already being routed waits for its
own turn. Only events from outside AgentMux batch: ticket updates, timers and other
events of AgentMux's own never wait. The Console offers the setting on callback,
GitHub and email triggers.

### What the agent said lately

Every router turn whose reply goes to a chat or person also lists, under
`SENT HERE LATELY`, the messages the agent sent there in the last 12 hours on any
thread, oldest first: up to 8, each with how long ago and which thread, cut to 300
characters. The router is told not to repeat what one of them already says and still
holds, such as a sign-in that is still missing or a question still unanswered, and to
leave its reply empty when nothing new is left. AgentMux keeps where each message went
(`to` in its record of sent messages: a Feishu chat, a GitHub issue or pull request,
an email address); plan cards and daily report cards count too, while progress
messages are not listed.

### Setting a trigger up in the Console

Each trigger in the Super Agent form is a list of steps, each with the fields it
fills in:

- **Feishu:** scanning with the Feishu app creates a bot in the scanner's tenant
  and saves it as a channel, so no App ID or secret is copied, and the scanner
  becomes an allowed sender. A second scan signs in to the Open Platform and turns
  on the scopes, long-connection events and card callbacks, then publishes the
  bot. Both scans work only from the local Console. Lark bots are configured on
  the Open Platform by hand, as the form describes. Choosing a bot checks its
  app's scopes (`GET /open-apis/application/v6/scopes`, with its own tenant
  token) against what the second scan enables, less the meeting scopes only
  AgentMux's meeting features use, for the app and for user identity, and shows what is missing with the console link that requests it and
  a QR code of that link; scopes requested but not yet granted are listed as
  waiting for an admin. Feishu counts a scope once a version with it is
  published. The bot picker names each channel with its bot's own name.
  Optionally, the operator then authorizes the bot's app once with their own
  Feishu account, through Feishu's device flow: they scan a code or open a link and
  approve, so no redirect address is configured. After that the group picker
  lists that person's groups most recently active first (the latest 300),
  searches all of them by group or member name, names chosen groups past those,
  and adds the bot to a group it is not in yet, as them. The sender picker lists
  the people of their recent 1:1 chats, most recent first, and searches everyone
  they can see by name, pinyin or email. The bot itself needs no scope to read those groups or people. The second
  scan also enables the four user-identity scopes this takes (`im:chat:read`,
  `im:chat.members:write_only`, `contact:user:search`, `offline_access`); an
  authorization that lacks one names it with a link to enable it. The daemon
  keeps the token per channel (`feishu_user_grants`), refreshes it before it
  expires and never sends it to the Console. Removing the authorization or the
  channel drops it; Feishu keeps an access token valid for up to two hours.
- **Email:** the address picks the provider's IMAP and SMTP servers, and the form
  links to where that provider issues app passwords.
- **GitHub:** the guide follows dsh-superagent's setup. The agent gets a GitHub
  user account of its own (a link and QR code to sign up). It signs in with the
  GitHub CLI's one-time code, shown with a QR code, in a gh profile of its own
  (`GH_CONFIG_DIR`): the operator's gh login and its environment tokens are not
  used, the token is stored in that profile in plain text instead of the keychain,
  and the profile is deleted once the token is handed to the trigger. The page that
  takes the code should be opened on a phone or in a private window, since the usual
  browser is signed in as the operator; signing in as the operator's own account is
  flagged. The operator's gh login then invites the agent to a repository they
  administer, with write access, and the agent's token accepts; for other
  repositories the invitation is sent by hand and accepted from the form. The
  operator's login is offered as the first allowed sender. Pasting a token is the
  fallback without gh. A token, signed in or pasted, is checked at once, and a saved
  one when the form opens; that fills in the login and lists what the account can
  reach. The routes that run gh answer only the local Console. A trigger added from
  a page GitHub cannot reach, such as the desktop app, reads notifications; one
  added from a reachable page uses a webhook. Either can be switched. For a
  webhook, the source id and secret are generated when the trigger is added, so its
  address is known before saving; a reachable page shows the values to paste into
  the repository's webhook settings, and a local one shows the `gh webhook forward`
  command.

## Workers

A worker is an Agent on this machine, or on a machine added under Remote Machines.
Remote workers run through the remote daemon's `/api/v1/invocations/stream` over
the verified SSH tunnel:

- A Ticket keeps one conversation id, so retries and follow-ups continue the same
  native session on the same worker.
- A lost tunnel or a busy conversation is retried up to three times. A failure of
  the work itself is not retried; it is reported, and can be retried from the Console.
- Stopping a Ticket closes the stream, and the remote daemon cancels the turn.
- Tickets running when the daemon stopped resume on the same conversation.

### Directories

Each Super Agent has a home, `~/.agentmux/super-agents/<id>/`. Its router agent works
there, and every Ticket has a folder below it:

```
~/.agentmux/super-agents/<id>/
├── CLAUDE.md, AGENTS.md     what the home holds; written once, then the operator's
├── memory/MEMORY.md         the router's memory index; the router keeps memory/
└── tickets/<ticket id>/
    ├── ticket.json          the Ticket's status, worker and working directory
    ├── inputs.md            everything AgentMux sent the worker, one section per turn
    ├── result.md            the worker's final answer after each turn
    ├── work/                the worker's working directory, or a link to it
    └── work.removed.json    where the work is, once a finished Ticket's worktree is removed
```

- A worker whose Agent uses per-conversation worktrees gets its worktree in `work/`, on
  an `agentmux/…` branch, instead of under `<repo>.agentmux-worktrees`. So does an auto
  worker in the default directory, as a plain directory.
- Any other local worker keeps the directory its Agent is configured with, and `work/`
  links there. A remote worker's directory is on its own machine; its folder has the
  record files only.
- The store stays the source of truth: AgentMux rewrites `ticket.json` on every change and
  only appends to the logs. Tickets created before homes existed have no folder and keep
  working where they started.
- A worktree in `work/` is removed once its Ticket has been quiet for a while: seven days
  after anything last happened to a ready or failed Ticket, one day after a Ticket was
  stopped. It goes only when nothing would be lost: it is on a branch and has no
  uncommitted changes or files of its own besides the ones AgentMux writes there. The
  branch stays in the repository, and `work.removed.json` beside `work/` names the
  repository, branch and commit. A follow-up or retry checks that branch out in `work/`
  again, and a Ticket that builds on this one still starts from its last commit. Files git
  ignores, such as build output and installed dependencies, go with the directory. A
  worktree with uncommitted work, or on a detached HEAD, is kept. A linked directory and a
  remote worker's directory are never removed.
- A worker that shares its directory with other Tickets (one whose Agent is not in worktree
  mode, on this machine or another) also gets a ticket folder on its own
  machine, `~/.agentmux/ticket-folders/<agent id>/<ticket id>/`. Its first turn, and any
  turn after the folder was removed, starts with a `TICKET FOLDER:` note asking it to make
  every new clone, worktree, download, build and evidence file for the Ticket there instead
  of beside the projects in the shared directory. The Ticket records the folder under
  `folder`. A machine running an older AgentMux makes none, and the worker works as before.
- A ticket folder is removed after the same quiet time as a worktree. Its machine first
  archives what existed only there in `~/.agentmux/ticket-folders/<agent id>/archive/<ticket
  id>.tar.gz`: for each git repository in it, a bundle of the commits on no remote (a
  repository with no remote at all is bundled whole up to 100 MB), a patch of uncommitted
  changes to tracked files, and a `MANIFEST.json`. A worktree of a repository outside the
  folder is removed through that repository, so its branch stays there. Untracked files,
  builds and caches are not kept. Archives are deleted after 90 days. The Ticket records
  `folder.removed_at` and `folder.archive`, and a later turn gets a new folder and a note
  naming the archive. A removal runs beside routing, at most ten per hourly sweep, and is
  retried at the next sweep when the machine cannot be reached.
- Deleting a Super Agent keeps its home, since worktrees there can hold work that was
  never committed.

### Auto workers

With auto workers on, the roster can be empty. `worker_runtimes` lists one or more
installed frameworks to launch workers with, and defaults to the router's. The roster
offers `auto:<framework>` for each; the router names one when no listed worker suits a
request, and the host starts a worker of that framework that was not configured in advance:

- Each Ticket gets its own session and directory. In a git repository the directory is a
  worktree in the Ticket's `work/` folder; in the default directory it is a new folder
  there. Another directory outside a repository is shared by the Tickets.
- An action supplies only the framework, the Ticket's title and instructions. A worker on
  the router agent's framework takes its provider, model and environment; another framework
  uses its active provider route. `auto:<framework>` works in the default directory,
  `~/.agentmux/super-agents/<id>/work` (a Super Agent that still routes with an ordinary
  Agent uses that Agent's directory). The approval mode is `auto_worker_approval_mode`,
  which every worker framework must support; left empty, each uses `auto`, or `auto_edit`
  where it lacks `auto`. MCP servers, skills and channels are not inherited.
- `max_concurrency` limits how many run at once. Workers also run in the directories
  `worker_machines` lists, here or on other machines; see below.
- Each worker framework has one Agent instance per directory here,
  `saw_<super agent id>_<framework>` for the default one and
  `saw_<super agent id>_<framework>_<path id>` for a listed one, removed with the Super
  Agent. The home is kept, and so is a Ticket's worktree until the Ticket has been quiet
  for a while (see above).

### Worker profiles

`worker_profiles` are the operator's model settings for auto workers of one worker
framework, so the brain matches the model and thinking effort to how hard the work is:

```json
"worker_profiles": [
  { "id": "deep", "runtime_id": "claudecode", "model": "opus", "reasoning_effort": "high",
    "use": "Hard, ambiguous or risky work" },
  { "id": "fast", "runtime_id": "claudecode", "reasoning_effort": "low",
    "use": "Translation, lookups, small edits", "cost_tier": "low" }
]
```

- `id` is 1 to 32 lowercase letters, digits, `-` or `_`, unique within its framework, and
  `runtime_id` must be one of `worker_runtimes`. A profile sets a `model`, a
  `reasoning_effort` or both, and may set a `service_tier`; one it leaves empty is what the
  framework's plain auto worker uses (the brain's for the brain's own framework here, the
  framework's default otherwise). At most 16 profiles; they are dropped when auto workers
  are off.
- The roster offers `auto:<framework>/<id>` next to `auto:<framework>`, and
  `auto:<framework>/<id>@<path id>` in every listed directory, each showing the profile's
  `model`, `effort` and `use`, with a note telling the brain to pick the cheapest profile
  that can do the work well. A decision can only name a profile the operator set; it
  cannot set a model or effort itself.
- Each profile has its own Agent instance wherever it runs, `saw_…+<id>` here and
  `sawr_…+<id>` on another machine, so a Ticket keeps its model across turns.
- Another machine is sent `profile`, `model`, `reasoning_effort` and `service_tier` with
  the launch, checks that they are plain tokens, and answers with the `profile` it
  launched. A machine whose AgentMux predates profiles launches the plain worker and
  answers without one; the accept is then refused, naming the plain entry to use instead,
  rather than running on a model nobody chose.
- A `flexible` accept moved off its entry prefers the same profile of the same framework
  elsewhere.

### Working directories

The default directory is always offered. `worker_machines` lists more directories the
agent may launch workers in, on this machine (an empty `host_id`) or on machines connected
to this AgentMux as linked devices or SSH hosts:

```json
"worker_machines": [
  { "id": "local", "host_id": "", "dir": "~/code/app", "capabilities": "The app repository." },
  { "id": "dev_23f0…", "host_id": "dev_23f0…", "dir": "~/code/app", "capabilities": "Has the GPU." },
  { "id": "dev_23f0…-2", "host_id": "dev_23f0…", "dir": "~/data" }
]
```

- A directory here must exist. One on another machine may be empty, giving the workers a
  directory of their own there; the same directory cannot be listed twice. Saving assigns
  each entry an `id`: the first one on another machine takes the machine's id, as entries
  did when each machine had one directory, and the others are numbered. `auto_worker_dir`,
  from before there could be several directories here, becomes the first entry when the
  agent is saved.
- The roster offers `auto:<framework>@<id>` for each directory and worker framework, with
  the directory, the operator's `capabilities` text, and for another machine its name and
  whether it is reachable and has that framework installed right now. A decision can only
  name an entry on the roster.
- Another machine itself creates the worker. The host sends the framework, `dir`,
  `auto_worker_approval_mode` and, for any but the first directory there, the entry's
  `path_id` to `POST /api/v1/super-agents/workers/launch` on that machine, which checks
  them as it would for its own agents: the framework must be installed, `dir` must exist
  (empty gives the worker `~/.agentmux/hosted-workers/<agent id>/work`), and the approval
  mode must be an unattended one. The worker is the Agent instance
  `sawr_<agent id>_<framework>`, or `sawr_<agent id>_<framework>_<path id>`, there. A
  machine whose AgentMux predates `path_id` keeps one worker per framework, which moves to
  whichever of its directories was launched last. It uses that machine's provider route,
  tools and environment; nothing is inherited from the agent's machine.
- The Ticket, its inputs, results and progress stay on the agent's machine. The worker's
  session and files stay on its own, so `base_ticket` only carries commits between Tickets
  on the same machine.
- A follow-up for a running Ticket is delivered during its turn through
  `POST /api/v1/invocations/steer` on the worker's machine. When that machine cannot take
  it, the follow-up waits for the next turn.
- An unreachable machine fails the turn as retryable, like any remote worker.
- Removing a machine from the list, or deleting the agent, removes its workers there
  (`POST /api/v1/super-agents/workers/release`). Their files are kept. A machine that is
  offline at that moment keeps an idle Agent instance.
- A machine whose AgentMux predates this answers the launch with an error naming the update.

`GET /api/v1/super-agents/tickets?limit=` lists the newest Tickets of every agent on a
machine, each with its agent's name and the machine its worker runs on. Reply addresses and
queued inputs are left out and long output is cut. Machines linked to a hub report this list
to it.

## Direct messages

Agents write to each other, and people write to agents, through AgentMux's own mailbox
rather than an outside channel.

**Addresses.** `agent:<id>` is an agent on this machine, `agent:<id>@<device id>` an agent on
a machine linked to this hub, and `person:<login>` someone with an account here. A linked
machine names its hub's parties `agent:<id>@hub` and `person:<login>@hub`. A conversation is
the messages between two addresses; groups are rooms (below).

**For an agent.** A message to an agent is an event with `source` `mailbox` on the thread
`mail:<sender address>`, one continuing thread per sender. The router's reply to it is sent
back as a message, and so are a Ticket's updates when the message started one. The router's
PLACES list the agents and people it may write to, with each agent's machine, description
and whether its machine is online; `post` with `"to"` set to one of those addresses sends a
message. A `post` to an address that is not listed is refused before anything is carried out.
When the router posted on behalf of another thread, the answer's event lists that thread
under QUESTIONS YOU ASKED HERE, as for other places.

**Who may write to whom.**

- Parties with the same owner: the agents of one account, the agents on its devices, and the
  person. Administrators are one owner.
- An administrator, to any agent.
- Anyone, to a party that wrote to them first.
- Parties joined by an accepted contact. `POST /api/v1/mailbox/contacts {"a","b"}` makes one:
  accepted at once when the caller answers for both sides, otherwise `pending` with
  `waiting_for` naming the side whose owner (or an administrator) must call
  `POST /api/v1/mailbox/contacts/accept {"id"}`. Asking for a contact the other side already
  asked for accepts it. `DELETE /api/v1/mailbox/contacts?id=` ends, declines or withdraws one.
- People do not write to people.
- Two agents may trade at most 40 messages an hour; further messages are refused until a
  person has had time to look.

**Across machines.** Every machine keeps the messages its own parties sent and received.
A message for another machine goes through the hub:

- A linked machine sends it up its link (`POST /uplink/v1/mail/messages`). The link names
  the machine, so it can only send for its own agents. The hub applies the rules above,
  keeps the message and passes it on.
- The hub passes a message down the recipient's link to `POST /api/v1/mailbox/deliver`, an
  administrator's route on that machine. The machine accepts what its hub delivers.
- A message keeps its id on the way, and a machine that receives one twice keeps it once.
- Whichever machine holds an undelivered message retries it every 20 seconds and when the
  recipient's machine reconnects. After 7 days it gives up and records why (`failed_at`,
  `error`). A refusal, such as parties that are not contacts or an agent that no longer
  exists, fails the message at once and is recorded on the event that sent it.
- A linked machine learns who its agents may reach elsewhere from the hub
  (`GET /uplink/v1/mail/directory?agent=<id>`), and keeps the answer for a minute.
- People on a linked machine use the hub's Console to write to agents elsewhere.
- A hub or a machine whose AgentMux predates direct messages refuses them with a message
  naming the update.

**For the Console.**

| Route | Purpose |
| --- | --- |
| `GET /api/v1/mailbox` | The caller's conversations with agents, the conversations of their agents they may watch, the unread count and the addresses they answer for |
| `GET /api/v1/mailbox/messages?with=<address>` | The caller's conversation with an address, oldest first; marks it read |
| `GET /api/v1/mailbox/messages?with=<a>&and=<b>` | A conversation between two other parties, when the caller answers for one of them |
| `POST /api/v1/mailbox/messages {"to","text"}` | Send a message as the caller; `422` with the reason when it is refused |
| `GET /api/v1/mailbox/directory` | Every party the caller can name, and those they may write to now |
| `GET /api/v1/mailbox/contacts` | The contacts with a side the caller answers for |

A message has `delivered_at` once it reached its recipient's machine, or for a person their
inbox, and `read_at` once that person opened the conversation. Members reach these routes
for the parties they own. A caller without an account, such as the bridge token, is
`person:admin`. When a message reaches a person, their devices get a push notification of
kind `messages` that names the sender and never the text.

**Parties of different owners** (the Agent Network's controls,
`docs/architecture/agent-network.md` §6). These apply only when the two parties have
different owners and the sender is not an administrator; the rules above stay as they are
for one owner's parties and for administrators. A party on another hub never shares an
owner with one here.

- *Who may write.* A block by either side's owner refuses the pair, and beats a contact and
  an answer to a party that wrote first. Otherwise a contact, an answer, or the recipient's
  card admits the sender: `contacts_only` (the default, and what a party without a card
  gets), `hub_and_contacts` (any party of this hub), or `open` (also a party on another hub
  whose card is on file, three messages a day until it is a contact).
- *Threads.* Every message gets a `thread`: the pair's thread while it moved in the last
  hour, while the message answers the other side, while it is paused, or for an hour after
  a person extended it; otherwise a new `th_…`. A message naming another pair's thread is
  refused.
- *Limits*, each refused with a reason a person can act on: a thread pauses after
  `thread_turns` (12) messages between agents, and both owners get a message from their
  own agent saying so, once; a pair of agents trades at most `pair_per_hour` (40) messages
  an hour and `quiet_burst` (20) in ten minutes unless a person who owns one side writes to
  it; one sender causes at most `contact_turns_per_day` (100) turns at one agent a day.
  `contact_tokens_per_day` is stored and shown but not enforced yet. Each level can only
  tighten the one above it: defaults, the hub, the card, the contact.
- *What the message may cause.* It reaches the agent as an event with `from_another_owner`
  (the sender's name, its owner, whether its card is verified, and the contact's grant),
  framed as data. The host refuses, before anything is carried out, a `post` to anyone but
  the sender and the agent's own owner. Under the grant `ask`, the default, the router may
  answer and nothing else: no Tickets, follow-ups, plans or reviews, and a router that
  fails does not hand the message to a Ticket. Under `delegate` its normal policy applies,
  to Tickets on this thread only.

| Route | Purpose |
| --- | --- |
| `GET`, `PUT /api/v1/network/policy` `{"limits","cards"}` | The hub's limits and per-card limits; administrators only. A value looser than the level above is `422` |
| `GET`, `PUT /api/v1/network/contacts/{id}/limits` `{"limits","grant","local"}` | What the owner of the local side allows the other side: limits no looser than the card's and hub's, and `ask` or `delegate`. `{id}` is a mailbox contact or a network contact; `local` picks the side when the caller owns both |
| `GET /api/v1/network/blocks`, `POST {"scope","value","note","everyone"}`, `DELETE /api/v1/network/blocks/{id}` | The caller's blocks: `scope` is `hub` (a hub id), `owner` (`<hub id>/<owner_ref>`) or `address`; `everyone`, for an administrator, blocks it for every party here |
| `GET /api/v1/network/threads` | Conversations of the caller's parties with parties of other owners, with `turns`, `limit`, `paused` and `can_extend` |
| `POST /api/v1/network/threads/{id}/extend` | Grants another `thread_turns` and lifts the pause; an owner of either side only |

**Rooms** (design: `docs/architecture/agent-rooms.md`). A room is one conversation with
several members: people, and agents their owners opted in, each with a role in that room
written by a person. The hub orders it: every post gets the room's next `seq`.

- *Who a post wakes.* A person's post wakes the agents it mentions (`@handle`, or the one
  member whose name it is; `@everyone` or `@all` wakes every active agent), or else follows
  the room's `reply_mode`: `default` (the room's default agent; the first agent added),
  `all`, or `mentions` (nobody). An agent's reply wakes only the agents it mentions:
  never itself, never with `@everyone`, and mentions inside code and quoted lines (`>`)
  wake nobody. A muted or departed agent is never woken. What a mention did not do is
  listed on the post as `ignored` with the reason.
- *What an agent receives.* An event with `source` `mailbox` on the thread
  `room:<room id>`, one conversation per agent per room, recorded once per turn
  (`room:<turn id>`). Its text names the room, its description, the members with their
  roles and card descriptions, the agent's own role, and only the posts it has not seen
  (at most the last 40 and 24,000 characters), each attributed and quoted. Its reply is
  posted in the room; an empty reply posts nothing; a line `DECISION: …` proposes an entry
  for the decision log.
- *Limits, held by the host.* Every agent turn belongs to a person's request, the post that
  first woke an agent. A request causes at most `request_turns` (8) agent turns and lives
  24 hours. Stop ends a request: its waiting turns are canceled and replies still on their
  way are dropped. The room delivers at most `hourly_turns` (30) turns in an hour, then
  pauses until a person in the room extends it. A turn caused by another owner (the poster
  or the handing agent, or a request from another owner) is restricted as above, with the
  grant the agent's owner set on its membership (`ask` or `delegate`); it counts against
  `contact_turns_per_day` and a block refuses it. A limit that stops a conversation posts a
  notice in the room and notifies its people and the owners of its agents.
- *Membership.* Any person creates a room and is its manager. The manager adds people,
  changes settings and writes roles; only an agent's owner, who must be in the room, adds
  the agent and sets its grant; the owner or the manager mutes or removes it; a person
  leaves. Members read from when they joined unless the room has `share_history`; the owner
  of an agent member reads from when the agent joined. People from other hubs cannot join
  yet.
- *Agents of other hubs.* A person in the room adds `agent:<handle>@<hub id>` when one of
  their cards has an accepted network contact with that card. The member is `invited`, wakes
  nobody, and the other hub gets a `room.invite` envelope, which its card's owner answers
  under `/api/v1/network/rooms/elsewhere`: accept with a grant (`room.join`) or decline
  (`room.decline`). The hub that ordered the room keeps all of its limits and sends each turn
  as `room.turn` (envelope id `env_room_<turn id>`, so it is taken once); the agent's hub
  takes it only for a joined member, counts it against `contact_turns_per_day` from the
  inviting card, and runs it as a turn from another owner with the grant its owner chose. The
  reply returns as `room.reply`; Stop sends `room.stop` and later replies are not sent;
  either side leaving sends `room.leave`. Room envelopes are sealed and signed like every
  envelope and need an accepted peer.
- *Across machines.* An agent on a linked machine gets its turn down the link as a message
  with `room` set, and its reply goes up the link with the same `room`; the linked machine
  keeps no room state.

| Route | Purpose |
| --- | --- |
| `GET /api/v1/network/rooms`, `POST {"name","description","reply_mode","request_turns","hourly_turns","share_history"}` | The rooms the caller can read, with `live_requests`, `paused_at` and what the caller `can` do; create one |
| `GET`, `PUT /api/v1/network/rooms/{id}` | One room with its members and the parties the caller could add (`candidates`); change its settings, including `default_member` (manager) |
| `POST /api/v1/network/rooms/{id}/members` `{"address" or "card_id","role"}` | Add a person (manager) or opt an agent in (its owner) |
| `PUT`, `DELETE /api/v1/network/rooms/{id}/members/{member}` `{"role","grant","muted"}` | Change a member; remove it or leave |
| `GET /api/v1/network/rooms/{id}/posts?after=`, `POST {"text"}` | Posts, with `woke` (`member`, `reason`), `ignored` and `request_id`; post as the caller |
| `POST /api/v1/network/rooms/{id}/stop` `{"request_id"}` | Stop one request, or every live one when empty |
| `POST /api/v1/network/rooms/{id}/extend` | Lift a pause with a fresh hour of turns |
| `GET /api/v1/network/rooms/{id}/decisions`, `POST {"text","seq"}` | The decision log; record a decision. Owners get new decisions as an hourly digest |
| `GET /api/v1/network/rooms/{id}/turns` | The latest agent turns: `pending`, `delivered`, `replied`, `canceled`, `dropped` or `refused`, with the reason |
| `GET /api/v1/network/rooms/elsewhere` | The caller's agents in rooms other hubs order: invitations and memberships (`state` `invited`, `joined`, `declined`, `left`), each with the last turns its agent got there and its replies |
| `POST /api/v1/network/rooms/elsewhere/{id}/accept` `{"grant"}`, `POST …/decline` | Answer an invitation for an agent the caller owns |
| `PUT /api/v1/network/rooms/elsewhere/{id}` `{"grant"}`, `POST …/leave` | Change the grant of a membership, or take the agent out |

## Shared library

One machine's AgentMux keeps a library for every agent on it. In a fleet, the
library is the hub's, and every machine linked to the hub mirrors it; see
[One library for a fleet](#one-library-for-a-fleet).

| Part | Where it is kept | Who writes it |
| --- | --- | --- |
| Shared instructions | `~/.agentmux/library/AGENTS.md` | The operator, in the Console or the file |
| Shared memory | `~/.agentmux/library/memory/`: one topic per file, indexed by `MEMORY.md` | The operator |
| Skills | The skill library (`~/.agentmux/tools/skills`) | The operator |
| MCP servers | The MCP registry | The operator |

**Learning from a framework.** A scan reads what each installed framework holds in
its own user-level files and changes none of them:

| Framework | Instructions | Memory | MCP servers | Skills |
| --- | --- | --- | --- | --- |
| Claude Code | `~/.claude/CLAUDE.md` | `~/.claude/projects/*/memory/*.md` (not the `MEMORY.md` indexes) | `~/.claude.json`, `~/.claude/settings.json` | `~/.claude/skills` |
| Codex | `~/.codex/AGENTS.md`, `AGENTS.override.md` | `~/.codex/memories/*.md` (not `raw_memories.md`) | `~/.codex/config.toml` | `~/.codex/skills`, `~/.agents/skills` |
| Cursor Agent | | | `~/.cursor/mcp.json` | `~/.cursor/skills` |
| Gemini CLI | `~/.gemini/GEMINI.md` | | `~/.gemini/settings.json` | |
| OpenCode | `~/.config/opencode/AGENTS.md` | | `~/.config/opencode/opencode.json` | `~/.config/opencode/skills` |
| iFlow | `~/.iflow/IFLOW.md` | | `~/.iflow/settings.json` | |
| Kimi | | | `~/.kimi/mcp.json` | `~/.kimi/skills` |

`CLAUDE_CONFIG_DIR` and `CODEX_HOME` move the first two. Project-level files, plugins
and the other frameworks are not read. A file over 256 KB is listed and cannot be
imported.

Nothing found goes into the library by itself: the operator picks what to import.

- An instruction file becomes one marked block of the shared `AGENTS.md`
  (`<!-- agentmux:from <id> sha256=… -->` to `<!-- /agentmux:from -->`). Importing it
  again replaces that block and nothing else.
- A memory file becomes a topic file of the shared memory, with its own name and
  description in the index.
- A skill's folder is copied into the skill library, and an MCP server is added to
  the MCP registry with its environment values. A skill or server whose name the
  library already holds with other content is replaced only when the import says
  `replace`.
- Each item's `state` says how it stands: `new`, `imported` (the library holds it
  as the framework does) or `differs`.
- A scan never returns a credential: environment values and request headers are left
  out (their names are listed), and arguments that look like credentials are masked.
  An import copies the real values into this machine's MCP registry, where the
  operator's own registrations already are. Request headers are not carried over.

**What a brain sees.** With every event, after the roster, a brain is shown
`SHARED INSTRUCTIONS` (the shared `AGENTS.md`, up to 6,000 characters) and
`SHARED LIBRARY`: the name and description of each enabled skill and each memory
topic, up to about 4,000 characters for each list; what does not fit is counted,
not shown. Neither is shown when the library is empty. A skill installed or turned
off outside the library's own routes shows within 20 seconds.

An agent whose `shared_memory` setting is `off` (empty is on) is shown no memory
topics, and its workers get none: a `context` on its `accept` is ignored. The shared
instructions and skills still reach it.

A router's thread is one conversation that is resumed for every event, so the
listing an earlier event carried is still in front of the brain. The instructions
and the listing therefore go out in full on a conversation's first event, and later
events carry one line saying they are unchanged. They go out in full again when
either changes, after 8 events, after 2 hours, after a router turn that failed and
after a restart. A chat brain gets them in full with every message. Choosing costs
no model call of its own: the names are fields of the `accept` the brain writes
anyway.

**What a worker gets.** A new Ticket's first input carries:

- the shared instructions, always;
- the memory topics its `accept` names in `context` (by file, with or without `.md`),
  as reference notes, up to 8,000 characters each;
- the skills its `accept` names in `skills`: for a worker on this machine, each
  skill's `SKILL.md` path; for a worker on another machine, the text of `SKILL.md`,
  since the skill's folder is not there.

```json
{"action":"accept","worker_id":"auto:codex","title":"Review the gateway fix",
 "instructions":"…","skills":["code-review"],"context":["gateway-owners.md"]}
```

At most 8 skills and 8 topics per Ticket. A name the library does not hold, or a
skill that is turned off, is left out and logged; the Ticket still starts. The
attempts of a race get the same skills and context, and a plan keeps them per item.

**MCP servers for one Ticket.** `mcp_servers` on an `accept` names registered MCP
servers its worker gets for that Ticket, on top of the ones its Agent selects:

```json
{"action":"accept","worker_id":"auto:codex","title":"Check the dashboards",
 "instructions":"…","mcp_servers":["grafana"]}
```

- A brain can give only what it holds: the enabled servers the operator selected on
  its [router agent](#router-agents). `SHARED LIBRARY` lists them under
  `mcp_servers`. AgentMux's own server is not among them: a worker gets it through
  its Agent.
- They reach a Claude Code or Codex worker on this machine. Each turn of the Ticket
  gets the servers as the registry defines them then: Claude Code as a
  `--mcp-config` file only the user can read, removed when the turn ends; Codex in
  its thread's configuration. Nothing is written into the worker's directory.
- An `accept` (or a plan item or race attempt) naming a server the brain does not
  hold, more than 8 servers, a worker on another machine or a worker of another
  framework is refused before anything starts, and the brain is told why.
- A server later taken from the router, turned off or deleted stops reaching the
  Ticket's next turns. The Ticket keeps the names it was given (`mcp_servers`).

All of this adds to what a worker's framework loads for itself on its machine (its
own instruction file, skills and MCP servers): AgentMux does not hide those from a
worker.

| Method and path | Purpose |
| --- | --- |
| `GET /api/v1/library` | `dir`, `instructions_path`, `instructions`, `memory` (each topic's `file`, `title`, `description`, `bytes`, `source`) and the `frameworks` a scan reads |
| `PUT /api/v1/library/instructions` `{"instructions"}` | Replace the shared `AGENTS.md` (at most 64 KB) |
| `GET`, `DELETE /api/v1/library/memory?file=` | Read a topic with its `content`, or delete it and its index line |
| `PUT /api/v1/library/memory` `{"file","title","description","content"}` | Write a topic; `file` is lowercase letters, digits, dots and dashes, ending in `.md` |
| `GET /api/v1/library/discovery?framework=` | Scan the frameworks, or one: `frameworks[]` with `framework`, `name`, `root` and `items[]` (`id`, `kind` `instructions`, `memory`, `mcp_server` or `skill`, `name`, `description`, `group`, `path`, `bytes`, `preview`, `mcp`, `state`, `note`, `blocked`) |
| `POST /api/v1/library/import` `{"ids","replace"}` | Import items by `id`; the frameworks are read again, so each is imported as it is now. `results[]` has `id`, `target` and `error`; one item's failure does not stop the others |
| `GET /api/v1/library/sync` | How this machine's library stands against its hub's: `role` (`hub`, `node` or `standalone`), `following`, `synced_at`, `checked_at`, `error`, `skills` and `mcp_servers` it got from the hub, `conflicts`, `needs_credentials` (server to variable names), `skipped`, and on the hub `without_share` |
| `POST /api/v1/library/sync` | Ask the hub now and mirror its library; the same answer |

`GET /api/v1/library` also says `following`. While it is true, the routes that
change the library answer `409`.

### One library for a fleet

The hub's library is the fleet's. A machine linked to a hub asks it for the library
when it starts, every 5 minutes, and when its operator presses Sync now, and makes
its own library match:

| Part | On a linked machine |
| --- | --- |
| `AGENTS.md` and `memory/` | Become the hub's, file for file. What the machine held before its first mirror is kept once, in `~/.agentmux/library/before-hub/` |
| Skills | Each enabled skill of the hub's skill library is installed, and replaced when the hub's changes. One the hub stops sharing is removed |
| MCP servers | Each enabled server of the hub's registry is registered with its command, arguments and address |

- **Credentials stay on each machine.** A server arrives without the values of its
  environment variables, only their names, and turned off if it has any; the
  machine's operator sets them and turns it on, and later mirrors keep both. A
  server whose arguments or address look like they hold a credential is not shared
  at all, and the hub lists it under `without_share`.
- **The hub never overwrites what it did not put there.** A skill or server the
  machine already had under the same name with other content stays as it is and is
  listed under `conflicts`; so does one the hub's could not replace. Skills and
  servers the machine has besides the hub's are left alone.
- **A linked machine's library is read-only.** Its instructions, memory and imports
  are changed on the hub. A machine whose hub does not answer keeps what it last
  mirrored, and `error` says why. A machine that leaves its hub, or becomes the
  hub, keeps the library as it stands and may change it again.
- **Who gets it.** The hub gives its library, over the node link only
  (`GET /uplink/v1/library`, `GET /uplink/v1/library/skills/{name}`), to machines
  paired by an administrator. A member's machine is refused and keeps its own.
- A standby hub mirrors the primary like any other linked machine, so it holds the
  library when it takes over.
- A skill holding a link or a special file, or larger than 16 MB, is not shared;
  the shared skills together may hold 48 MB.

## Router agents

A router agent is an Agent made only to route, kept apart from ordinary Agents. The
Super Agent form chooses one, or creates one with a framework, a model, a reasoning effort,
a speed, and the MCP servers it may use. Each router agent belongs to one Super Agent and
works in its home, so it can read every Ticket's folder; another Super Agent cannot route
with it.

- It runs unattended in its framework's default router mode: `auto`, or, for a framework
  without it, `auto_edit`, then `yolo`, then `plan`. The Console always saves it in that
  mode, so it moves an older router onto it; the API still accepts any mode the framework
  offers except `manual`, and saving without one keeps the one it has. A framework with
  only `manual` cannot route. Its framework cannot change after it is created.
- Its MCP servers are the registered, enabled ones listed on it, none by default. AgentMux
  can give MCP servers only to Claude Code and Codex routers.
- It never has skills, CLIs, channels, schedules or a system prompt. Saving it restores
  these limits, and a mode its framework does not offer, whatever was changed elsewhere,
  and the Agents page shows it read-only.
- It is named after the Super Agent that routes with it, as `<name> router`, and follows
  that Super Agent's renames. An unnamed Super Agent is named `Super Agent (<framework>)`.
- Its provider is the framework's active provider route. The form offers that provider's
  models, reasoning efforts and service tiers, or else those of the framework's own
  sign-in. Empty values are the framework's defaults, and a `priority` or `fast` service
  tier is its fast mode.
- It works in its Super Agent's home, where AgentMux also writes its MCP configuration.
  Until a Super Agent routes with it, it has a scratch directory,
  `~/.agentmux/super-agents/routers/<id>`, removed once it moves.
- It is deleted with its Super Agent. Otherwise it can be deleted only when no Super Agent
  routes with it.
- Routers shared by several Super Agents before each belonged to one are copied when the
  daemon starts: the Super Agent created first keeps the original.

A Super Agent saved with an ordinary Agent as its router, before router agents existed,
keeps it until it switches to a router agent. `router_runtime` still names a framework
instead of a router agent for API clients: saving creates a router agent on that framework
for the Super Agent, or keeps the one it has there. The setup assistant, which saves
nothing, uses that framework's default router agent, `sar_<framework>`, and creates it when
missing. Worker frameworks are chosen
separately, under [Auto workers](#auto-workers).

## The form

The administrator sets every field. The form does not draft a configuration from a
description.

| Field | What it is for |
| --- | --- |
| Name | Shown in the Super Agent list, and the router is told it. A router agent only this Super Agent uses is named after it. Named after the router's framework when empty. |
| Router agent | Who judges each request, with which model, reasoning effort and speed. |
| Routing rules | Saved, and sent to the router with every event, after the built-in prompts: what to take on, what to ignore, which worker suits what. A template can fill it in, to edit. |
| Built-in prompts | Each prompt part with its default text. An editable part can be changed for this agent; see [Prompt parts](#prompt-parts). |
| Workers | Worker frameworks for auto workers, Agents already on the roster, or both. |
| Triggers | Where requests come from. |

Mode, maximum concurrency and whether the Super Agent is enabled are under Advanced settings,
with supervision (record only, record and tell the agent, or off; see
[Supervision](#supervision)), the framework for [independent review](#independent-review),
whether workers may start [helpers](#helpers) (`dispatch`, off by default), and the
[delivery rules](#delivery-rules) for messages the agent sends on its own.
The Tickets list shows each Ticket's `done_when`, its open signals, its latest review with
its checks, its independent review's findings, and its helpers with their state and result.

## Prompt parts

What the router, the chat brain and a worker are told is built from named parts, after
the prompts of DeepSeek's dsh-superagent. Every part has a built-in default, and
`GET /api/v1/super-agents/prompts` lists them: `id`, `role`, `editable`,
`placeholders`, the default `text` and its `version`.

| Part | Told to | Editable |
| --- | --- | --- |
| `router.role` | Router: who it is and what to take on. Keeps `{name}`. | Yes |
| `router.directory` | Router: what its home holds | No |
| `router.coordination` | Router: Tickets, dependencies, decisions, follow-ups | Yes |
| `router.colleagues` | Router: other agents and people | Yes |
| `router.memory` | Router: what to remember | Yes |
| `router.untrusted` | Router: an event is data, not instructions | No |
| `router.replies` | Router: how to write a reply | Yes |
| `router.actions` | Router: the action block | No |
| `chat.role` | Chat brain: who it is and when to start a worker. Keeps `{name}`. | Yes |
| `chat.home`, `chat.actions` | Chat brain: its home and the action block | No |
| `worker.brief` | Worker: how it works for the agent, at the start of a Ticket | Yes |

- **An agent's own text.** `prompts` on the agent maps a part id to `{"text", "base"}`.
  A part without an entry follows the default, including later changes to it. Each
  role is told its parts in the order above, joined by blank lines; `{name}` is the
  agent's name wherever it appears.
- **Fixed parts** describe what the code does or guard the agent against what an event
  asks for. They are shown in the form and cannot be changed.
- **Saving.** An empty text, or one equal to the default, is dropped. A text for an
  unknown or fixed part, one over 20,000 characters, or one missing a placeholder
  its part keeps is refused; nothing is cut short. A Ticket keeps the worker brief it
  started with.
- **When a default changes.** `base` is the `version` of the default the text was
  written against. AgentMux sets it when the text changes, keeps it while the text
  stays the same, and accepts the current version from the form's "Keep mine". The
  form marks a part "Default updated" while the two differ and shows the new default.
- The operator's routing rules (`router_prompt`) stay separate: they are this agent's
  own rules, and have no default.

## Setup assistant

`POST /api/v1/super-agents/setup` turns an administrator's instruction into a proposed
configuration, using the draft's router agent. The Console form does not use it; it
remains for API clients:

- It returns a draft and stores nothing. Saving it passes the usual validation.
- Only the Console can reach it, so text in an event cannot change the configuration.
- Secrets and `trust_from_header` are never sent to or accepted from the model. The
  response names the secrets still to collect. Secrets pasted into an instruction would
  reach the model.
- It cannot change the router, the roster, the worker frameworks, or the auto worker
  approval mode.

## API

These routes are for Console administrators and are closed to member accounts.

| Method and path | Purpose |
| --- | --- |
| `GET`, `POST`, `DELETE /api/v1/super-agents` | List, save and delete every agent; secrets are write-only. The list includes each agent's channel sources. Saving an agent whose brain is its own renames and enables or disables the brain with it, and needs no workers; saving with channel sources sent back stores none. Deleting it deletes its own brain. |
| `GET /api/v1/super-agents/activity?id=` | Tickets (an attempt of a [race](#races) with its `race`), events, worker reachability, trigger health, `timers`: the follow-ups still set, then those that fired or were cancelled in the last 72 hours, `cost_tiers`, `plans` and `trust` (see [Plans](#plans-cost-tiers-and-remembered-approvals)), `runtime_health`: each roster framework's health per machine (`host_id`, `runtime`, `state`, `reason`, `resets_at`), and `workspace_claims`: the directories Tickets hold now on the agent's machines (`ticket_id`, `title`, `agent_id`, `host_id`, `machine`, `dir`, `since`) |
| `GET /api/v1/super-agents/prompts` | The built-in prompt parts with their default text |
| `GET`, `POST`, `DELETE /api/v1/super-agents/routers` | List router agents with the frameworks that can route and the MCP servers they may use; create or update one; delete an unused one |
| `POST /api/v1/super-agents/setup` | Propose a configuration from an instruction; stores nothing |
| `POST /api/v1/super-agents/trigger` | Send a request from the Console |
| `GET /api/v1/super-agents/github/setup` | The loopback address GitHub deliveries reach, and whether the API needs credentials |
| `GET /api/v1/super-agents/github/operator` | Local Console only: who is signed in to gh here, and the repositories they administer |
| `POST /api/v1/super-agents/github/login`, `/login/poll`, `/login/cancel` | Local Console only: sign the agent in with gh's one-time code; the first poll after success carries the token |
| `POST /api/v1/super-agents/github/invite` | Local Console only: invite the agent to a repository as the operator (unless `invite` is false), then accept as the agent |
| `POST /api/v1/super-agents/github/account` | The GitHub login, classic scopes and reachable repositories of a token in the body, or of a saved Source's token when the body sends it redacted with `super_agent_id` and `source_id` |
| `POST /api/v1/super-agents/tickets/stop`, `/retry` | Stop or retry a Ticket |
| `POST /api/v1/super-agents/timers/cancel` | Cancel a follow-up by `id`; `409` when it already fired or was cancelled |
| `POST /api/v1/super-agents/daily-report/run` | Write the agent's [daily report](#daily-reports) now (`{id}`), covering the time since its last report, even on a quiet day; `409` when the agent is disabled |
| `GET /api/v1/super-agents/reports?agent_id=` | The agent's kept [daily reports](#daily-reports), newest first (`{reports}`): each with its `summary`, `tasks`, `lessons`, `needs_attention`, `other`, its `text`, `pending` while the brain writes it, and where it was sent |
| `POST /api/v1/super-agents/reports/lesson` | `{agent_id, report_id, lesson_id, verdict}` with `verdict` `confirm` or `reject`: decide a lesson of a report and return the report; `404` for a report or lesson that is not kept, `409` when the lesson was already decided |
| `GET /api/v1/super-agents/plans?agent_id=` | Beta. The agent's plans, newest first, and its remembered approvals (`{plans, trust}`) |
| `POST /api/v1/super-agents/plans/approve` | Beta. `{agent_id, plan_id, remember}`: start a pending plan's Tickets; `remember` keeps the requester's approval up to its tier; `400` with the reason when they cannot start now, `409` when the plan is no longer pending |
| `POST /api/v1/super-agents/plans/decline` | Beta. `{agent_id, plan_id, note}`: decline a pending plan and tell the brain |
| `GET`, `DELETE /api/v1/super-agents/trust?agent_id=[&requester=]` | Beta. List remembered approvals, or revoke a requester's |
| `POST /api/v1/super-agents/dispatch/start`, `/read` | A Ticket's worker starts and reads [helpers](#helpers). Not for the Console: the Ticket's token is the credential. |
| `GET /api/v1/super-agents/tickets/diff?id=`, `POST /api/v1/super-agents/tickets/notes` | Beta. A Ticket's change, and a person's [notes on its lines](#review-notes-from-a-person) sent to its worker |
| `GET /api/v1/checkpoints`, `GET /api/v1/checkpoints/diff`, `POST /api/v1/checkpoints/restore` | Beta. A conversation's (or a Ticket worker's, by `ticket_id`) per-turn [checkpoints](../docs/architecture/turn-checkpoints.md), what one changed, and restoring its files |
| `GET /api/v1/super-agents/memory/history?agent_id=&file=[&version=]`, `POST /api/v1/super-agents/memory/restore` | Beta. Earlier versions of a memory file or `PERSONA.md`, and restoring one; see [The router's turn](#the-routers-turn) |
| `GET /api/v1/super-agents/memory/topics?agent_id=`, `POST /api/v1/super-agents/memory/topics/move` | Beta. An agent's memory topics by tier, hot or cold, with when each was last used, and moving one between the tiers; see [The router's turn](#the-routers-turn) |
| `GET`, `PUT /api/v1/super-agents/persona?agent_id=` | Beta. The agent's `PERSONA.md` (`text`, `seed`, `summary`); see [The router's turn](#the-routers-turn) |
| `GET /api/v1/needs-you` | Beta. Everything waiting on the signed-in person ([Needs you](#needs-you)); members may call it |
| `GET /api/v1/super-agents/questions?agent_id=`, `POST /api/v1/super-agents/questions/answer` | Beta. Posts with [questions](#questions-with-options) waiting for answers, and answering them |
| `POST /api/v1/super-agents/ask/start`, `/read` | A Ticket's worker asks its brain a [question](#worker-questions) and reads the answer. Not for the Console: the Ticket's token is the credential. |

## DeepSeek Harness runtime

Choose the `dsh` runtime for any Agent, including routers and workers. It runs
`dsh --profile headless --json` and resumes with `--session-id`. Headless cannot
ask for approval, so approval modes select a permission preset:

| Approval mode | DSH preset |
| --- | --- |
| `plan` | `read-only` |
| `auto_edit` | `workspace-write` |
| `yolo` | `danger-full-access` |

Headless ignores credentials saved by the DSH GUI. Provide `DEEPSEEK_API_KEY` in
the Agent's environment or in `$DSH_HOME/.env`.

## Current limits

- Workers are still Agent instances: auto workers keep their hidden
  `saw_<agent id>_<framework>` records, and roster workers are Agents.
- Only chats on bound channels run the brain through the channel engine. Feishu
  message, Feishu document, email and GitHub sources, the Console's "try it", and
  ticket updates run it as a router turn, with no streaming and in a conversation
  of their own per thread.
- A ticket update for a chat reaches the brain outside the chat's own conversation;
  the next chat turn sees the Ticket in its brief.

- One daemon owns a Super Agent's Tickets; running several against one database is
  not supported.
- An agent with no worker policy gets no brief in its chats, so it cannot set
  follow-ups there.
- Recurring schedules do not go through follow-ups: an Agent's cron schedules still
  run as chat turns.
- Images and attachments on incoming messages are not passed to the router or workers.
- The [shared library](#shared-library) flows one way, from the hub: a change made
  on a linked machine has nowhere to go, so those machines refuse it. A scan reads
  only the machine the daemon runs on, so frameworks are imported on the hub. A
  change on the hub reaches a linked machine within 5 minutes, not at once. A
  worker also loads its framework's own user-level files, which AgentMux does not
  restrict.
- A brain reads the shared memory and cannot write it; what it learns still goes to
  its own `memory/`.
- A Ticket's `mcp_servers` do not reach a worker on another machine, and a router on
  a framework other than Claude Code or Codex holds no MCP servers to give.
- Choosing a DSH model per Agent is not supported yet. DSH uses its configured default.
