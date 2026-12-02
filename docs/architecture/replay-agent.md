# Replay agent: recorded turns without a model

Status: built · 2026-12-02 · package `agent/replay` · off unless enabled

The replay agent is a registered agent framework, `replay`, that plays
recorded turns back through the real engine: channel queue, task store,
approval flow, delivery and the Console. It needs no model, no account and no
network, so the Console and the channel engine can be exercised end to end for
free, and tests can drive whole channel turns deterministically.

The idea comes from T3 Code's replay provider (`dev-replay/*.ndjson`). AgentMux
replays at the level of `core.Event`, the adapter interface, rather than a
framework's wire protocol, so one fixture format serves every framework.

## Enabling it

The agent is registered only when the process that runs AgentMux has

```bash
AGENTMUX_DEV_REPLAY=1
```

(`true`, `yes` and `on` work too). Without it nothing is registered: `replay`
is not in `/api/v1/modules`, not offered as a runtime for new Agents, and an
Agent stored with `runtime_id = "replay"` fails to start like any unknown
framework. Production never sets the variable, so the agent cannot be picked
by accident. Code that wants it regardless (tests, tools) calls
`replay.Register()` or builds one with `replay.New`.

Once enabled, create an Agent with runtime `replay` (Console or
`POST /api/v1/agent-instances` with `"runtime_id":"replay"`) and bind it to a
channel. A `webhook` channel works without any IM account:

```bash
curl -X POST http://127.0.0.1:18799/inbound -H 'Content-Type: application/json' \
  -d '{"chat_id":"dev-1","user_id":"dev","text":"replay:long_stream go"}'
```

Settings, read from the Agent's environment first, then the process
environment:

| Variable | Meaning | Default |
| --- | --- | --- |
| `AGENTMUX_REPLAY_FIXTURE` | scenario a new session plays | `plain_answer` |
| `AGENTMUX_REPLAY_SPEED` | delay scale: `1` real time, `4` four times faster, `0` no delays | `1` |
| `AGENTMUX_REPLAY_FIXTURES` | directory of extra `*.ndjson` fixtures; same scenario name replaces a built-in one | none |
| `AGENTMUX_REPLAY_SESSIONS` | where session transcripts are written and read (see below) | `~/.agentmux/replay/sessions` |

## Playing a fixture

Each session plays its fixture's turns in order, one per message, and starts
over after the last. A message containing `replay:<scenario>` switches the
session to that fixture and plays its first turn, so one Agent can show every
scenario: `replay:approval clean the build`. An unknown name fails the turn
and lists the scenarios there are.

Built-in fixtures (`agent/replay/testdata/`, embedded in the binary):

| Scenario | What it shows |
| --- | --- |
| `plain_answer` | reasoning summary, streamed answer, token usage; two turns |
| `tool_calls` | a file read and a test run with output, then a summary |
| `approval` | a command approval that waits; accept and decline play different endings |
| `error` | the agent process fails mid-turn; the task ends `failed` |
| `usage_limit` | the framework's usage-limit message, which `framework.IsUsageLimit` recognises, with a reset time |
| `long_stream` | about 20 seconds of reasoning, tool calls and a long markdown answer, for UI work |

What the session supports, honestly:

- **Resume** (`core.ResumableAgent`): a session id given back continues from
  the next turn. The place is kept in memory, so only within one process.
- **Permission requests**: a `permission` event blocks the turn until
  `ResolveInteraction` or `RespondPermission` answers it, exactly like a real
  adapter, so the channel interaction cards, the Console and `/api/v1/
  channel-interactions/respond` all work. The answer picks which recorded
  events follow.
- **Interrupt**: stops the turn with an `interrupted` model response, as the
  Codex adapter does. A cancelled context ends it with an error event.
- **Steer** is refused with `core.SteerRejectedError`: a recording cannot take
  input mid-turn, so the engine keeps the message queued for the next turn.

Recorded ids are rewritten per live turn (`<session>-turn-<n>`, interaction
ids prefixed with it), so a fixture can play any number of times against the
store's unique keys.

## Session transcripts

Like the Codex and Claude Code CLIs, the replay agent keeps a transcript file
per session, `<AGENTMUX_REPLAY_SESSIONS>/<session id>.jsonl`, and the
`sessions` package reads it as provider `replay`. That is what the Console's
Sessions page shows in a replay conversation: the prompt, reasoning, each
tool call with its input, output and status, approval requests and answers,
errors, and the answer. Streamed output is written as whole messages when its
item ends; an answer that resumes after a tool call adds only its new text.

The format is `sessions.ReplayRecord`: a `session` line with the session id
and work directory, then one `message` line per `sessions.Message`. Tool rows
with the same call id merge; the agent prefixes call ids with the turn id so
a fixture that repeats them keeps each turn's rows apart.

Only agents made through the registry (an Agent on runtime `replay`) write
transcripts; `replay.New` writes them only when `Options.TranscriptDir` is
set, so tests stay out of the home directory. Writing is best effort and
never fails a turn. A replay session has no CLI, so its Sessions row offers
no Resume, Terminal or Delete; remove old transcripts from the directory by
hand.

## Fixture format

NDJSON, one record per line. The first line is a header, each turn starts with
a turn line, and every other line is one `core.Event` with snake_case field
names (`type`, `text`, `item_id`, `tool_name`, `tool_input`, `tool_result`,
`status`, `usage`, `interaction`, `metadata`, `error`, ...):

```json
{"replay":"header","version":1,"scenario":"approval","description":"..."}
{"replay":"turn","prompt":"Clean the build directory and rebuild."}
{"after_ms":150,"type":"output","item_id":"msg-1","delta":"I need to remove `build/`."}
{"after_ms":80,"type":"permission","interaction":{"id":"approval-1","kind":"command_approval","command":"rm -rf build && make build","cwd":"/home/user/acme/app"}}
{"when":"accept","after_ms":150,"type":"final","final":true,"text":"Done."}
{"when":"decline","after_ms":50,"type":"final","final":true,"text":"Skipped."}
```

Three fields are not part of `core.Event`:

- `after_ms`: delay since the previous event (or since the message, or since
  the permission answer), scaled by the speed.
- `delta`: for `output` and `thinking`, text appended to the item's text so
  far. Adapters send the whole text on every event; `delta` keeps a long
  answer from repeating itself on every line. `text` wins when both are set.
- `when`: play the line only if the turn's latest permission answer matches:
  `accept` (accept, acceptForSession, answered), `decline` (decline, cancel)
  or an exact decision.

Fixtures use placeholders, never real data: `/home/user` for the home
directory, `/home/user/acme/app` for the workspace, `acme/app` for the
project, `replay-model` for the model. `TestBuiltinFixturesParseAndHoldNoUserData`
fails on a local path, the current user's name or home directory.

## Recording a new fixture

`replay.Recorder` tees a real session: `recorder.Wrap(session)` returns a
session that writes every event it passes on, with timing, `delta`
compression, and `when` set on events after a permission answer. It replaces
the work directory, home directory, user name and host name with the
placeholders, and model names with `replay-model`
(`RecordOptions.KeepModelNames` keeps them).

To record from a real framework, run the flag-gated test. It runs a real,
billed turn:

```bash
go test ./agent/replay -run TestRecordFixture -count=1 -v \
  -replay.record=codex \
  -replay.out=/tmp/fixtures/wc_lines.ndjson \
  -replay.workdir=/tmp/sandbox \
  -replay.prompt='Run `wc -l notes.txt` and tell me the result'
```

Other flags: `-replay.scenario` (defaults to the file name), `-replay.answer`
(`accept` or `decline` for every permission request), `-replay.approval_mode`
(default `manual`), `-replay.timeout`, and `' || '` inside `-replay.prompt` for
several turns. Without `-replay.record` the test is skipped.

Then read the whole file before using or committing it: tool output, command
lines and metadata can still carry hostnames, paths outside the workspace,
internal service names or secrets the scrubber does not know. Edit by hand
where needed (drop native ids, shorten output, add a `when: decline` branch).
Try it by pointing `AGENTMUX_REPLAY_FIXTURES` at its directory and sending
`replay:<scenario>`; commit it to `agent/replay/testdata/` only if it is
useful to everyone and generic.

## Tests

`agent/replay/engine_test.go` runs channel turns end to end on `core.Engine`
at speed 0: every built-in fixture, the follow-up turn of a session, and the
approval fixture through the interaction flow (card with nonce, answer
message, stored interaction resolved, accept and decline endings). It waits
on the engine's `task.completed` hook and the interaction card, never on
sleeps or polling.

## Known gaps

- Answering an approval from a browser-signed-in Console is refused by the
  server ("accepted only from the local console"); the desktop app, the
  loopback API or the channel card answer it.
- Replay transcripts are never pruned.
- Other frameworks without a transcript reader in `sessions` (opencode,
  cursor, gemini, ...) still show "session not found" in the transcript pane.
