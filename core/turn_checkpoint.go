package core

import "sync"

// TurnCheckpointer records a conversation's working tree once a turn is over
// (checkpoint/, docs/architecture/turn-checkpoints.md). It is follow-up work:
// TurnCompleted must return at once and take the snapshot in the background,
// so it never delays the final message, never fails the turn and never keeps
// a finished turn looking busy.
type TurnCheckpointer interface {
	TurnCompleted(conversationID, workDir string)
}

// turnCheckpoints is the Engine's checkpoint hook and the conversations whose
// API invocations are running. Channel turns are read from their session
// bindings instead.
type turnCheckpoints struct {
	mu      sync.Mutex
	hook    TurnCheckpointer
	running map[string]int
}

// SetTurnCheckpointer attaches the hook called after every completed turn.
func (e *Engine) SetTurnCheckpointer(hook TurnCheckpointer) {
	e.checkpoints.mu.Lock()
	e.checkpoints.hook = hook
	e.checkpoints.mu.Unlock()
}

// turnCompleted hands a finished turn's conversation to the checkpoint hook.
func (e *Engine) turnCompleted(conv *Conversation) {
	if conv == nil || conv.ID == "" || conv.WorkDir == "" {
		return
	}
	e.checkpoints.mu.Lock()
	hook := e.checkpoints.hook
	e.checkpoints.mu.Unlock()
	if hook != nil {
		hook.TurnCompleted(conv.ID, conv.WorkDir)
	}
}

// holdConversation marks an API invocation's conversation as running until
// the returned function is called.
func (e *Engine) holdConversation(conv *Conversation) func() {
	if conv == nil || conv.ID == "" {
		return func() {}
	}
	e.checkpoints.mu.Lock()
	if e.checkpoints.running == nil {
		e.checkpoints.running = map[string]int{}
	}
	e.checkpoints.running[conv.ID]++
	e.checkpoints.mu.Unlock()
	return func() {
		e.checkpoints.mu.Lock()
		if e.checkpoints.running[conv.ID]--; e.checkpoints.running[conv.ID] <= 0 {
			delete(e.checkpoints.running, conv.ID)
		}
		e.checkpoints.mu.Unlock()
	}
}

// ConversationTurnRunning reports whether this process is running a turn of
// the conversation: a channel session in use, or an API invocation (a Ticket
// worker's included).
func (e *Engine) ConversationTurnRunning(conversationID string) bool {
	if conversationID == "" {
		return false
	}
	e.checkpoints.mu.Lock()
	running := e.checkpoints.running[conversationID] > 0
	e.checkpoints.mu.Unlock()
	if running {
		return true
	}
	e.mu.RLock()
	runtimes := make([]*channelRuntime, 0, len(e.channels))
	for _, rt := range e.channels {
		runtimes = append(runtimes, rt)
	}
	e.mu.RUnlock()
	for _, rt := range runtimes {
		rt.mu.Lock()
		busy := false
		if binding := rt.sessions[conversationID]; binding != nil && binding.active > 0 {
			busy = true
		}
		for binding := range rt.retiredSessions {
			if binding != nil && binding.cacheKey == conversationID && binding.active > 0 {
				busy = true
			}
		}
		rt.mu.Unlock()
		if busy {
			return true
		}
	}
	return false
}
