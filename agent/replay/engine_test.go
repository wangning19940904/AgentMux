package replay_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/agent/replay"
	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/framework"
)

// The tests below run channel turns through the real core.Engine with the
// replay agent at speed 0. They synchronise on the engine's own signals
// (task.completed hooks, the interaction card) and never sleep or poll; the
// timeout in await only turns a hang into a failure.

const testPlatform = "replay-e2e"

var (
	registerPlatform sync.Once
	messageSeq       atomic.Int64
	platforms        sync.Map // channel id -> *chatPlatform
)

// chatPlatform is a channel transport that records replies and interaction
// cards on channels the test reads in order.
type chatPlatform struct {
	started      chan struct{}
	inbound      chan<- *core.Message
	replies      chan string
	interactions chan core.ChannelInteraction
}

func (p *chatPlatform) Name() string { return testPlatform }
func (p *chatPlatform) Start(ctx context.Context, inbound chan<- *core.Message) error {
	p.inbound = inbound
	close(p.started)
	<-ctx.Done()
	return nil
}
func (p *chatPlatform) Reply(_ context.Context, _ *core.Message, text string) error {
	p.replies <- text
	return nil
}
func (p *chatPlatform) Send(_ context.Context, _ string, text string) error {
	p.replies <- text
	return nil
}
func (p *chatPlatform) Stop(context.Context) error { return nil }

// ReplyAgentInteraction renders the approval card: the engine calls it with
// the persisted interaction, including the single-use nonce.
func (p *chatPlatform) ReplyAgentInteraction(_ context.Context, _ *core.Message, _ core.ChannelTask, interaction core.ChannelInteraction) (string, error) {
	p.interactions <- interaction
	return "card:" + interaction.ID, nil
}

// push delivers msg with a fresh message id: the engine drops repeated ids.
func (p *chatPlatform) push(msg *core.Message) {
	<-p.started
	msg.ID = fmt.Sprintf("msg-%d", messageSeq.Add(1))
	msg.Platform = testPlatform
	p.inbound <- msg
}

// memStore is an in-memory conversation and channel-control store, enough
// for the engine's task queue and interaction flow.
type memStore struct {
	mu           sync.Mutex
	next         int
	convs        []core.Conversation
	tasks        map[string]core.ChannelTask
	interactions map[string]core.ChannelInteraction
}

func newMemStore() *memStore {
	return &memStore{tasks: map[string]core.ChannelTask{}, interactions: map[string]core.ChannelInteraction{}}
}

func (s *memStore) GetOrCreateConversation(_ context.Context, seed core.Conversation) (*core.Conversation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.convs {
		c := s.convs[i]
		if c.Scope == seed.Scope && c.ConversationKey == seed.ConversationKey && c.EndedAt.IsZero() {
			return &c, false, nil
		}
	}
	s.next++
	seed.ID = fmt.Sprintf("conv-%d", s.next)
	seed.CreatedAt, seed.UpdatedAt = time.Now(), time.Now()
	s.convs = append(s.convs, seed)
	c := seed
	return &c, true, nil
}

func (s *memStore) update(id string, f func(*core.Conversation)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.convs {
		if s.convs[i].ID == id {
			f(&s.convs[i])
		}
	}
}

func (s *memStore) UpdateConversationSession(_ context.Context, id, native, workDir string) error {
	s.update(id, func(c *core.Conversation) { c.NativeSessionID, c.WorkDir = native, workDir })
	return nil
}
func (s *memStore) TouchConversation(_ context.Context, id string) error {
	s.update(id, func(c *core.Conversation) { c.MessageCount++; c.LastActiveAt = time.Now() })
	return nil
}
func (s *memStore) EndConversation(_ context.Context, id string) error {
	s.update(id, func(c *core.Conversation) { c.EndedAt = time.Now() })
	return nil
}
func (s *memStore) ListConversations(_ context.Context, scope string, includeEnded bool) ([]core.Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []core.Conversation
	for _, c := range s.convs {
		if (scope == "" || c.Scope == scope) && (includeEnded || c.EndedAt.IsZero()) {
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *memStore) CreateChannelTask(_ context.Context, task core.ChannelTask) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks[task.ID] = task
	return nil
}
func (s *memStore) UpdateChannelTask(ctx context.Context, task core.ChannelTask) error {
	return s.CreateChannelTask(ctx, task)
}
func (s *memStore) GetChannelTask(_ context.Context, id string) (*core.ChannelTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if task, ok := s.tasks[id]; ok {
		return &task, nil
	}
	return nil, nil
}
func (s *memStore) ListChannelTasks(context.Context, string, string, bool) ([]core.ChannelTask, error) {
	return nil, nil
}
func (s *memStore) RecoverChannelTasks(context.Context, string) ([]core.ChannelTask, error) {
	return nil, nil
}
func (s *memStore) CreateChannelInteraction(_ context.Context, interaction core.ChannelInteraction) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.interactions[interaction.ID]; dup {
		return fmt.Errorf("interaction %q already exists", interaction.ID)
	}
	s.interactions[interaction.ID] = interaction
	return nil
}
func (s *memStore) UpdateChannelInteractionMessage(_ context.Context, id, messageID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	interaction := s.interactions[id]
	interaction.MessageID = messageID
	s.interactions[id] = interaction
	return nil
}
func (s *memStore) ResolveChannelInteraction(_ context.Context, id, nonce, actor string, status core.ChannelInteractionStatus) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	interaction, ok := s.interactions[id]
	if !ok || interaction.Status != core.ChannelInteractionPending || interaction.Nonce != nonce {
		return false, nil
	}
	interaction.Status, interaction.ResolvedBy, interaction.ResolvedAt = status, actor, time.Now()
	s.interactions[id] = interaction
	return true, nil
}
func (s *memStore) GetChannelInteraction(_ context.Context, id string) (*core.ChannelInteraction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if interaction, ok := s.interactions[id]; ok {
		return &interaction, nil
	}
	return nil, nil
}
func (s *memStore) ListChannelInteractions(context.Context, string, string, bool) ([]core.ChannelInteraction, error) {
	return nil, nil
}

// harness is one engine with one channel bound to a replay agent.
type harness struct {
	store     *memStore
	platform  *chatPlatform
	completed chan map[string]string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	registerPlatform.Do(func() {
		core.RegisterPlatform(testPlatform, func(cfg map[string]any) (core.Platform, error) {
			id := strings.TrimPrefix(fmt.Sprint(cfg["project"]), "channel:")
			p, ok := platforms.Load(id)
			if !ok {
				return nil, fmt.Errorf("no test platform for channel %q", id)
			}
			return p.(core.Platform), nil
		})
	})
	h := &harness{
		store: newMemStore(),
		platform: &chatPlatform{
			started: make(chan struct{}), replies: make(chan string, 1024),
			interactions: make(chan core.ChannelInteraction, 8),
		},
		completed: make(chan map[string]string, 64),
	}
	channelID := "replay-" + strings.ReplaceAll(t.Name(), "/", "-")
	platforms.Store(channelID, h.platform)
	t.Cleanup(func() { platforms.Delete(channelID) })

	eng := core.NewEngine(slog.New(slog.NewTextHandler(io.Discard, nil)), core.NewHookRunner(nil, nil))
	eng.SetConversationStore(h.store)
	unsubscribe := eng.SubscribeEventSink(func(event core.HookEvent, data map[string]string) {
		if event == core.HookTaskCompleted {
			h.completed <- data
		}
	})
	t.Cleanup(unsubscribe)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = eng.Start(ctx) }()

	agent, err := replay.New(replay.Options{Speed: 0})
	if err != nil {
		t.Fatal(err)
	}
	channel := core.Channel{ID: channelID, Name: "replay", Type: testPlatform, Enabled: true, UpdatedAt: time.Now()}
	if err := eng.AttachChannel(ctx, channel, agent, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eng.DetachChannel(channelID) })
	return h
}

func await[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

// turn sends text from user u1 in chat and returns the finished task and
// every reply the turn produced.
func (h *harness) turn(t *testing.T, chat, text string) (core.ChannelTask, []string) {
	t.Helper()
	h.platform.push(&core.Message{ChatID: chat, ChatType: "group", UserID: "u1", Text: text})
	return h.finish(t, chat)
}

func (h *harness) finish(t *testing.T, chat string) (core.ChannelTask, []string) {
	t.Helper()
	data := await(t, h.completed, "task.completed in "+chat)
	if data["chat_id"] != chat {
		t.Fatalf("completed task for chat %q, want %q", data["chat_id"], chat)
	}
	task, _ := h.store.GetChannelTask(context.Background(), data["task_id"])
	if task == nil {
		t.Fatalf("task %q not stored", data["task_id"])
	}
	// Replies are delivered before the task completes.
	var replies []string
	for {
		select {
		case reply := <-h.platform.replies:
			replies = append(replies, reply)
		default:
			return *task, replies
		}
	}
}

func contains(replies []string, want string) bool {
	for _, reply := range replies {
		if strings.Contains(reply, want) {
			return true
		}
	}
	return false
}

func TestEngineChannelTurns(t *testing.T) {
	h := newHarness(t)

	t.Run("plain_answer", func(t *testing.T) {
		task, replies := h.turn(t, "chat-plain", "What does this repository do?")
		if task.Status != core.ChannelTaskSucceeded || !contains(replies, "It serves a JSON API") {
			t.Fatalf("task %s %q, replies %q", task.Status, task.Error, replies)
		}
		if task.NativeThreadID == "" || task.TurnID == "" {
			t.Fatalf("task carries no replay thread/turn: %+v", task)
		}
		// The same chat continues the session: the fixture's second turn.
		task, replies = h.turn(t, "chat-plain", "Thanks!")
		if task.Status != core.ChannelTaskSucceeded || !contains(replies, "You're welcome") {
			t.Fatalf("follow-up task %s, replies %q", task.Status, replies)
		}
	})

	t.Run("tool_calls", func(t *testing.T) {
		task, replies := h.turn(t, "chat-tools", "replay:tool_calls run the tests")
		if task.Status != core.ChannelTaskSucceeded || !contains(replies, "🔧 Bash go test ./...") || !contains(replies, "TestParseLimit") {
			t.Fatalf("task %s, replies %q", task.Status, replies)
		}
	})

	for _, tc := range []struct{ decision, want string }{
		{"accept", "was rebuilt"},
		{"decline", "You declined"},
	} {
		t.Run("approval_"+tc.decision, func(t *testing.T) {
			chat := "chat-approval-" + tc.decision
			h.platform.push(&core.Message{ChatID: chat, ChatType: "group", UserID: "u1", Text: "replay:approval clean and rebuild"})
			card := await(t, h.platform.interactions, "approval card")
			if card.Request.Kind != core.AgentInteractionCommandApproval || card.Request.Command != "rm -rf build && make build" || card.ControllerID != "u1" {
				t.Fatalf("card = %+v", card)
			}
			stored, _ := h.store.GetChannelTask(context.Background(), card.TaskID)
			if stored == nil || stored.Status != core.ChannelTaskWaitingInput {
				t.Fatalf("task while waiting = %+v", stored)
			}
			h.platform.push(&core.Message{
				ChatID: chat, ChatType: "group", UserID: "u1",
				InteractionMessageID: "card:" + card.ID,
				AgentInteractionAction: &core.AgentInteractionAction{
					InteractionID: card.ID, TaskID: card.TaskID, Nonce: card.Nonce, Decision: tc.decision,
				},
			})
			task, replies := h.finish(t, chat)
			if task.ID != card.TaskID || task.Status != core.ChannelTaskSucceeded || !contains(replies, tc.want) {
				t.Fatalf("task %s %s, replies %q", task.ID, task.Status, replies)
			}
			resolved, _ := h.store.GetChannelInteraction(context.Background(), card.ID)
			wantStatus := core.ChannelInteractionResolved
			if tc.decision == "decline" {
				wantStatus = core.ChannelInteractionDeclined
			}
			if resolved.Status != wantStatus || resolved.ResolvedBy != "u1" {
				t.Fatalf("interaction = %+v", resolved)
			}
		})
	}

	t.Run("error", func(t *testing.T) {
		task, replies := h.turn(t, "chat-error", "replay:error refactor")
		if task.Status != core.ChannelTaskFailed || !strings.Contains(task.Error, "stream disconnected") || !contains(replies, "error: agent process exited") {
			t.Fatalf("task %s %q, replies %q", task.Status, task.Error, replies)
		}
	})

	t.Run("usage_limit", func(t *testing.T) {
		task, _ := h.turn(t, "chat-limit", "replay:usage_limit add a changelog entry")
		if task.Status != core.ChannelTaskFailed || !framework.IsUsageLimit(task.Error) {
			t.Fatalf("task %s %q is not a usage-limit failure", task.Status, task.Error)
		}
		if _, ok := framework.UsageLimitReset(task.Error, time.Now()); !ok {
			t.Fatalf("usage-limit error %q names no reset", task.Error)
		}
	})

	t.Run("long_stream", func(t *testing.T) {
		task, replies := h.turn(t, "chat-long", "replay:long_stream explain")
		if task.Status != core.ChannelTaskSucceeded || !contains(replies, "start with the handler tests") || len(replies) < 50 {
			t.Fatalf("task %s, %d replies", task.Status, len(replies))
		}
	})
}
