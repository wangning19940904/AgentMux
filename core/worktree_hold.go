package core

import (
	"context"
	"slices"
)

// HoldIdleConversations runs remove for the worktree of a channel's
// conversations while none of their turns can start or run in this process,
// and returns why it did not instead. The conversation worktree sweep
// (workspace.ConversationWorktreeSweep) removes a worktree through it.
//
// A turn running in one of them keeps the worktree, and so does a persistent
// terminal session, whose process stays in the directory after it detaches.
// Any other idle session is closed first, as a daemon restart would close it;
// the conversation's next turn resumes its native session in the worktree,
// which InitializeWorkspace brings back. remove runs under the channel's
// session lock, which every turn of the channel takes to prepare its work
// directory, so no turn starts in the worktree while it goes.
func (e *Engine) HoldIdleConversations(ctx context.Context, scope string, conversationIDs []string, remove func(context.Context) error) (string, error) {
	var rt *channelRuntime
	e.mu.RLock()
	for _, candidate := range e.channels {
		if candidate != nil && candidate.scope() == scope {
			rt = candidate
			break
		}
	}
	e.mu.RUnlock()
	if rt == nil {
		return "only conversations of a channel running here are swept; this one is " + scope, nil
	}

	rt.mu.Lock()
	kept, idle := rt.conversationBindingsLocked(conversationIDs)
	rt.mu.Unlock()
	if kept != "" {
		return kept, nil
	}
	for _, id := range idle {
		rt.dropSession(ctx, id)
	}

	rt.mu.Lock()
	defer rt.mu.Unlock()
	if kept, idle := rt.conversationBindingsLocked(conversationIDs); kept != "" || len(idle) > 0 {
		if kept == "" {
			kept = "a turn started in it meanwhile"
		}
		return kept, nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "", remove(ctx)
}

// conversationBindingsLocked returns why the conversations' worktree must
// stay, or the cache keys of their idle sessions that may be closed. The
// caller holds rt.mu.
func (rt *channelRuntime) conversationBindingsLocked(conversationIDs []string) (kept string, idle []string) {
	for binding := range rt.retiredSessions {
		if binding != nil && !binding.closed && binding.active > 0 && slices.Contains(conversationIDs, binding.cacheKey) {
			return "a turn is still finishing in it", nil
		}
	}
	for _, id := range conversationIDs {
		binding, ok := rt.sessions[id]
		if !ok || binding == nil || binding.closed {
			continue
		}
		if binding.active > 0 {
			return "a turn is running in it", nil
		}
		if _, persistent := binding.session.(DetachableAgentSession); persistent {
			return "a persistent terminal session is attached to it", nil
		}
		idle = append(idle, id)
	}
	return "", idle
}
