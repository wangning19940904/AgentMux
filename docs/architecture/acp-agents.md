# ACP agents

`agent/acp` runs any agent that speaks the
[Agent Client Protocol](https://agentclientprotocol.com) (ACP) as a local
command over stdio. AgentMux is the ACP **client**: it launches the agent,
negotiates capabilities, opens a session and sends each turn as a prompt. The
agent's `session/update` notifications become `core.Event` values, and its
permission requests become `core` permission events.

The runtime id is `acp`. One adapter serves every ACP agent, with no
per-agent branches. When an agent lacks part of the spec, AgentMux falls back
to what the agent advertises. It does not work around one agent's quirks. If
an agent breaks the spec, report it to that agent's maintainers with a
protocol transcript; do not add a special case here.

## Protocol version

AgentMux implements **ACP protocol version 1** (the stable major version),
checked against the `agent-client-protocol` repository at commit `cf69bdd`
(1 December 2026, schema crate 1.22.0). `initialize` sends
`protocolVersion: 1`. If the agent answers with any other version, AgentMux
stops it and reports the mismatch, as the spec's version negotiation asks.
The v2 draft and every `unstable` method are not used.

There is no official Go SDK. The official libraries are Rust, TypeScript,
Python, Kotlin and Java, and the Go SDKs on the site's community page are
third-party. The client is a small JSON-RPC 2.0 implementation in the package
(`jsonrpc.go`): newline-delimited messages on stdin and stdout, with stderr
kept for error reports. That way `go.mod` gains no dependency.

## Adding an ACP agent

Create an Agent whose runtime is `acp`, and set two keys in its
**environment**:

| Key | Value |
| --- | --- |
| `AGENTMUX_ACP_COMMAND` | The executable: a name looked up in `PATH`, or a path. |
| `AGENTMUX_ACP_ARGS` | The arguments as a JSON array of strings, e.g. `["acp","serve"]`. Optional. |

The command runs directly with these literal arguments. No shell is
involved, so there is no expansion, quoting or word splitting. The adapter
reads both keys and removes them from the agent's environment. All other
environment entries are passed through, on top of AgentMux's own
environment, as for every other framework. This uses the existing Agent
`env` field, so ACP needs no new column or migration.

For example, TRAE CLI:

```json
{
  "runtime_id": "acp",
  "env": {
    "AGENTMUX_ACP_COMMAND": "coco",
    "AGENTMUX_ACP_ARGS": "[\"acp\", \"serve\"]"
  }
}
```

For any other agent, its own documentation gives the command that starts its
ACP server. Sign-in belongs to the agent: sign in with the agent's own CLI
first. If `session/new` fails with `auth_required`, the error lists the
agent's advertised sign-in methods. AgentMux does not install agents, read
the ACP registry, or run sign-in flows.

The process starts in the Agent's working directory, and that directory is
the session's `cwd` and its only workspace root.

## Lifecycle

- **One process per session.** `StartSession` launches the agent, runs
  `initialize` and opens an ACP session. That process serves every turn of
  the AgentMux session. `Close` sends `session/close` (only when advertised),
  closes stdin and kills the process group if the agent has not exited
  within 3 s.
- **Initialize timeout.** An agent that does not answer `initialize` within
  30 s is killed, and the error carries its stderr tail. `session/new`,
  `session/load` and `session/resume` get 2 minutes, since agents connect MCP
  servers before they answer.
- **Turns.** `Send` sends one `session/prompt`. One turn runs at a time; a
  second concurrent `Send` is refused.
- **Restart.** If the process has exited (a crash, or a kill after a
  cancellation the agent ignored), the next `Send` starts a new process. It
  continues the session if the agent can resume. Otherwise the turn opens a
  new session and starts with a notice event (`acp_notice=session_reset`)
  saying the earlier conversation is gone.

## Capability mapping

Client capabilities AgentMux advertises in `initialize`:

| Capability | Advertised | Notes |
| --- | --- | --- |
| `fs.readTextFile` | yes | Paths must be absolute and inside the workspace root. |
| `fs.writeTextFile` | yes | Inside the workspace root only. Some paths are refused (see below). |
| `terminal` | no | Not implemented. The agent runs commands itself. |
| `auth.terminal` | no | AgentMux does not run sign-in flows. |
| `elicitation`, `plan`, `session.notices`, `session.compaction`, `session.configOptions.boolean`, `subagents` | no | Not implemented, so the agent must not send these. |

Agent capabilities AgentMux uses:

| Agent capability | AgentMux behaviour |
| --- | --- |
| `sessionCapabilities.resume` | `StartSessionResume` calls `session/resume`. `NativeSessionID` returns the session id. |
| `loadSession` (without `resume`) | `StartSessionResume` calls `session/load`. The replayed history arrives with no turn open and is discarded. |
| neither | `NativeSessionID` is empty, so the Engine never stores a resume handle. `StartSessionResume` opens a new session, as the Engine does for runtimes without resume. |
| `sessionCapabilities.systemPrompt` | The Agent's system prompt is sent on `session/new`, `session/load` and `session/resume` with mode `append`. Without it, no system prompt is sent. |
| `sessionCapabilities.close` | `Close` sends `session/close`. |
| `promptCapabilities`, `mcpCapabilities` | Unused. Prompts are a single text block, the baseline every agent must accept. `mcpServers` is always empty. |
| `_meta` extensions (vendor steering, goals, …) | Ignored. They are outside the spec. |

If resuming fails (for example, the agent no longer knows the session), a new
session is opened, and the first turn starts with a notice.

Optional `core` interfaces the adapter implements:

- `core.ResumableAgent` and `core.NativeSessioned`, as described above.
- `core.RuntimeSettingsSession`, for the approval mode only. ACP v1 has no
  stable model selection, so no model, effort or speed settings are offered.

- `core.InteractionResolver`, so channel cards, the local console and guards
  answer the agent's permission requests by interaction id.

The session does **not** implement `core.InteractiveAgentSession`, which adds
`Steer`, `Interrupt` and `ActiveTurnID`. ACP v1 has no way to steer a running
turn, and offering it would show a steering control that always fails.
Cancelling a turn's context sends `session/cancel`. An `Interrupt` method does
the same, but the Engine reaches it only through `InteractiveAgentSession`.

## Session updates

| `sessionUpdate` | `core.Event` |
| --- | --- |
| `agent_message_chunk` | `EventOutput`. `Text` holds the current message so far (`ItemID` = `messageId`). A tool call or a new `messageId` starts a new message. The final answer is the last non-empty message. |
| `agent_thought_chunk` | `EventThinking`, accumulated. |
| `tool_call` | `EventToolUse` start: `ToolCallID`, `ToolName` (the tool's `name`, else its `title`, else its `kind`), `ToolInput` (the command or path from `rawInput`, else the locations, else the title), `ToolInputRaw`. `Metadata` carries `acp_tool_kind` and `acp_tool_title`. |
| `tool_call_update` | Merged into the tracked call. Reaching `completed` or `failed` emits the result `EventToolUse` (`ToolResult` from the content text, diffs or `rawOutput`; `Err` set when the call failed). |
| `plan` | `EventThinking` with a checklist, `Metadata.acp_update=plan`. |
| `usage_update` | Kept, and reported on the final event as `acp_context_used`, `acp_context_size`, `acp_cost_amount` and `acp_cost_currency`. This is context-window occupancy and cumulative cost, not per-turn tokens, so it is not a `core.TurnUsage`. |
| `available_commands_update`, `current_mode_update`, `config_option_update`, `session_info_update`, `user_message_chunk` | Not mapped. |

The prompt's stop reason ends the turn:

- `end_turn`, `max_tokens`, `max_turn_requests` and `refusal` produce
  `EventFinal`, with the stop reason in `Status` and `Metadata.stop_reason`.
- `cancelled` produces `EventError` with status `cancelled`, wrapping
  `context.Canceled`.

## Permissions and approval modes

An agent's `session/request_permission` is answered according to the Agent's
approval mode. **The mode is enforced at the client boundary, by how AgentMux
answers permission requests. It is not enforced natively by the agent.** The
agent is never told the mode, and anything the agent does without asking is
outside AgentMux's control. To restrict what the agent may do at all, use
the agent's own configuration.

| Mode | Answer |
| --- | --- |
| `manual` (default) | Every request goes to a person. |
| `auto_edit` | A request about an `edit`, `delete` or `move` tool call is approved when every path the call names is inside the workspace root. That means its `locations`, its `diff` paths, and its `rawInput` keys `path`, `filePath` and `file_path`. Anything else goes to a person, including a call whose paths cannot all be checked. |
| `auto`, `yolo` | Approved. |

`plan` is not offered: answering permission requests cannot make an agent
plan instead of act. The modes are listed under `acp` in
`core.ApprovalModeValuesForRuntime`.

Automatic approval picks the agent's own `allow_once` option. It falls back
to `allow_always` only when the agent offers no one-time option. If the agent
offers no allow option at all, the request goes to a person.

A request that goes to a person becomes an `EventPermission`. Its
`Interaction` is one of three kinds:

- `command_approval` for `execute` tools, with `Command`.
- `file_change_approval` for edits, with the paths in `Reason`.
- `permission_approval` for anything else.

`Metadata.acp_permission_options` lists the agent's options. The answer comes
through `ResolveInteraction` (channel cards, the local console, guards) or
`RespondPermission`, which answers the oldest pending request. Decisions map onto the agent's own option ids,
which are passed through unchanged:

| Decision | Option sent |
| --- | --- |
| `accept` | `allow_once`. If the agent offers only `allow_always`, the call fails and asks for an explicit choice. |
| `acceptForSession` | `allow_once`, as for `accept`. A card's "allow for this session" lasts until AgentMux restarts, but the agent remembers `allow_always` for a scope it decides, which may be longer. To choose `allow_always`, pass its option id. |
| `decline` | `reject_once`, else the `cancelled` outcome. `reject_always` is never chosen for the user, because the agent would remember it. |
| `cancel` | the `cancelled` outcome |
| any offered `optionId` | that option |

Every request can be declined, and every request is answered:

- A request nobody answers within 10 minutes is declined. The 10 minutes
  matches the channel interaction cards' expiry.
- A request that arrives after the turn was cancelled gets the `cancelled`
  outcome.
- Every request still pending when the turn ends gets the `cancelled`
  outcome.

## File system

`fs/read_text_file` and `fs/write_text_file` resolve the path with symlinks
followed for every part that exists. They compare the result with the
canonical workspace root, component by component, and refuse anything
outside it. So a symlink inside the workspace cannot lead a write out of it,
and a workspace reached through a symlink (macOS `/var` → `/private/var`)
still contains its own files.

Outside `yolo`, writes are also refused under `.git/` and to agent, editor
and MCP configuration: the top-level `.claude`, `.codex`, `.gemini`,
`.cursor`, `.qoder`, `.vscode`, `.idea`, `.agentmux` and `.mcp.json`. The spec
asks clients to get consent before such writes, and an fs call cannot ask
mid-flight. The agent can still change those files with its own tools, after
its own permission request.

## Ending a turn

Every way a turn can end closes open tool calls and pending permission
requests, so no renderer is left waiting:

| Exit | Tool calls still open | Pending permissions | Last event |
| --- | --- | --- | --- |
| Completion | `interrupted`, "ended the turn without reporting a result" | answered `cancelled` | `EventFinal` |
| Cancel (context or `Interrupt`) | `cancelled` | answered `cancelled` at once | `EventError`, status `cancelled` |
| Agent error on `session/prompt` | `failed`, with the error | answered `cancelled` | `EventError`, status `failed` |
| Process exit | `failed`, with the exit status and stderr tail | dropped (nobody left to answer) | `EventError` with exit status and stderr tail |

On cancel, AgentMux sends `session/cancel`. It sends it once more on the
first update that follows, in case the agent had not registered the prompt
when the first one arrived. It then waits up to 10 s for the prompt to end
with `cancelled`. An agent that does not end it has its process group killed,
and the next turn restarts it.

The last 8 KiB of stderr is kept. Errors from start-up, `session/new` and a
crashed process include its last 20 lines. A line on stdout that is not JSON
breaks the spec. It is recorded in that tail as `[non-ACP stdout]` and
otherwise ignored.

## Known gaps

- **Steering and channel stop.** Without `InteractiveAgentSession`, a
  follow-up message queues instead of steering. A channel stop cancels the
  turn's context, which sends `session/cancel`, rather than calling
  `Interrupt`.
- Not implemented: terminals, elicitation, image or file prompt content,
  passing MCP servers, `session/list`, `session/set_config_option` (model and
  mode pickers), subagents, and sign-in. Each is either not advertised or
  not called.
- The Console has no form for adding an ACP agent yet. Set the environment
  keys through the Agent's environment settings or the API.

## Testing

`agent/acp` tests run the test binary itself as a fake ACP agent
(`fakeagent_test.go`, selected by `ACP_FAKE_AGENT=1`). They cover:

- a streamed answer with thoughts, a plan and usage
- a tool call that reads a workspace file through `fs/read_text_file`
- allowing and denying a permission, passing the agent's option ids through,
  declining without a reject option, and the permission timeout
- each approval mode
- cancelling mid-turn, including a cancel that arrives before the agent
  registered the prompt, and an agent that ignores the cancel
- resume through `session/resume` and `session/load`, and its absence when
  not advertised
- the system prompt only when advertised
- the `initialize` timeout
- a crash mid-turn

`policy_test.go` covers workspace containment (symlinks, protected paths)
and option selection.

`TestLiveAgent` runs a real agent when `ACP_LIVE_COMMAND` (and optionally
`ACP_LIVE_ARGS`) is set:

```bash
ACP_LIVE_COMMAND=coco ACP_LIVE_ARGS='["acp","serve"]' go test -run TestLiveAgent -v ./agent/acp
```
