package core

import (
	"context"
	"strings"
	"testing"
)

type slackPlainSession struct {
	lastPrompt string
}

func (session *slackPlainSession) ID() string { return "plain-1" }
func (session *slackPlainSession) Send(ctx context.Context, text string) (<-chan *Event, error) {
	session.lastPrompt = text
	ch := make(chan *Event, 1)
	ch <- &Event{Type: EventFinal, Text: "ok", Final: true}
	close(ch)
	return ch, nil
}
func (session *slackPlainSession) RespondPermission(ctx context.Context, allow bool) error {
	return nil
}
func (session *slackPlainSession) Close(ctx context.Context) error { return nil }

type slackRichSession struct {
	slackPlainSession
	lastInput AgentTurnInput
}

func (session *slackRichSession) SendInput(ctx context.Context, input AgentTurnInput) (<-chan *Event, error) {
	session.lastInput = input
	ch := make(chan *Event, 1)
	ch <- &Event{Type: EventFinal, Text: "rich-ok", Final: true}
	close(ch)
	return ch, nil
}

func TestSlackChannelDefaultsAndAdmission(t *testing.T) {
	slackCh := Channel{ID: "ch-slack", Type: "slack", Config: map[string]string{}}
	if mode, ok := channelReplyMode(slackCh); !ok || mode != ReplyModeStreamCard {
		t.Fatalf("slack default reply mode = %q (%v), want stream_card", mode, ok)
	}
	if !channelAckReactionEnabled(slackCh) {
		t.Fatal("slack ack reaction should be enabled by default")
	}
	if emoji := chooseAckReactionEmoji(slackCh); emoji != DefaultSlackAckReactionEmojis {
		t.Fatalf("slack default ack emoji = %q, want %q", emoji, DefaultSlackAckReactionEmojis)
	}

	rt := &channelRuntime{channel: slackCh}
	if !rt.acceptsMessage(&Message{ChatID: "D1", ChatType: "dm", Text: "hi"}) {
		t.Fatal("dm_and_mentions must accept Slack dm")
	}
	if rt.acceptsMessage(&Message{ChatID: "C1", ChatType: "group", Text: "hi", MentionedBot: false}) {
		t.Fatal("dm_and_mentions must ignore unmentioned Slack channel message")
	}
	if !rt.acceptsMessage(&Message{ChatID: "C1", ChatType: "group", Text: "hi", MentionedBot: true}) {
		t.Fatal("dm_and_mentions must accept mentioned Slack channel message")
	}
	rt.channel.Config[ChannelConfigReplyScope] = ReplyScopeAll
	if !rt.acceptsMessage(&Message{ChatID: "C1", ChatType: "group", Text: "hi", MentionedBot: false}) {
		t.Fatal("reply_scope=all must accept unmentioned Slack channel message")
	}
}

func TestSlackConversationModeRouting(t *testing.T) {
	rt := &channelRuntime{
		owner: NewEngine(nil, nil),
		channel: Channel{
			ID:     "ch-slack",
			Type:   "slack",
			Config: map[string]string{ChannelConfigGroupMode: "new-topic", ChannelConfigPrivateMode: "thread"},
		},
		platform: newFakePlatform("slack"),
	}
	topMsg := &Message{ID: "1700.10", ChatID: "C1", ChatType: "group", Platform: "slack", Text: "start"}
	if err := rt.resolveChannelRoute(context.Background(), topMsg); err != nil {
		t.Fatalf("resolveChannelRoute top: %v", err)
	}
	if topMsg.ConversationKey != "root:1700.10" || !topMsg.ReplyInThread {
		t.Fatalf("top route = key:%q replyInThread:%v", topMsg.ConversationKey, topMsg.ReplyInThread)
	}

	threadReply := &Message{ID: "1700.11", ChatID: "C1", ChatType: "group", RootID: "1700.10", ThreadID: "1700.10", Platform: "slack", Text: "follow up"}
	if err := rt.resolveChannelRoute(context.Background(), threadReply); err != nil {
		t.Fatalf("resolveChannelRoute thread: %v", err)
	}
	if threadReply.ConversationKey != "root:1700.10" || !threadReply.ReplyInThread {
		t.Fatalf("thread reply route = key:%q replyInThread:%v", threadReply.ConversationKey, threadReply.ReplyInThread)
	}

	dmMsg := &Message{ID: "1700.20", ChatID: "D1", ChatType: "dm", Platform: "slack", Text: "private"}
	if err := rt.resolveChannelRoute(context.Background(), dmMsg); err != nil {
		t.Fatalf("resolveChannelRoute dm: %v", err)
	}
	if dmMsg.ConversationKey != "root:1700.20" || !dmMsg.ReplyInThread {
		t.Fatalf("dm thread route = key:%q replyInThread:%v", dmMsg.ConversationKey, dmMsg.ReplyInThread)
	}
}

func TestObserveChannelSendForwardsAttachments(t *testing.T) {
	engine := NewEngine(nil, nil)
	msg := &Message{
		Text: "review attachments",
		Attachments: []AgentAttachment{
			{Kind: "image", Name: "shot.png", Path: "/tmp/shot.png"},
			{Kind: "file", Name: "notes.txt", Path: "/tmp/notes.txt"},
		},
	}

	plain := &slackPlainSession{}
	events, err := engine.observeChannelSend(context.Background(), plain, msg, map[string]string{})
	if err != nil {
		t.Fatalf("observeChannelSend plain: %v", err)
	}
	for range events {
	}
	if !strings.Contains(plain.lastPrompt, "/tmp/shot.png") || !strings.Contains(plain.lastPrompt, "/tmp/notes.txt") {
		t.Fatalf("plain session prompt missing attachment paths: %q", plain.lastPrompt)
	}

	rich := &slackRichSession{}
	events, err = engine.observeChannelSend(context.Background(), rich, msg, map[string]string{})
	if err != nil {
		t.Fatalf("observeChannelSend rich: %v", err)
	}
	for range events {
	}
	if len(rich.lastInput.Attachments) != 2 {
		t.Fatalf("rich attachments = %+v", rich.lastInput.Attachments)
	}
	if !strings.Contains(rich.lastInput.Text, "/tmp/notes.txt") {
		t.Fatalf("rich text should include non-image file path: %q", rich.lastInput.Text)
	}
}
