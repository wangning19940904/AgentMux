# Claude Code permission relay

When Claude Code's permission mode would ask a person before a tool call, the
relay sends that question to AgentMux's approval flow, the same one Codex
approvals use: a `core` permission event, a `channel_interactions` row, a
Feishu/Slack card or Console prompt, and phone push. The answer goes back to
Claude. Without the relay, a headless `claude --print` run denies such calls.

Code: `agent/claudecode/relay.go` (transport and mapping) and
`agent/claudecode/relay_version.go` (switch and version check).

## Switching it on

The relay is off by default, so existing agents keep the one-shot transport.
Turn it on per agent with either of these:

- agent config `permission_relay = true`, which core does not pass through
  yet, so it is for embedders and tests;
- agent environment `AGENTMUX_CLAUDE_PERMISSION_RELAY=1` (also `true`, `on`
  or `yes`), editable per agent in the Console today.

Health-check agents always use the one-shot transport.

## Version floor

The relay needs `claude --version` ≥ **2.1.330**, the only version this
protocol was verified against (2026-12-02, the build bundled with the Claude
desktop app). The adapter runs `claude --version` once per binary path and
caches the answer. If the version is older or the output is unreadable, it
logs one warning and keeps the one-shot transport. Lower `minRelayVersion`
once an older CLI has been checked with the same probe.

## Verified protocol

Verification method: the real 2.1.330 CLI ran against a local fake Messages
API (`ANTHROPIC_BASE_URL`) that scripted tool calls, under a scratch `HOME`.
A small driver wrote to stdin and logged stdout. T3 Code's
`ClaudeAdapterV2.ts` uses the same callback through the Agent SDK
(`canUseTool`, installed in every permission mode).

### Flags

```
claude --print --input-format stream-json --output-format stream-json --verbose \
  --include-partial-messages [--append-system-prompt …] [--model …] [--effort …] \
  <permission-mode flags> [--resume <native-id>] \
  --permission-prompt-tool stdio [--allowedTools <rules>] [--add-dir <dir>]…
```

- `--permission-prompt-tool stdio` is required. It is not listed in
  `--help`; without it, an ask is denied in-process. For a write in the work
  dir, the tool result reads "Output redirection … needs approval" and no
  control request is sent.
- `--permission-prompts host|none` (default `host`) exists in 2.1.330. The
  relay leaves it at the default.
- The process still runs one prompt per turn, as before. The prompt goes on
  stdin instead of argv. Stdin stays open while the turn runs, and the
  adapter closes it after the `result` line so Claude exits.

### Host → Claude (stdin, one JSON object per line)

```json
{"type":"control_request","request_id":"<id>-init","request":{"subtype":"initialize"}}
{"type":"user","session_id":"","parent_tool_use_id":null,
 "message":{"role":"user","content":[{"type":"text","text":"<prompt>"}]}}
```

Allow, with `updatedInput` echoing the tool input:

```json
{"type":"control_response","response":{"subtype":"success","request_id":"<req>",
 "response":{"behavior":"allow","updatedInput":{…}}}}
```

Allow for the session. These are Claude's own `permission_suggestions` with
`destination` forced to `"session"`, so no settings file is written:

```json
{"behavior":"allow","updatedInput":{…},"updatedPermissions":[
  {"type":"addRules","rules":[{"toolName":"Bash","ruleContent":"echo probe-ok *"}],
   "behavior":"allow","destination":"session"}]}
```

Deny, optionally also stopping the turn:

```json
{"behavior":"deny","message":"The user declined this action.","interrupt":true}
```

Interrupt the running turn (verified, not used by AgentMux, see "Stopping"
below):

```json
{"type":"control_request","request_id":"<id>","request":{"subtype":"interrupt"}}
```

### Claude → host (stdout)

The usual stream-json lines (`system`, `stream_event`, `assistant`, `user`,
`result`), plus these:

```json
{"type":"control_request","request_id":"db6c…","request":{"subtype":"can_use_tool",
 "tool_name":"Bash","display_name":"Bash",
 "input":{"command":"echo probe-ok > probe-out.txt && cat probe-out.txt","description":"Print probe-ok"},
 "description":"Print probe-ok",
 "permission_suggestions":[
   {"type":"addRules","rules":[{"toolName":"Bash","ruleContent":"echo probe-ok *"}],"behavior":"allow","destination":"localSettings"},
   {"type":"addDirectories","directories":["/…/work"],"destination":"session"}],
 "blocked_path":"/…/work/probe-out.txt","tool_use_id":"toolu_…"}}
{"type":"control_cancel_request","request_id":"db6c…"}
{"type":"control_response","response":{"subtype":"success","request_id":"<id>","response":{…}}}
```

- After an `interrupt`, Claude sends `control_cancel_request` for each
  pending `can_use_tool`, acknowledges the interrupt with
  `{"still_queued":[]}`, and ends the turn with a `result` line. The process
  then exits with status 1 once stdin closes.
- After a `deny` with `interrupt:true`, Claude ends the turn with a `result`
  (`is_error:true`, `terminal_reason:"aborted_tools"`) and also exits with
  status 1. The adapter treats that exit as the person's stop, not as an
  error.
- `AskUserQuestion` arrives as `can_use_tool` with
  `"requires_user_interaction":true` and
  `input.questions[{question,header,options[{label,description}],multiSelect}]`.
  The answer is `allow` with `updatedInput.answers` keyed by question text,
  e.g. `{"Which color?":"Red"}`. Claude replies to the model with
  `"Which color?"="Red"`.
- Read-only commands, and anything the permission mode already allows, never
  reach the host. In 2.1.330, `acceptEdits` allowed a write in the work dir
  without asking, and the `plan` and `auto` modes decided with their own
  classifier.

## Mapping onto AgentMux

| Claude request | `core.AgentInteractionKind` | Notes |
| --- | --- | --- |
| `Bash` | `command_approval` | `Command` is `input.command` |
| `Edit`, `MultiEdit`, `Write`, `NotebookEdit` | `file_change_approval` | `Reason` is the path |
| `AskUserQuestion` | `user_input` | question ids `q1…`; answers joined with `, ` |
| anything else (MCP, WebFetch, `ExitPlanMode`, …) | `permission_approval` | |

| AgentMux decision | Response sent to Claude |
| --- | --- |
| `accept` | `allow` |
| `acceptForSession` | `allow` + session-scoped `updatedPermissions` |
| `decline` | `deny` |
| `cancel` | `deny` with `interrupt:true` |

Questions can be declined as well.

- **High risk** (allow once only): Claude offered no permission suggestion
  (nothing to scope a session grant to); `blocked_path` is outside the work
  dir; or the command contains a destructive or outward-facing marker (the
  Codex list).
- **Session grants across turns:** Claude keeps `session` rules only for one
  process, and AgentMux starts a process per turn. Rules and directories
  granted "for the session" are therefore passed again as `--allowedTools`
  and `--add-dir` on later turns of the same AgentMux session. Claude
  enforces both. They last until AgentMux restarts, as the card says.
- **Permission modes:** the existing mapping in `core/runtime_settings.go`
  is unchanged. Every mode is enforced by Claude itself (`manual`, which
  2.1.330 accepts and reports as `default`; `acceptEdits`; `auto`; `plan`;
  `--dangerously-skip-permissions`). AgentMux never answers in place of a
  person; only the guard or the engine's decline-when-unroutable answer for
  one.
- **Session interface:** the relay session is a `core.InteractionResolver`
  (cards, Console, guards and the decline fallback can answer it). It is
  deliberately not a `core.InteractiveAgentSession`, so queue cards offer no
  steer control it could not honour.
- **Stopping:** channel `/stop`, Console stop and the turn timeout cancel the
  turn's context, which kills the `claude` process tree, as with the
  one-shot transport. For an `InteractiveAgentSession` core sends `Interrupt`
  first, but cancels the context right after, so a graceful interrupt would
  rarely finish anyway. Pending requests die with the process, and a later
  `ResolveInteraction` for them fails. Claude's own interrupt is reached only
  through the `cancel` decision.
- **Other control requests from Claude** (`hook_callback`, `mcp_message`, …)
  get an error `control_response` straight away. AgentMux registers neither
  hooks nor SDK MCP servers.
- **Steering:** not offered. A user message written mid-turn would start a
  second Claude turn after the current one instead of joining it.

## Settling rows when a task ends (core, shared with Codex)

When a channel task ends for any reason (finished, failed, timed out or
stopped), `finishRemoteTask` marks the `channel_interactions` rows that task
left `pending` as `expired`, with `resolved_by = system-task-ended`, and turns
their cards to "expired". The claim is nonce-guarded, so an answer that races
the task's end either lands first or is refused. Before this, such rows stayed
`pending` in the Console until a restart (`system-restart`) expired them.
`expireRemoteInteraction` could not settle them, because it returns once the
owning task is no longer active.
