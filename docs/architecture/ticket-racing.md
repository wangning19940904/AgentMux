# Ticket racing: several attempts at one piece of work, the brain keeps the best

Status: implemented · 2026-12-01 · branch `claude/ticket-racing-dc2f33`

[contract/SUPER_AGENTS.md](../../contract/SUPER_AGENTS.md#races) describes races as
built. This note says why they are shaped the way they are.

Some work is cheap to check and hard to get right the first time: a bug with a
failing test, a refactor with a clear test suite, a choice between two designs
that nobody can settle on paper. For that work, two or three workers trying at
once, each in its own worktree and perhaps each with a different approach, and
then keeping the best result, is worth more than one worker and two rework
rounds. Orca calls this "racing" but leaves the comparing to a person. Here
the brain asks for it, the host runs and guards it, and the brain judges it
from evidence.

## 1. What stays out

- Helpers ([superagent/dispatch.go](../../superagent/dispatch.go)) are a worker's own
  sub-tasks and are not used. Each attempt is an ordinary Ticket.
- Merging the attempts' changes. One attempt wins; the others are closed.
- Races the worker starts. Only the brain opens one.
- New tables. Race state lives on the attempts' Tickets, which are stored as
  JSON, so no migration is needed.

## 2. A new `race` action, not a wider `accept`

```
<agentmux-action>
{"action":"race","ref":"r","title":"Fix the rounding bug","instructions":"…",
 "done_when":["go test ./pricing/... passes","TestRoundHalfEven passes"],"expect_minutes":30,
 "attempts":[{"worker_id":"auto:codex","approach":"Fix it in Round(), keep the API."},
             {"worker_id":"auto:claudecode","approach":"Switch pricing to decimal."}]}
</agentmux-action>
```

An `accept` makes one Ticket, and everything that reads one assumes so: `ref`
names one Ticket, a plan item is one Ticket, `depends_on` waits for one
Ticket. A race makes N Tickets that must be checked together (all can be
isolated, none breaks a guardrail) before any is created, and it carries
rules an accept does not have (criteria are required, attempts must differ).
Widening `accept` would put a branch in every reader of it and leave the
"one request, one Ticket" assumption wrong in places nobody looks. A new
action keeps `accept` exactly as it is; internally a race still makes each
attempt through the same `accept` path, so workers, placement, folders and
inputs behave the same.

The judgement is a second new action, `pick`, rather than `review` with a race
id, because it has a different subject (a race, not a Ticket) and different
outcomes (one winner, N−1 losers with reasons).

## 3. The race record

Each attempt Ticket gets `race`:

| Field | Meaning |
| --- | --- |
| `id` | `rce_<uuid>`, shared by the attempts |
| `title` | The race's title; attempts are titled "<title> (attempt i of N)" until one wins |
| `attempt`, `of` | This attempt's place, from 1 |
| `approach` | This attempt's approach note, if any |
| `base_commit` | The commit every local attempt's worktree starts from |
| `deadline` | When the race may be judged with the attempts that are ready |
| `state` | `racing`, `judging`, `needs_user` or `decided`, the same on every attempt |
| `judged_because` | `all_finished` or `deadline` |
| `winner`, `decided_at` | Once picked |
| `outcome`, `reason` | `won` or `lost` for this attempt, and why |
| `comparison` | The comparison reviewer's findings, when one ran |
| `archive` | Where a losing attempt's unpushed commits and uncommitted changes were saved |

The shared fields are copied to every attempt and changed together under one
lock, so `ticket.json` of any attempt, and the Console's Ticket list, show the
whole race without another record. The Tickets stay the source of truth.

## 4. Lifecycle

1. **Open.** Preflight checks every attempt as an accept, plus the race's own
   guardrails (§6). On apply the host launches the attempts' workers, pins the
   base commit (the base Ticket's last commit, or else the HEAD of the
   repository the local attempts' worktrees are cut from, which must be the
   same for all of them) and creates the N Tickets with `race` set. Each
   worker's first input adds a short race brief: its attempt number, its
   approach, and that it must commit on its branch and neither push nor open a
   pull request, since only the winner's branch is used.
2. **Racing.** An attempt that finishes a turn does not wake the brain and
   gets no independent review. AgentMux checks the race: when every attempt is
   ready, failed or stopped, it is judged. A stop of an attempt is checked the
   same way.
3. **Deadline.** `deadline` is the race's start plus twice `expect_minutes`
   (30 when not given). A pass about every 30 seconds judges a racing race
   whose deadline has passed and that has at least one ready attempt. Attempts
   still running keep running.
4. **Judging.** One ticket update goes to the brain, on the race's thread,
   with a dedupe key per race, so a daemon that restarts mid-way stores no
   second one. It carries, per attempt: its state, worker, approach, folder and
   `work/`, its change against the base commit as a diffstat, its report, and
   any check commands its criteria name (text in backticks). When the agent
   has a `review_runtime`, a fresh read-only reviewer first sees every local
   candidate's diff side by side with the criteria, runs the check commands in
   each candidate's copy, and ranks them; its findings go into the update and
   onto the race. Otherwise the brain compares from the files.
5. **Pick.** The brain answers with one `pick`:
   - `accepted` with `ticket_id`: that attempt wins. Its checks must all be met,
     as for a review.
   - `rework` with `ticket_id`: none passes, but that attempt is closest. It
     wins and goes back to its worker with the gaps through the existing rework
     path (and its two-round cap).
   - `needs_user` with `note`: none passes and a person decides. Nothing is
     closed; the race waits in `needs_user` and a later `pick` decides it.
   `why` gives, for each other ready attempt, why it lost; the host refuses a
   pick without one, so a person can always read it.
6. **Close.** The winner's title becomes the race's title and it carries on as
   an ordinary Ticket: a later finish is reviewed as usual. Queued Tickets that
   named the race id in `depends_on` or `base_ticket` are pointed at the
   winner, and told so. Losers are stopped (if they still run) with
   "lost race rce_…: <why>", and once their turn has ended their `work/` goes
   through `workspace.RemoveTicketFolder`: commits on no remote go into a
   bundle and uncommitted changes into a patch, in an archive beside the ticket
   folders, before the worktree is removed through its repository, whose branch
   stays.

An attempt that finishes after the race was put to the brain (a straggler
after the deadline, or one the brain asked a question with `attach`) sends a
short update of its own saying so; it does not judge the race again.

## 5. Remote attempts

An attempt on another machine works in a worktree there, which this machine
cannot snapshot or diff, and its base is that machine's checkout: `BaseRef` is
not passed over the wire. Its isolation is known only when its worker is
launched, so a remote directory that is not a git repository refuses the race
when it starts, before any Ticket is created.

Judging then is uneven, and says so. The remote attempt is listed with its
machine, its report and its criteria evidence, and marked "no diff: its files
are on <machine>". The comparison reviewer sees only the local candidates and
is told that another attempt exists that it cannot see. The brain may `attach`
to the remote attempt to ask for its diff or test output before it picks. A
remote loser is stopped but its worktree stays on its machine, as for any
stopped remote Ticket today.

## 6. Guardrails the host enforces

| Rule | Why |
| --- | --- |
| 2 to 4 attempts | One is an accept; more than four rarely pays for itself |
| `done_when` required | Without criteria there is nothing to judge by |
| No two attempts with the same worker and the same approach | Identical attempts waste a slot |
| Attempts ≤ the agent's `max_concurrency` | Otherwise the "parallel" attempts queue behind each other and the deadline means nothing |
| Every attempt isolated in its own worktree or folder | A shared directory would have attempts edit each other's files; the workspace claims would serialise them anyway |
| No race inside a race | `base_ticket` and `depends_on` cannot name an attempt of an undecided race, nor a losing attempt: name the race id, which becomes its winner |
| `machine_policy` flexible is refused | Moving attempts would collapse the different frameworks the brain chose |
| Tier: the highest attempt tier, one step up | A race costs N times one attempt; it is approved as such |
| Plans count N | A race in a plan counts each attempt toward the plan's 8 Tickets |
| `review` of an undecided attempt is refused | The race is judged with `pick` |

Plan approval: when work at the race's tier needs a plan, the race is
refused like an accept and the brain proposes it as a plan item with
`attempts`; approving the plan opens the race.

## 7. Decisions to revisit

- **Check commands run in the reviewer, not the host.** The host does not run
  shell commands taken from criteria the brain wrote from untrusted text. With
  a review framework the read-only reviewer runs them; without one the brain
  does. A host-run, allow-listed check (`go test`, `npm test`) would make the
  evidence independent of any model.
- **Deadline = start + 2 × `expect_minutes`.** It counts from when the race
  opened, not from when each attempt started; the concurrency rule keeps them
  close.
- **Losers' worktrees go at once**, archived, instead of after the 24 hours a
  stopped Ticket's worktree normally waits. Their branches stay in the
  repository.
- **Tier bump of one step** is a rule of thumb; a sum of per-attempt costs
  would need cost numbers the tiers do not have.
