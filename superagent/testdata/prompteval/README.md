# Prompt eval

Runs a real model against the text AgentMux gives an agent's brain, and grades
what the brain does. It replaces the router scenario eval (`routereval`); its
scenarios are cases here now.

Use it when a change touches what the brain reads: the prompt parts in
`superagent/prompt_defaults.go`, the context `writeRouterContext` builds
(roster, health marks, open tickets, notes), the `PLACEMENT` note in
`superagent/placement.go`, or any other note shown with an event. Unit tests
cannot tell whether a model still does the right thing after such a change;
this can, within the variance of the model.

## What it measures

| Area | File | Measures |
| --- | --- | --- |
| actions | `cases/10-actions.json` | The brain's choice for an event: answer itself or accept a Ticket, attach instead of a second Ticket, `post` to the person who decides, `follow_up`, `plan` when approval is required, `race` only where a check decides, and nothing at all. |
| placement | `cases/20-placement.json` | Where new work runs: avoiding entries that are usage-limited, failing or offline, staying on the machine the work belongs to, and `machine_policy` left fixed for machine-bound work. |
| replies | `cases/30-replies.json` | What a report says: no internal codes from the worker's report, no repeated notice. |
| selfcheck | `cases/90-selfcheck.json` | Answers that are wrong on purpose. A replay without a model must fail them, which shows the graders work. Live runs skip them. |

Cases with `"role": "chat"` ask the chat brain: the brief `BrainBrief` builds,
then the message, as the channel engine sends it (without the engine's own
system prompt). The others ask the router through `routerPrompt`. Either way
the prompt is built by the real `Service` from this checkout, with its stores,
workers and replies stubbed: no case copies prompt text.

## Run it

```bash
# Recorded answers: checks the harness and every case. No model, no cost.
go test -tags prompteval ./superagent -run TestPromptEval -v

# A real model, two cases, one sample each: check the setup first.
PROMPT_EVAL_CMD='claude -p --output-format json --model sonnet --tools Read,Glob,Grep --strict-mcp-config --no-session-persistence' \
PROMPT_EVAL_OUT=/tmp/prompt-eval/check PROMPT_EVAL_CASES=answers-from-memory,avoids-a-usage-limited-framework PROMPT_EVAL_SAMPLES=1 \
  go test -tags prompteval ./superagent -run TestPromptEval -v -timeout 30m

# A full run, then the same run on your change, compared with it.
PROMPT_EVAL_CMD='claude -p --output-format json --model sonnet' PROMPT_EVAL_OUT=/tmp/prompt-eval/main \
  go test -tags prompteval ./superagent -run TestPromptEval -timeout 120m
PROMPT_EVAL_CMD='claude -p --output-format json --model sonnet' PROMPT_EVAL_OUT=/tmp/prompt-eval/change \
PROMPT_EVAL_BASELINE=/tmp/prompt-eval/main/results.jsonl \
  go test -tags prompteval ./superagent -run TestPromptEval -timeout 120m
```

| Setting | Default | Meaning |
| --- | --- | --- |
| `PROMPT_EVAL_CMD` | none: recorded answers | The model command. It runs with `sh -c` in the agent's home (as the brain does, so it can read `memory/` and `tickets/`), gets the prompt on standard input and prints the answer. Plain text is the answer. A JSON report from `claude -p --output-format json` gives the answer, the cost and the model ids. `codex exec -s read-only --skip-git-repo-check --ephemeral --color never -` works too, without a cost. The command gets your own `HOME`, where its login lives, though the test package points `HOME` elsewhere. |
| `PROMPT_EVAL_OUT` | required for a live run | Directory for `results.jsonl` (one row per sample: checks, answers, cost, time, models), `summary.md` (for a person) and `prompts/` (every prompt the brain got). |
| `PROMPT_EVAL_CASES` | every case | Comma-separated case ids, globs over ids (`avoids-*`) or areas (`area:placement`). |
| `PROMPT_EVAL_SAMPLES` | 3 live, 1 recorded | Samples per case. |
| `PROMPT_EVAL_BASELINE` | none | An earlier run's `results.jsonl`. The summary shows each case's earlier pass rate and whether it regressed or was fixed, and the test fails on a regression. |

Samples run in parallel; `go test -parallel N` bounds how many at once.

### Reading a run

A case fails when half or more of its samples fail; an errored sample (the
model command failed) is left out of the rate and listed. Model output varies,
so read a run against a baseline on the same model, not against an absolute
score: without a baseline, a live run fails no test and only reports. A
regression is a case that passed in the baseline and fails now. `summary.md`
lists every failed sample with the checks it failed and what the brain
answered; `prompts/` has what it was asked.

The test fails in a recorded run when a case's recorded answers fail their own
checks, or a selfcheck's pass.

## Add a case

1. Find the source: the commit, issue or incident whose behaviour the case
   reproduces or protects. A case reproduces a real bad experience or guards a
   real good one. Mark a scenario written for the eval `"invented": true`, and
   name the commit that introduced the rule it checks.
2. Add it to the area's file. Fields:
   - `id` (lower-case words and hyphens), `kind`: `bad` reproduces a mistake,
     `guard` protects behaviour that works, `control` is ordinary work, which
     catches a fix that overcorrects, `selfcheck` is wrong on purpose.
   - `source`: `commit`, `issue` and/or `incident`, `invented`, and a `note`.
   - `experience`: in a sentence, what goes wrong or must keep going right.
   - `role`: `router` (default) or `chat`.
   - `setup`: `memory` files, `no_roster_workers` (drop the default `local`
     and `remote` roster workers), `auto_workers` (frameworks, launched in a
     git repository), `machines` (`host_id`, `name`, `dir`, `capabilities`,
     `runtimes`, `offline`), `health` (`host_id`, empty for this machine,
     `runtime`, `state` `failing` or `usage_limit`, `reason`, `resets_at`),
     `plan_approval`, `max_concurrency`, `operator_rules`.
   - `events`: `text`, and for the router `thread` (default
     `github:acme/app#1`), `actor` (default `alice`, the only one admitted)
     and `unaddressed`.
   - `worker_reports`: what workers answer, in the order their turns start;
     later turns answer `done`.
   - `turns`: the brain's turns in the order AgentMux asks for them. Each has
     the event `kind` it answers (`""` for a message, `ticket_update`, ...),
     a good `recorded` answer, with `recorded_actions` for its action block
     (`{{ticket:N}}` names the N-th Ticket created), and `expect`. A
     `scripted` turn sets the scene: it answers with its recording even in a
     live run and is not graded. Turns past the last one get an empty answer
     without a model call.
   - `expect`: `actions` (`{"accept": {"min": 1, "max": 1}}`), `reply`
     (`empty` or `nonempty`), `mentions` and `avoid` (words in the reply or a
     post, ignoring case), `no_dependencies`, `workers` (`avoid` and `allow`
     lists of roster ids, over accepts, plan tickets and race attempts),
     `machine_policy` (`fixed` or `flexible`), and `carried` (default true:
     AgentMux parsed the answer and its checks let it through).
3. Grade behaviour, not wording: an action count, a worker id, a person who
   must be named.
4. Run the recorded replay, then the case live on the text before your prompt
   change, where a `bad` case must fail, and after it, where it must pass. If
   you change a case, it must still fail on the text it was written against.
   Prefer fixing the prompt over loosening a case.

Never copy prompt text into a case: `TestPromptEvalCasesAreWellFormed`, which
runs in `make check`, fails a case that contains a sentence of a prompt part or
note. It also fails home directories and email addresses: no user data in
cases, use `/home/user`, `acme/app` and first names.

## What runs where

- `prompteval_lib_test.go`: case format, graders, verdicts, baseline
  comparison, output parsing and summary. Plain logic.
- `prompteval_unit_test.go`: their unit tests and the case checks. These run
  in `make check` and CI.
- `prompteval_test.go`: the eval, behind the `prompteval` build tag. It calls
  a paid model when `PROMPT_EVAL_CMD` is set, so `make check` and CI never
  build it.

## Cost

A sample costs one model call per graded turn; scripted turns and turns past
the case's last are free. A router prompt is about 20 KB of text (the charter,
roster, tickets and memory index), so a call is roughly 6-8k input tokens plus
whatever the model reads with its tools. The full suite is 23 live cases with
24 graded turns, so 72 calls at the default 3 samples. `summary.md` records
what a run cost when the command reports it (`claude -p --output-format
json`); `codex exec` reports none.

Measured on 2026-12-02: 5 cases at 2 samples through codex (10 calls) took
48 seconds of wall time, samples running in parallel; codex reports no cost.
The full suite through codex at 3 samples, 8 at a time (`-parallel 8`), took
8 minutes.

Run only the cases a change touches until they pass, then one full run on the
text before and after the change, on the same model. The recorded replay is
free.

## Limits

- Each call is a fresh session: the real router keeps one conversation per
  thread, so a case that needs earlier turns sets them up with `scripted`
  turns and the `SENT HERE LATELY` and `OPEN TICKETS` context AgentMux shows.
- Workers, machines and health are stubs; nothing runs on another machine.
  A stub worker leaves no files or commits, so once an accept carries
  `done_when` and the ticket update asks for a review, the brain has only
  the report to judge and may fairly send it back. Grade a review only when
  the case's report carries its evidence.
- `worker_reports` go out in the order worker turns start. Tickets that run
  in parallel can start in either order, so give them reports that fit
  either ticket, or grade only the turns before they finish.
- The chat role leaves out the channel engine's system prompt and framing.
- Graders read the answer's actions and words; they do not judge tone or
  whether a reply is well written.
