package slack

import (
	"context"
	"strings"
	"testing"
	"time"

	slackapi "github.com/slack-go/slack"
	"github.com/wangning19940904/AgentMux/core"
)

func TestStreamCardThrottlingAndFinalControls(t *testing.T) {
	fake := &fakeSlackAPI{}
	currentTime := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	platform := newTestPlatform(t, fake)
	platform.streamInterval = 1200 * time.Millisecond
	platform.nowFn = func() time.Time { return currentTime }

	msg := &core.Message{ID: "100.1", ChatID: "C1", ChatType: "group", ReplyInThread: true}
	task := core.ChannelTask{ID: "task-1", FeedbackNonce: "nonce-1", ConversationKey: "root:100.1"}
	stream, err := platform.BeginFeedbackTaskReply(context.Background(), msg, task)
	if err != nil {
		t.Fatalf("BeginFeedbackTaskReply: %v", err)
	}
	if len(fake.postCalls) != 1 {
		t.Fatalf("initial posts = %d, want 1", len(fake.postCalls))
	}

	if err := stream.Update(context.Background(), "partial 1", false, false); err != nil {
		t.Fatalf("Update 1: %v", err)
	}
	if len(fake.updates) != 0 {
		t.Fatalf("expected throttled update within interval, got %d", len(fake.updates))
	}

	currentTime = currentTime.Add(1500 * time.Millisecond)
	if err := stream.Update(context.Background(), "partial 2", false, false); err != nil {
		t.Fatalf("Update 2: %v", err)
	}
	if len(fake.updates) != 1 {
		t.Fatalf("expected 1 update after interval, got %d", len(fake.updates))
	}

	if err := stream.Update(context.Background(), "final answer", true, false); err != nil {
		t.Fatalf("Final Update: %v", err)
	}
	if len(fake.updates) != 2 {
		t.Fatalf("expected forced final update, got %d", len(fake.updates))
	}
	if err := stream.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if len(fake.updates) != 2 {
		t.Fatalf("close after done must not duplicate update, got %d", len(fake.updates))
	}
}

func TestStreamCardRateLimitRetriesOnFinal(t *testing.T) {
	fake := &fakeSlackAPI{
		updateErrs: []error{
			&slackapi.RateLimitedError{RetryAfter: time.Millisecond},
			nil,
		},
	}
	platform := newTestPlatform(t, fake)
	stream, err := platform.BeginReply(context.Background(), &core.Message{ID: "100.2", ChatID: "D1", ChatType: "dm"})
	if err != nil {
		t.Fatalf("BeginReply: %v", err)
	}
	if err := stream.Update(context.Background(), "done", true, false); err != nil {
		t.Fatalf("final update should succeed after 429 retry, got: %v", err)
	}
	if len(fake.updates) != 2 {
		t.Fatalf("update attempts = %d, want 2", len(fake.updates))
	}
}

func TestStreamOverflowUploadsMarkdownFile(t *testing.T) {
	fake := &fakeSlackAPI{}
	platform := newTestPlatform(t, fake)
	stream, err := platform.BeginMessageReply(context.Background(), &core.Message{ID: "100.3", ChatID: "C2", ChatType: "group", ReplyInThread: true})
	if err != nil {
		t.Fatalf("BeginMessageReply: %v", err)
	}
	huge := strings.Repeat("这是一段非常长的输出行用于触发分块与文件回退。\n", 300)
	if err := stream.Update(context.Background(), huge, true, false); err != nil {
		t.Fatalf("Update huge: %v", err)
	}
	if len(fake.uploads) != 1 || fake.uploads[0].Filename != "response.md" || fake.uploads[0].ThreadTimestamp != "100.3" {
		t.Fatalf("uploads = %+v", fake.uploads)
	}
	if string(fake.uploadData[0]) != huge {
		t.Fatalf("uploaded content length = %d, want %d", len(fake.uploadData[0]), len(huge))
	}
}

func TestBuildStreamCardBlocksIncludesExpectedControls(t *testing.T) {
	control := &streamCardControl{taskID: "t1", feedbackNonce: "n1", chatID: "C1", chatType: "group", conversationKey: "root:1"}
	running, _ := buildStreamCardBlocks("thinking", false, false, control)
	if !hasActionBlockID(running, "agentmux_stream_controls") {
		t.Fatalf("running card missing stop controls: %#v", running)
	}
	finished, _ := buildStreamCardBlocks("done", true, false, control)
	if hasActionBlockID(finished, "agentmux_stream_controls") {
		t.Fatalf("finished card must remove stop controls")
	}
	if !hasActionBlockID(finished, "agentmux_session_actions") || !hasActionBlockID(finished, "agentmux_feedback_actions") {
		t.Fatalf("finished card missing session/feedback actions")
	}
	failed, _ := buildStreamCardBlocks("boom", true, true, control)
	if hasActionBlockID(failed, "agentmux_feedback_actions") {
		t.Fatalf("failed card must not render feedback actions")
	}
}

func hasActionBlockID(blocks []slackapi.Block, id string) bool {
	for _, block := range blocks {
		if action, ok := block.(*slackapi.ActionBlock); ok && action.BlockID == id {
			return true
		}
	}
	return false
}
