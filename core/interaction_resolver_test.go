package core

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"
)

// resolverOnlySession answers native interactions but cannot steer or
// interrupt a running turn (an ACP agent, for example).
type resolverOnlySession struct {
	responses map[string]AgentInteractionResponse
	responded []bool
}

func (s *resolverOnlySession) ID() string { return "resolver-only" }
func (s *resolverOnlySession) Send(context.Context, string) (<-chan *Event, error) {
	return nil, nil
}
func (s *resolverOnlySession) RespondPermission(_ context.Context, allow bool) error {
	s.responded = append(s.responded, allow)
	return nil
}
func (s *resolverOnlySession) Close(context.Context) error { return nil }
func (s *resolverOnlySession) ResolveInteraction(_ context.Context, id string, response AgentInteractionResponse) error {
	if s.responses == nil {
		s.responses = map[string]AgentInteractionResponse{}
	}
	s.responses[id] = response
	return nil
}

var _ InteractionResolver = (*resolverOnlySession)(nil)

// interactionControlStore serves one pending interaction and records whether
// it was claimed.
type interactionControlStore struct {
	deliveryControlStore
	record  ChannelInteraction
	claimed ChannelInteractionStatus
}

func (s *interactionControlStore) GetChannelInteraction(_ context.Context, id string) (*ChannelInteraction, error) {
	if id != s.record.ID {
		return nil, nil
	}
	record := s.record
	return &record, nil
}

func (s *interactionControlStore) ResolveChannelInteraction(_ context.Context, id, nonce, _ string, status ChannelInteractionStatus) (bool, error) {
	if id != s.record.ID || nonce != s.record.Nonce || s.claimed != "" {
		return false, nil
	}
	s.claimed = status
	return true, nil
}

func TestInteractiveAgentSessionIsAnInteractionResolver(t *testing.T) {
	var session AgentSession = &guardInteractiveSession{}
	if _, ok := session.(InteractionResolver); !ok {
		t.Fatal("an InteractiveAgentSession must also be an InteractionResolver")
	}
	var resolverOnly AgentSession = &resolverOnlySession{}
	if _, ok := resolverOnly.(InteractiveAgentSession); ok {
		t.Fatal("a resolver without Steer must not count as steerable")
	}
}

// A channel card answers an interaction of a session that cannot steer.
func TestChannelCardResolvesInteractionWithoutSteering(t *testing.T) {
	session := &resolverOnlySession{}
	store := &interactionControlStore{record: ChannelInteraction{
		ID: "interaction-1", TaskID: "task-1", ChannelID: "channel-1", ConversationKey: "chat:one",
		ControllerID: "user-1", Nonce: "nonce-1", Status: ChannelInteractionPending,
		Request:   AgentInteraction{ID: "interaction-1", Kind: AgentInteractionCommandApproval, Command: "make"},
		CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(time.Minute).UTC(),
	}}
	engine := NewEngine(slog.New(slog.NewTextHandler(io.Discard, nil)), NewHookRunner(nil, nil))
	engine.channelControl = store
	rt := &channelRuntime{
		owner: engine, channel: Channel{ID: "channel-1"}, platform: newFakePlatform("fake"),
		controlTasks: map[string]*channelControlState{},
	}
	rt.controlStateLocked("chat:one").active = &runtimeChannelTask{
		task:    ChannelTask{ID: "task-1", ChannelID: "channel-1", ConversationKey: "chat:one", Status: ChannelTaskWaitingInput},
		session: session,
	}
	msg := &Message{ChannelID: "channel-1", ConversationKey: "chat:one", UserID: "user-1"}
	err := engine.resolveRemoteInteraction(context.Background(), rt, msg, AgentInteractionAction{
		InteractionID: "interaction-1", TaskID: "task-1", Nonce: "nonce-1", Decision: "accept",
	}, true)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got := session.responses["interaction-1"]; got.Decision != "accept" {
		t.Fatalf("session received %+v", session.responses)
	}
	if store.claimed != ChannelInteractionResolved {
		t.Fatalf("interaction status = %q", store.claimed)
	}
}

// Guards and the decline fallback use ResolveInteraction, with the
// interaction id, whenever the session has it, steerable or not.
func TestGuardAndDeclineUseInteractionResolver(t *testing.T) {
	engine := NewEngine(nil, NewHookRunner(nil, nil))
	engine.SetGuard(&decisionGuard{decision: GuardDeny})
	session := &resolverOnlySession{}
	event := &Event{Type: EventPermission, Interaction: &AgentInteraction{ID: "guarded", Kind: AgentInteractionCommandApproval, Command: "rm -rf /"}}
	if !engine.resolveGuardInteraction(context.Background(), session, event, map[string]string{}) {
		t.Fatal("guard did not resolve the interaction")
	}
	if session.responses["guarded"].Decision != "decline" || len(session.responded) != 0 {
		t.Fatalf("guard answer: responses=%+v respondPermission=%v", session.responses, session.responded)
	}

	engine.declineAgentInteraction(context.Background(), session, &Event{Type: EventPermission, Interaction: &AgentInteraction{ID: "unrouted"}})
	if session.responses["unrouted"].Decision != "decline" {
		t.Fatalf("unrouted interaction was not declined: %+v", session.responses)
	}
}
