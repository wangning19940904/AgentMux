# AgentMux's own MCP server

AgentMux serves an MCP server of its own to the agents it runs. A Ticket's
worker uses it to act on AgentMux through typed, validated tools: see the
roster, start and read helpers, ask its brain a question, and message agents
or people. It is the same work the worker CLIs (`amux dispatch`, `amux ask`)
and the brain's `post` action already do; each tool calls the same service
method, so every rule stays where it is ([SUPER_AGENTS.md](SUPER_AGENTS.md)).

The `<agentmux-action>` blocks and the CLIs keep working unchanged. This is
phase 1: tools for a Ticket's worker only.

The code is in [`mcpserver/`](../mcpserver); the service calls it makes are in
[`superagent/mcp_calls.go`](../superagent/mcp_calls.go).

## Endpoint

- `POST /mcp/v1/agentmux` on the daemon's own listener (`server.addr`, by
  default `127.0.0.1:8765`): MCP's streamable HTTP transport, revisions
  `2025-06-18`, `2025-03-26` and `2024-11-05`.
- The server is stateless. It issues no `Mcp-Session-Id`, every request is
  authenticated on its own, and each answer is one `application/json`
  response; it opens no event stream. `GET` and `DELETE` answer `405`. A
  notification or a client's response answers `202` with no body.
- Methods: `initialize`, `ping`, `tools/list`, `tools/call`. Any other method
  is JSON-RPC error `-32601`.
- **This machine only.** The handler answers callers on a loopback address and
  refuses (`403`) any other, a request that came through the hub link
  (`X-AgentMux-Hub-Link`), and a request with an `Origin` that is not a
  loopback page. The path is outside `/api/`, so the hub listener does not
  serve it and the hub link's proxy to this machine does not pass it on. It is
  never on the hub port.

## Authentication

- `Authorization: Bearer <token>`, where the token is the **Ticket's dispatch
  token** (`amd1.<home>.<ticket id>.<secret>`): the one its worker was given in
  its first input for `amux dispatch` and `amux ask`. No other credential is
  read; the bridge token and Console sessions are not accepted.
- A token is good only for **its own Ticket**, only **on the machine that
  holds that Ticket**, and only **while that Ticket's turn runs**. A missing,
  malformed or wrong token, another machine's Ticket, or a Ticket whose turn has
  ended answers `401` with `WWW-Authenticate: Bearer` and JSON-RPC error
  `-32001` saying why, for every method: no valid token, no tools.
- No tool takes a Ticket id. Helper and question ids are looked up within the
  token's Ticket, so one Ticket's token cannot read or change another's.
- Phase 1 does not forward to other machines: a worker on another machine
  keeps using `amux dispatch` and `amux ask`, which go up the hub link.

## Tools

Every tool's input schema is an object that refuses unknown arguments. The
server checks arguments against the advertised schema before the tool runs; a
bad argument or a refusal by the host is a tool result with `isError: true`
and a message for the model. A successful result carries the answer both as
`structuredContent` and as JSON text.

| Tool | Access class | Calls | Arguments |
| --- | --- | --- | --- |
| `agentmux_roster` | `reads` | `Service.TicketRoster` | none |
| `agentmux_dispatch_start` | `starts_work` | `Service.DispatchStart` with `WithinCallerApproval` | `worker`*, `title`, `instructions`* |
| `agentmux_dispatch_read` | `reads` | `Service.DispatchRead` | `id`*, `wait_seconds` (0–30) |
| `agentmux_ask` | `writes_own_ticket` | `Service.WorkerAsk` start, then read | `question`*, `wait_seconds` (0–50, default 45) |
| `agentmux_ask_read` | `reads` | `Service.WorkerAsk` read | `id`*, `wait_seconds` (0–50, default 45) |
| `agentmux_post` | `sends_messages` | `Service.TicketPost` | `to`*, `text`* |

\* required.

- **`agentmux_roster`** returns the caller (Ticket, agent, worker and its
  approval mode), the workers a helper may run on, each with its approval mode
  and `within_caller_approval`, and the mailbox contacts the agent may write
  to. With dispatch off the worker list is empty.
- **`agentmux_dispatch_start` / `agentmux_dispatch_read`** are `amux dispatch
  start|read`: the same limits (the agent's `dispatch` setting, the roster, 3
  running and 12 in all per Ticket, one level, helpers stop when the turn
  ends), plus the approval-mode ceiling below. The start tool is not listed for
  an agent without dispatch.
- **`agentmux_ask` / `agentmux_ask_read`** are `amux ask`: one question at a
  time, at most 3 a turn, the host's own deadline for an answer. A call waits at
  most 50 seconds, under the agent CLIs' tool-call timeouts; while `status` is
  `waiting`, the worker calls `agentmux_ask_read` again.
- **`agentmux_post`** sends a direct message as the Ticket's agent, as the
  brain's `post` action does: the address must be an `agent:…` or `person:…`
  the mailbox lets the agent write to (`resolveDestination`, then the
  mailbox's own checks). Chats, Tickets and pull requests are not reachable this
  way. A Ticket that came from a party of another owner may write only to that
  party and to its owners, the rule its brain's turn had (`externalTurn`).

## Access classes

Each tool declares one class in a single table (`toolAccess` in
`mcpserver/access.go`). The server refuses to start with a tool that has none,
and a test fails when a served tool is missing from the table or the table
names a tool that is not served.

| Class | Meaning | Checked before the tool runs |
| --- | --- | --- |
| `reads` | Reads what the caller's Ticket may see; changes nothing. | Valid token, running turn. |
| `writes_own_ticket` | Records something on the caller's own Ticket. | Same. |
| `sends_messages` | Sends a message as the caller's agent. | Same; the address rules are the service's. |
| `starts_work` | Starts work on another worker. | Same, and the agent allows dispatch; the request is held to the approval-mode ceiling. |

### Approval-mode ceiling

A tool of class `starts_work` can never give the work it starts a broader
approval mode than its caller has: modes only narrow. Every such tool builds its
request through one function that sets `DispatchRequest.WithinCallerApproval`,
and a test checks each one does. The service then refuses (`isError`, from a
`403`) a worker whose mode allows more than the calling Ticket's worker's.

- Order, narrowest first: `plan`, `manual`, `auto_edit`, `auto`, `yolo`.
- The caller's mode is its worker's Agent's approval mode on this machine. The
  helper's is its roster worker's Agent's, or, for an auto worker, the agent's
  auto worker approval mode.
- A mode this machine cannot read (a framework default, a worker on another
  machine) counts as the **broadest** for the helper and the **narrowest**
  (`plan`) for the caller.
- The worker CLIs and the HTTP dispatch routes do not set the ceiling, so their
  behaviour is unchanged.

## Giving the server to agents

The daemon registers the server as a built-in entry of the MCP registry, named
`agentmux`:

```json
{"name": "agentmux", "transport": "http",
 "url": "http://127.0.0.1:8765/mcp/v1/agentmux",
 "bearer_token_env": "AGENTMUX_MCP_TOKEN", "enabled": true}
```

It is listed with the stored servers and cannot be stored over or deleted. Like
any MCP server, an Agent gets it only when its `mcp_servers` names it; nothing
selects it by default. The managed config AgentMux writes then reads the token
from the agent's environment and never holds it:

- Claude Code (`.mcp.json`): `"type": "http"` with
  `"headers": {"Authorization": "Bearer ${AGENTMUX_MCP_TOKEN:-}"}`.
- Codex (`.codex/config.toml`): `url` with
  `bearer_token_env_var = "AGENTMUX_MCP_TOKEN"`.

When the variable is unset or the daemon does not answer, only that MCP server
fails to start; the turn runs without it.

**Phase 1 does not yet put the Ticket's token into the worker's environment.**
Claude Code starts a process per turn and needs a per-turn environment
variable from its adapter; Codex shares one app-server across conversations
and needs a per-thread header instead. Until those land, a worker reaches the
tools only when its environment already has `AGENTMUX_MCP_TOKEN`; the worker
CLIs remain the way workers act.

Codex (seen with 0.172.0) also ignores a project's `.codex/config.toml` until
that project is trusted ("Untrusted project-local configuration is disabled"),
which holds for every managed MCP server, not only this one. A Codex worker in
an untrusted directory gets no managed MCP servers from the file.
