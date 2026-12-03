package core

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A queued private-chat message can leave the busy shared conversation and
// run at once in a topic of its own; follow-ups in that topic stay there.
func TestQueuedMessageRunsInParallelTopic(t *testing.T) {
	e := NewEngine(nil, NewHookRunner(nil, nil))
	rt, _ := newRemoteControlTestRuntime(e)
	session := &remoteBlockingTestSession{started: make(chan string, 3), release: make(chan struct{}, 3)}
	rt.agent = &remoteControlTestAgent{session: session}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.runCtx = ctx
	message := func(id, text string) *Message {
		return &Message{ID: id, ChannelID: rt.channel.ID, Platform: "feishu", ChatID: "dm", ChatType: "p2p", ConversationKey: "chat:dm", UserID: "member", Text: text}
	}
	first := message("m1", "first")
	e.handleChannelMessage(ctx, first, eventData(first))
	expectStarted(t, session, "first")
	second := message("m2", "second")
	e.handleChannelMessage(ctx, second, eventData(second))

	rt.controlMu.Lock()
	shared := rt.controlStateLocked("chat:dm")
	if len(shared.queue) != 1 {
		rt.controlMu.Unlock()
		t.Fatalf("second message was not queued: %d", len(shared.queue))
	}
	item := shared.queue[0]
	if !canRunQueuedInParallel(rt, item) {
		rt.controlMu.Unlock()
		t.Fatal("queued private-chat item cannot run in parallel")
	}
	action := ChannelTaskAction{TaskID: item.task.ID, Action: ChannelTaskActionParallel, Nonce: item.task.ControlNonce}
	rt.controlMu.Unlock()

	other := *second
	other.UserID = "stranger"
	if e.controlQueuedTask(ctx, rt, &other, action) == nil {
		t.Fatal("another user moved the item")
	}
	if err := e.controlQueuedTask(ctx, rt, second, action); err != nil {
		t.Fatal(err)
	}
	expectStarted(t, session, "second") // while "first" is still running

	rt.controlMu.Lock()
	queued := len(rt.controlStateLocked("chat:dm").queue)
	topic := rt.controlStateLocked("root:m2").active
	rt.controlMu.Unlock()
	if queued != 0 || topic != item || item.task.ConversationKey != "root:m2" || !item.task.ReplyInThread || item.task.TargetTaskID != "" {
		t.Fatalf("queued=%d topic=%v task=%+v", queued, topic, item.task)
	}
	if e.controlQueuedTask(ctx, rt, second, action) == nil {
		t.Fatal("a started item was moved twice")
	}

	followUp := &Message{ID: "m3", ChannelID: rt.channel.ID, Platform: "feishu", ChatID: "dm", ChatType: "p2p", RootID: "m2", ThreadID: "omt-topic", UserID: "member", Text: "more"}
	if err := rt.resolveChannelRoute(ctx, followUp); err != nil {
		t.Fatal(err)
	}
	if followUp.ConversationKey != "root:m2" || !followUp.ReplyInThread {
		t.Fatalf("topic follow-up routed to %q (thread=%v)", followUp.ConversationKey, followUp.ReplyInThread)
	}
	plain := &Message{ID: "m4", ChannelID: rt.channel.ID, Platform: "feishu", ChatID: "dm", ChatType: "p2p", UserID: "member", Text: "main"}
	if err := rt.resolveChannelRoute(ctx, plain); err != nil {
		t.Fatal(err)
	}
	if plain.ConversationKey != "chat:dm" {
		t.Fatalf("main-chat message routed to %q", plain.ConversationKey)
	}
	session.release <- struct{}{}
	session.release <- struct{}{}
}

func TestParallelIsOfferedOnlyForSharedFeishuConversations(t *testing.T) {
	e := NewEngine(nil, NewHookRunner(nil, nil))
	rt, _ := newRemoteControlTestRuntime(e)
	item := &runtimeChannelTask{task: ChannelTask{Status: ChannelTaskQueued, ConversationKey: "chat:dm"}, msg: &Message{ID: "m"}}
	if !canRunQueuedInParallel(rt, item) {
		t.Fatal("shared conversation not offered")
	}
	item.task.ConversationKey = "root:m0"
	if canRunQueuedInParallel(rt, item) {
		t.Fatal("offered inside a topic that already runs on its own")
	}
	item.task.ConversationKey = "chat:dm"
	rt.channel.Type = "slack"
	if canRunQueuedInParallel(rt, item) {
		t.Fatal("offered on a platform without topic routing")
	}
}

func expectStarted(t *testing.T, session *remoteBlockingTestSession, want string) {
	t.Helper()
	select {
	case got := <-session.started:
		if !strings.Contains(got, want) {
			t.Fatalf("started %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("%q did not start", want)
	}
}
