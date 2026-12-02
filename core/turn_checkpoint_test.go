package core

import (
	"context"
	"testing"
)

type recordingCheckpointer struct{ calls [][2]string }

func (r *recordingCheckpointer) TurnCompleted(conversationID, workDir string) {
	r.calls = append(r.calls, [2]string{conversationID, workDir})
}

func TestPersistConversationTurnHandsTurnToCheckpointer(t *testing.T) {
	e := NewEngine(nil, nil)
	hook := &recordingCheckpointer{}
	// Without a hook or a store nothing happens.
	e.persistConversationTurn(context.Background(), &Conversation{ID: "c1", WorkDir: "/w"}, nil)
	e.SetTurnCheckpointer(hook)
	e.persistConversationTurn(context.Background(), &Conversation{ID: "c1", WorkDir: "/w"}, nil)
	e.persistConversationTurn(context.Background(), &Conversation{ID: "c2"}, nil) // no directory
	e.persistConversationTurn(context.Background(), nil, nil)
	if len(hook.calls) != 1 || hook.calls[0] != [2]string{"c1", "/w"} {
		t.Fatalf("calls = %v", hook.calls)
	}
}

func TestConversationTurnRunning(t *testing.T) {
	e := NewEngine(nil, nil)
	if e.ConversationTurnRunning("c1") {
		t.Fatal("idle conversation reported running")
	}
	release := e.holdConversation(&Conversation{ID: "c1"})
	again := e.holdConversation(&Conversation{ID: "c1"})
	if !e.ConversationTurnRunning("c1") || e.ConversationTurnRunning("c2") {
		t.Fatal("running invocation not reported")
	}
	release()
	if !e.ConversationTurnRunning("c1") {
		t.Fatal("second invocation released early")
	}
	again()
	if e.ConversationTurnRunning("c1") {
		t.Fatal("released conversation still running")
	}

	rt := &channelRuntime{sessions: map[string]*channelSessionBinding{"c3": {cacheKey: "c3", active: 1}}}
	e.channels["ch"] = rt
	if !e.ConversationTurnRunning("c3") {
		t.Fatal("channel session in use not reported")
	}
	rt.sessions["c3"].active = 0
	if e.ConversationTurnRunning("c3") {
		t.Fatal("idle channel session reported running")
	}
}

type memoryConversations struct {
	conversationSessionRecorder
	conv Conversation
}

func (m *memoryConversations) GetOrCreateConversation(_ context.Context, seed Conversation) (*Conversation, bool, error) {
	conv := m.conv
	conv.WorkDir = seed.WorkDir
	return &conv, false, nil
}

type runningProbeAgent struct {
	engine  *Engine
	running bool
}

func (a *runningProbeAgent) Name() string { return "running-probe" }
func (a *runningProbeAgent) StartSession(context.Context, string) (AgentSession, error) {
	return &runningProbeSession{agent: a}, nil
}
func (a *runningProbeAgent) ListSessions(context.Context) ([]string, error) { return nil, nil }
func (a *runningProbeAgent) Stop(context.Context) error                     { return nil }

type runningProbeSession struct{ agent *runningProbeAgent }

func (s *runningProbeSession) ID() string { return "probe" }
func (s *runningProbeSession) Send(context.Context, string) (<-chan *Event, error) {
	s.agent.running = s.agent.engine.ConversationTurnRunning("conv-e2e")
	events := make(chan *Event, 1)
	events <- &Event{Type: EventFinal, Text: "done", Final: true}
	close(events)
	return events, nil
}
func (s *runningProbeSession) RespondPermission(context.Context, bool) error { return nil }
func (s *runningProbeSession) Close(context.Context) error                   { return nil }

func TestInvokedTurnIsRunningThenCheckpointed(t *testing.T) {
	const runtimeID = "turn-checkpoint-test"
	engine := NewEngine(nil, NewHookRunner(nil, nil))
	agent := &runningProbeAgent{engine: engine}
	RegisterAgent(runtimeID, func(map[string]any) (Agent, error) { return agent, nil })
	dir := t.TempDir()
	engine.SetConversationStore(&memoryConversations{conv: Conversation{ID: "conv-e2e"}})
	hook := &recordingCheckpointer{}
	engine.SetTurnCheckpointer(hook)
	store := &fakeStore{agents: map[string]AgentInstance{
		"agent-1": {ID: "agent-1", Name: "Managed", RuntimeID: runtimeID, WorkDir: dir, Enabled: true},
	}}
	if _, err := NewConnectService(nil, engine, store).Invoke(context.Background(), InvocationRequest{AgentID: "agent-1", Input: "go"}); err != nil {
		t.Fatal(err)
	}
	if !agent.running {
		t.Fatal("the conversation was not reported running during its turn")
	}
	if engine.ConversationTurnRunning("conv-e2e") {
		t.Fatal("the conversation is still reported running after its turn")
	}
	if len(hook.calls) != 1 || hook.calls[0][0] != "conv-e2e" || hook.calls[0][1] != dir {
		t.Fatalf("checkpoint calls = %v, want conv-e2e in %s", hook.calls, dir)
	}
}
