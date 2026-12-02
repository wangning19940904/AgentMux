# Worktree setup, teardown and cleanup (`agentmux.json`)

With `workspace_mode = "worktree"`, AgentMux gives each conversation its own git
worktree beside the repository, `<repo>.agentmux-worktrees/<slug>` on branch
`agentmux/<slug>`, and each Ticket a worktree in its own folder. A fresh
worktree is a bare checkout: no installed dependencies, no local `.env`. A
repository can fix that by committing an `agentmux.json` at its root.

## The file

```json
{
  "setup": ["npm ci", "cp .env.example .env"],
  "teardown": "docker compose down",
  "timeout": "10m"
}
```

| Key | Meaning |
| --- | --- |
| `setup` | One command or a list of up to 10, run in order once after a conversation's or a Ticket's worktree is created (including when a removed worktree is brought back, since its ignored files went with it). |
| `teardown` | One command or a list, run before AgentMux removes a worktree (the Ticket sweep and the conversation sweep below). |
| `timeout` | How long each command may run, from `1s` to `30m`. Default `10m`. |

Any other key is an error, and so is a command the rules below cannot read;
nothing runs from a file with an error, and the setup record says why.

The name `agentmux.json` is the project's own, checked-in file. Do not confuse it
with `.agentmux/workspace.json`, which AgentMux generates inside each work
directory.

### How a command runs

- **No shell.** A command is split into words on spaces and tabs.
  `'single quotes'` keep everything inside them; `"double quotes"` keep
  everything except `\"` and `\\`; a backslash outside quotes keeps the next
  character. Nothing is expanded: an unquoted `| & ; < > ( ) $ `` ` `` * ? [ ] { }`,
  a word starting with `~` or `#`, a line break, or a leading `NAME=value` is
  refused rather than passed on as text. To use a shell, say so:
  `sh -c 'npm ci && npm run build'`. The shell is then part of the text an
  administrator approves.
- A bare program name is looked up on the daemon's `PATH`; a name with a slash
  (`./scripts/setup.sh`) is relative to the worktree.
- The working directory is the top of the new worktree. The command inherits
  the daemon's environment plus `AGENTMUX_PROJECT_COMMAND` (`setup` or
  `teardown`), `AGENTMUX_WORKTREE`, `AGENTMUX_WORKTREE_BRANCH` and
  `AGENTMUX_REPOSITORY` (the base checkout).
- Each command has the file's `timeout`. When it runs out, the command and every
  process it started are stopped.
- The first command that fails or runs out of time stops the rest.
- The conversation's first turn in the new worktree waits for setup before
  the agent is given the message. In a channel, setup runs in the background
  so the channel's other conversations are not held up meanwhile; the agent's
  session may already be starting in the worktree while setup runs, but it
  receives nothing until setup is done. A later message to the same
  conversation waits for the same setup; none runs twice. If the waiting turn
  is cancelled, setup still runs to its own timeout. A setup that is not
  approved, fails or times out never fails the turn: the turn goes on in the
  worktree as it is.

### Where the file is read from

From the **base checkout** — the repository directory the agent is configured
with — at the moment the worktree is created (or removed, for teardown). It is
never read from the worktree, which the agent can edit. An uncommitted edit to
`agentmux.json` in the base checkout therefore takes effect for the next
worktree; a change an agent makes inside its worktree does not.

## Approving commands

The file comes from the repository, but its commands run as the operating-system
user of the AgentMux daemon. So **a command runs only after an administrator
approved its exact text for that repository.** An approval is stored as the
SHA-256 of the command text, keyed by the repository (its shared git
directory, the same for the checkout and all its worktrees). Changing a single
character of the command needs a new approval. A command that is not approved
is skipped, never run, and the setup record and the daemon's log say so,
with the command to approve it.

Approvals are recorded only by an administrator, through the CLI or the
administrator API. No path an agent reaches (MCP tools, chat commands, the
super agent's actions) can write one; a guard test in `internal/archguard`
fails the build if one tries.

```bash
# What the file asks for, and what is approved
amux worktrees approvals ~/src/app

# Review and approve every command of the file that is not approved yet
amux worktrees approve ~/src/app

# Approve one exact text, or revoke one
amux worktrees approve ~/src/app --command 'npm ci' --yes
amux worktrees revoke ~/src/app --command 'npm ci'
```

The API (beta, administrators only) is `GET /api/v1/worktree-commands[?repository=<path>]`,
`POST /api/v1/worktree-commands/approve` with `{"repository": "<path>", "commands": ["..."]}`,
and `DELETE /api/v1/worktree-commands?repository=<path>&sha256=<digest>`; see
`contract/openapi.yaml`.

**What an approval covers.** It covers the command text, not what the command
reads. `./scripts/setup.sh` or `npm ci` runs whatever the script or
`package.json` says in the commit the worktree checks out, which an agent's
branch may have changed. Approve a command only when you trust the repository's
content behind it, as you would before running it yourself.

## What happened

Each setup writes a record to `.agentmux/setup.json` in the worktree: the
status (`ok`, `not_approved`, `failed`, `timed_out`, `invalid_file`), every
command with its exit code, duration and the last 64 KiB of its output. A
teardown's record goes into the restore note left where the worktree was
removed.

```bash
amux worktrees log ~/src/app.agentmux-worktrees/chat-123-0a1b2c3d4e
```

or `GET /api/v1/worktree-commands/runs?worktree=<path>`.

## Cleaning up conversation worktrees

Ticket worktrees are already removed an hour after the Ticket has been quiet
for 7 days (1 day for a stopped Ticket). Conversation worktrees are kept
forever unless you turn on their sweep in `config.toml`:

```toml
[worktrees]
conversation_quiet_days = 14   # 0, the default, keeps them
```

The daemon then looks hourly and removes a conversation's worktree when:

- every conversation that used it has been quiet for that many days (its last
  activity, and the last time a turn prepared the worktree);
- nothing in it would be lost: it is on a branch and holds no change or file
  that is not committed, apart from the files AgentMux itself wrote; files git
  ignores, such as `node_modules`, go with it;
- it belongs to a channel running in this AgentMux, no turn of it is running,
  and no persistent terminal session is attached to it. An idle session is
  closed first; the next turn resumes it.

The branch stays. A note `<worktree>.removed.json` records it, and the
conversation's next turn checks the same branch out at the same path again
(and runs setup again). At most 10 worktrees go per sweep. The approved
`teardown` runs first.

Preview it without changing anything:

```bash
amux worktrees sweep --dry-run                 # uses conversation_quiet_days, or 14 when it is off
amux worktrees sweep --dry-run --quiet-days 7 --json
```

It lists every conversation worktree with `remove` or `keep` and the reason.
The preview reads the database and the disk; it cannot see a turn running in
the daemon right now, which the daemon also keeps.
