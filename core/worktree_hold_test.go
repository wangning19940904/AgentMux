package core

import (
	"context"
	"io"
	"log/slog"
	"testing"
)

type closingSession struct {
	fakeSession
	closed bool
}

func (s *closingSession) Close(context.Context) error { s.closed = true; return nil }

type detachingSession struct{ closingSession }

func (s *detachingSession) Detach(context.Context) error { return nil }

func holdEngine(sessions map[string]*channelSessionBinding) (*Engine, *channelRuntime) {
	engine := NewEngine(slog.New(slog.NewTextHandler(io.Discard, nil)), NewHookRunner(nil, nil))
	generation := &channelAgentGeneration{}
	for key, binding := range sessions {
		binding.cacheKey, binding.generation = key, generation
		generation.sessions++
	}
	rt := &channelRuntime{
		owner: engine, channel: Channel{ID: "feishu"}, sessions: sessions,
		controlTasks: map[string]*channelControlState{}, directTurns: map[string]*directChannelTurn{},
	}
	engine.channels = map[string]*channelRuntime{"feishu": rt}
	return engine, rt
}

func TestHoldIdleConversationsClosesIdleSessionsAndRemoves(t *testing.T) {
	idle := &closingSession{}
	engine, rt := holdEngine(map[string]*channelSessionBinding{
		"conv-a": {session: idle, done: make(chan struct{})},
		"conv-b": {session: &closingSession{}, done: make(chan struct{})},
	})
	removed := false
	kept, err := engine.HoldIdleConversations(context.Background(), "channel:feishu", []string{"conv-a"}, func(context.Context) error {
		removed = true
		if !rt.mu.TryLock() {
			return nil // held, as it should be
		}
		rt.mu.Unlock()
		t.Error("remove ran without the channel's session lock")
		return nil
	})
	if err != nil || kept != "" || !removed {
		t.Fatalf("kept = %q, err = %v, removed = %v", kept, err, removed)
	}
	if !idle.closed {
		t.Fatal("the idle session in the worktree was not closed")
	}
	if _, ok := rt.sessions["conv-a"]; ok {
		t.Fatal("the closed session is still cached")
	}
	if _, ok := rt.sessions["conv-b"]; !ok {
		t.Fatal("another conversation's session was closed")
	}
}

func TestHoldIdleConversationsKeepsBusyAndPersistentSessions(t *testing.T) {
	for name, binding := range map[string]*channelSessionBinding{
		"running":    {session: &closingSession{}, active: 1},
		"persistent": {session: &detachingSession{}},
	} {
		t.Run(name, func(t *testing.T) {
			engine, _ := holdEngine(map[string]*channelSessionBinding{"conv": binding})
			kept, err := engine.HoldIdleConversations(context.Background(), "channel:feishu", []string{"conv"}, func(context.Context) error {
				t.Fatal("removed a worktree in use")
				return nil
			})
			if err != nil || kept == "" {
				t.Fatalf("kept = %q, err = %v", kept, err)
			}
		})
	}
	engine, _ := holdEngine(map[string]*channelSessionBinding{})
	kept, _ := engine.HoldIdleConversations(context.Background(), "api-agent:a", []string{"conv"}, func(context.Context) error {
		t.Fatal("removed a worktree of no running channel")
		return nil
	})
	if kept == "" {
		t.Fatal("a conversation of no channel here is not swept")
	}
}
