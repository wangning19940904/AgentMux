package core

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
)

// interactionControlStore keeps interactions in memory on top of the
// delivery store's task bookkeeping.
type interactionControlStore struct {
	deliveryControlStore
	imu          sync.Mutex
	interactions map[string]*ChannelInteraction
}

func (s *interactionControlStore) ResolveChannelInteraction(_ context.Context, id, nonce, actor string, status ChannelInteractionStatus) (bool, error) {
	s.imu.Lock()
	defer s.imu.Unlock()
	interaction := s.interactions[id]
	if interaction == nil || interaction.Nonce != nonce || interaction.Status != ChannelInteractionPending {
		return false, nil
	}
	interaction.Status, interaction.ResolvedBy = status, actor
	return true, nil
}

func (s *interactionControlStore) GetChannelInteraction(_ context.Context, id string) (*ChannelInteraction, error) {
	s.imu.Lock()
	defer s.imu.Unlock()
	if interaction := s.interactions[id]; interaction != nil {
		copied := *interaction
		return &copied, nil
	}
	return nil, nil
}

func (s *interactionControlStore) ListChannelInteractions(_ context.Context, channelID, conversationID string, pendingOnly bool) ([]ChannelInteraction, error) {
	s.imu.Lock()
	defer s.imu.Unlock()
	var out []ChannelInteraction
	for _, interaction := range s.interactions {
		if (channelID != "" && interaction.ChannelID != channelID) || (conversationID != "" && interaction.ConversationID != conversationID) {
			continue
		}
		if pendingOnly && interaction.Status != ChannelInteractionPending {
			continue
		}
		out = append(out, *interaction)
	}
	return out, nil
}

type interactionCardPlatform struct {
	mu      sync.Mutex
	updates map[string]string // message id -> outcome
}

func (*interactionCardPlatform) Name() string                                  { return "cards" }
func (*interactionCardPlatform) Start(context.Context, chan<- *Message) error  { return nil }
func (*interactionCardPlatform) Reply(context.Context, *Message, string) error { return nil }
func (*interactionCardPlatform) Send(context.Context, string, string) error    { return nil }
func (*interactionCardPlatform) Stop(context.Context) error                    { return nil }
func (p *interactionCardPlatform) UpdateAgentInteraction(_ context.Context, msg *Message, interaction ChannelInteraction, outcome string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if msg.InteractionMessageID != interaction.MessageID || interaction.Status != ChannelInteractionExpired {
		return nil
	}
	p.updates[msg.InteractionMessageID] = outcome
	return nil
}

func TestFinishedTaskExpiresItsPendingInteractions(t *testing.T) {
	store := &interactionControlStore{interactions: map[string]*ChannelInteraction{}}
	pending := func(id, taskID, messageID string) *ChannelInteraction {
		return &ChannelInteraction{
			ID: id, TaskID: taskID, ChannelID: "channel-settle", ConversationID: "conv-1", ConversationKey: "chat:one",
			Nonce: "nonce-" + id, Status: ChannelInteractionPending, MessageID: messageID,
		}
	}
	store.interactions["stopped-1"] = pending("stopped-1", "task-stopped", "card-1")
	store.interactions["stopped-2"] = pending("stopped-2", "task-stopped", "")
	store.interactions["other"] = pending("other", "task-other", "card-other")
	answered := pending("answered", "task-stopped", "card-answered")
	answered.Status, answered.ResolvedBy = ChannelInteractionResolved, "u1"
	store.interactions["answered"] = answered

	engine := NewEngine(slog.New(slog.NewTextHandler(io.Discard, nil)), NewHookRunner(nil, nil))
	engine.channelControl = store
	platform := &interactionCardPlatform{updates: map[string]string{}}
	rt := &channelRuntime{
		owner: engine, channel: Channel{ID: "channel-settle", Type: "cards"}, platform: platform,
		directTurns: map[string]*directChannelTurn{}, controlTasks: map[string]*channelControlState{},
	}
	engine.channels[rt.channel.ID] = rt
	task := &runtimeChannelTask{
		task: ChannelTask{ID: "task-stopped", ChannelID: rt.channel.ID, ConversationID: "conv-1", ConversationKey: "chat:one", Status: ChannelTaskWaitingInput},
		msg:  &Message{ChannelID: rt.channel.ID, ConversationKey: "chat:one"},
	}
	rt.controlMu.Lock()
	rt.controlStateLocked("chat:one").active = task
	rt.controlMu.Unlock()

	engine.finishRemoteTask(rt, task, ChannelTaskInterrupted, "interrupted by task controller")

	for _, id := range []string{"stopped-1", "stopped-2"} {
		got := store.interactions[id]
		if got.Status != ChannelInteractionExpired || got.ResolvedBy != interactionTaskEndedActor {
			t.Fatalf("%s = %+v", id, got)
		}
	}
	if store.interactions["other"].Status != ChannelInteractionPending {
		t.Fatal("another task's interaction must stay pending")
	}
	if store.interactions["answered"].Status != ChannelInteractionResolved || store.interactions["answered"].ResolvedBy != "u1" {
		t.Fatal("an answered interaction must not change")
	}
	if len(platform.updates) != 1 || platform.updates["card-1"] != "expired" {
		t.Fatalf("card updates = %+v", platform.updates)
	}

	// A late answer to the expired card is refused instead of reaching a turn.
	err := engine.resolveRemoteInteraction(context.Background(), rt, &Message{ChannelID: rt.channel.ID, ConversationKey: "chat:one", UserID: "local-console"},
		AgentInteractionAction{InteractionID: "stopped-1", Nonce: "nonce-stopped-1", Decision: "accept"}, true)
	if err == nil {
		t.Fatal("answering an expired interaction should fail")
	}
}
