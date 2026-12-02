# Turn checkpoints: a hidden git ref after every turn

Status: implemented · 2026-12-02 · branch `claude/turn-checkpoints-805bd7`

Code: [checkpoint/](../../checkpoint/), the hook in
[core/turn_checkpoint.go](../../core/turn_checkpoint.go), routes in
[server/checkpoints.go](../../server/checkpoints.go), CLI `amux checkpoints`
([cmd/amux/checkpoints.go](../../cmd/amux/checkpoints.go)). The idea is
borrowed from T3 Code, which snapshots its workspace after each turn as a
hidden ref; the design and code here are AgentMux's own.

The Ticket diff ([superagent/ticket_diff.go](../../superagent/ticket_diff.go))
shows a Ticket's whole change. It cannot say what one turn did, and nothing
could put files back. A checkpoint after every turn gives both.

## 1. Capture

After a turn, `Engine.persistConversationTurn` (the one place every turn path
ends: channel messages, meetings, Console sends, reused-session triggers and
API invocations, so Ticket workers too) calls the `TurnCheckpointer` hook with
the conversation's id and directory. The hook only starts a goroutine and
returns: the final message is already delivered or is delivered without
waiting, a failed snapshot is a log line, and the turn's own state is
untouched. Captures of one conversation coalesce (one running, at most one
more after it), at most two run at once, and each has a two-minute deadline.

A snapshot is the tree `git add -A` would commit, built without touching the
checkout:

1. Copy the checkout's index to a temporary file and point `GIT_INDEX_FILE`
   at it. The copy keeps the original's modification time, because git only
   trusts a cached stat for files older than the index; a copy stamped "now"
   could hide an edit made a moment before.
2. `git add --update` (tracked changes and deletions), then add the untracked
   files `ls-files --others --exclude-standard` lists, by literal pathspec.
3. `write-tree`, then `commit-tree` with HEAD (if any) as the parent and
   AgentMux as author, and `update-ref` with an empty old value so two writers
   never replace each other's checkpoint.

Every call runs with hooks, fsmonitor, auto-gc and signing off. The branch,
the real index, the stash and `git status` read the same afterwards (tested).
Objects go to the repository's object store; the refs keep them alive.

Left out of a snapshot, and named in it:

- untracked files over 10 MB, and untracked files past the first 5,000;
- nested git repositories (an untracked directory with its own `.git`).

Ignored files are never taken. AgentMux's own untracked `.agentmux/`
(workspace.json) is never taken or restored, so a restore cannot remove the
file that says a workspace is a worktree.

Nothing is written when the tree equals the conversation's latest checkpoint,
and nothing at all when the directory is not a git checkout.

## 2. The refs are the store

`refs/agentmux/checkpoints/<conversation>/<n>`, numbered from 1 per
conversation (an id that is not a safe ref name becomes `h-<digest>`). Refs
outside `refs/worktree/` live in the repository's shared git directory, so
every linked worktree sees them and they outlive a removed worktree. They are
not branches or tags: `git branch`, `git status` and a branch push ignore
them. `git log --all` and graph views that show every ref do list them.

The commit message carries the metadata as trailers: kind (`turn` or
`before-restore`), conversation, the checkout's physical path, the checkpoint
a restore undid, the files left out, and a store id (§5). No table or
migration; the one database row is the store id in the existing settings.

## 3. Reading

`GET /api/v1/checkpoints` lists a conversation's checkpoints;
`GET /api/v1/checkpoints/diff?number=n` is what checkpoint n changed against
checkpoint n-1. The first one is measured against the commit checked out when
it was taken, since no snapshot exists from before the first turn (no
turn-start hook). Both take `conversation_id`, or `ticket_id` for a Ticket's
worker (its conversation is the `api-agent:<agent>` one with the Ticket's
conversation id). CLI: `amux checkpoints list|diff`.

Nothing is cut silently. Every changed file is listed with its counts; a file
over 1 MB, or a submodule, is listed with `omitted` saying why its patch is
missing; the patch stops at 2 MB with `truncated` saying so; files the
snapshot left out are listed in `not_captured`.

## 4. Restore

`POST /api/v1/checkpoints/restore` / `amux checkpoints restore`. Refused
unless all of these hold, each before anything is touched:

- `files_only` is true. AgentMux cannot rewind the framework's own record of
  the conversation (T3 refuses a revert when the provider cannot roll back).
  Here the caller acknowledges that only files come back, and the result's
  `notice` says it again.
- The conversation is in worktree mode: its directory's
  `.agentmux/workspace.json` says `workspace_mode: worktree`. A shared
  directory may hold other people's work.
- No turn of it is running (`Engine.ConversationTurnRunning`: a channel
  session in use, or an API invocation in flight), checked again after taking
  the repository's lock.
- No other open conversation has the same directory (after `/new`, the new
  conversation reuses the worktree).
- The checkpoint was taken in this checkout.
- Nothing ignored or left out of the snapshot would be overwritten.

Then the files as they are become a `before-restore` checkpoint (or the
latest one, if nothing changed), which is the undo: restoring it puts the
files back. The working tree is moved from that snapshot to the target:
files only in the snapshot are removed (and directories left empty), the
rest are written from the target tree through a temporary index with
`checkout-index`. HEAD, the branch and the real index stay, so `git status`
shows the restored files as changes against whatever the agent committed.
Submodules are left as they are.

## 5. Pruning

At capture, a conversation keeps its newest 50 checkpoints. A sweep (a minute
after start, then every six hours) visits every repository known to hold
checkpoints and removes:

- checkpoints whose checkout is gone or is no longer a checkout of that
  repository (a removed worktree);
- checkpoints of a conversation the database no longer has, or that ended
  more than seven days ago, but only those carrying this database's store id,
  so a test run on a scratch database never prunes the daemon's;
- anything past the cap.

A removed worktree takes the only path to its repository with it, so the
repositories are also listed in a small file beside the user config
(`agentmux/checkpoints/repositories.json`). Losing it only means stale refs
stay until another conversation leads the sweep to that repository. The
sweep lives in this package; worktree creation and removal are not changed.

## 6. Not done

- No Console UI.
- No checkpoint before a conversation's first turn.
- A remote Ticket worker's checkpoints are on its own machine; this
  machine's routes say so rather than reach them.
- Capture is on for every conversation in a git checkout; there is no switch
  to turn it off.
