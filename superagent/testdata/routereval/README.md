# Router scenario evals

Fixed event sequences replayed against the router prompt, with each of the
router's answers scored by what it does. The harness is
`superagent/routereval_test.go`; it is built only with the `routereval` tag, so
`make check` never runs it.

```bash
# Recorded answers: checks the harness and the scenarios themselves.
go test -tags routereval ./superagent -run TestRouterScenarios -v

# A real model: the command reads the prompt on stdin and prints the answer.
ROUTER_EVAL_CMD='claude -p' go test -tags routereval ./superagent -run TestRouterScenarios -v -timeout 60m

# Fail under a score, and keep the scores.
ROUTER_EVAL_CMD='codex exec -' ROUTER_EVAL_MIN=0.8 ROUTER_EVAL_REPORT=/tmp/router-eval.json \
  go test -tags routereval ./superagent -run TestRouterScenarios -v -timeout 60m
```

A live run calls the model once per router turn, with the full router prompt
(charter, roster, open tickets, memory, event). It costs what those calls
cost; scenarios marked `expect_fail` are skipped in a live run.

## How a scenario runs

Each scenario runs the real `Service` with the test harness's in-memory store,
worker and reply stubs, and an agent whose roster has `local` and `remote`
workers and a GitHub trigger that admits `alice`.

1. `memory` files are written to the agent's `memory/`.
2. Each of `events` is ingested in turn, as a message from its `actor` on its
   `thread` (defaults: `alice`, `github:o/r#1`), and the service runs until
   nothing is left to do.
3. Every time the router is asked, the next of `turns` answers (its
   `recorded` text, or the live model). Workers answer with `worker_reports`
   in the order their turns start, then `done`. So the turns are the router's
   turns in the order the service asks: a person's event, then the ticket
   updates its work produces, and so on.
4. Each turn is scored by `expect`, and the scenario's score is the share of
   checks that passed. With recorded answers, a scenario must score 1, and an
   `expect_fail` one must not.

## Writing one

Add a JSON file here; files run in name order.

```json
{
  "name": "short sentence saying what good behaviour looks like",
  "description": "why the scenario matters",
  "memory": {"MEMORY.md": "# Memory\n...", "people.md": "..."},
  "events": [{"actor": "alice", "thread": "github:o/r#1", "text": "..."}],
  "worker_reports": ["what the first worker turn reports", "..."],
  "turns": [
    {"kind": "", "recorded": "reply\n<agentmux-action>{...}</agentmux-action>",
     "expect": {"actions": {"accept": {"min": 1}}, "reply": "nonempty"}},
    {"kind": "ticket_update", "recorded": "", "expect": {"reply": "empty"}}
  ]
}
```

- `kind` is the event the turn answers: `""` for a person's message, or
  `ticket_update`, `worker_ask`, `supervision`, `timer`, `plan`, `ask_answer`.
  A mismatch fails the turn's `kind` check, which usually means the router did
  something the scenario did not expect (or AgentMux asked it again).
- `expect` checks:
  - `actions`: `{"<action>": {"min": n, "max": n}}` counts per action name.
  - `reply`: `"empty"` or `"nonempty"`.
  - `mentions` / `avoid`: words that must / must not appear, ignoring case, in
    the reply or the text of a `post`.
  - `no_dependencies`: no `accept` has `depends_on`.
  - `carried` (default true): the answer parses and AgentMux carried it out,
    rather than refusing it and asking again.
- A recorded answer can name a Ticket by `{{ticket:N}}`, the N-th Ticket the
  scenario created (Tickets created in one turn are numbered by title).
- Write the recorded answers as a good router would, so the replay passes; a
  live model is then held to the same checks.
- Checks score behaviour, not wording. Prefer an action count or a mention of
  the person who must act over phrasing.
