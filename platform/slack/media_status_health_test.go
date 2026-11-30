package slack

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/slack-go/slack/socketmode"
	"github.com/wangning19940904/AgentMux/core"
)

func TestReactionNormalizationAndIdempotency(t *testing.T) {
	fake := &fakeSlackAPI{}
	platform := newTestPlatform(t, fake)
	platform.recordMessageChat("1700.9", "C9")

	reactionID, err := platform.AddReaction(context.Background(), &core.Message{ID: "1700.9"}, "THUMBSUP")
	if err != nil || reactionID != "+1" {
		t.Fatalf("AddReaction = %q, %v", reactionID, err)
	}
	if len(fake.addedRx) != 1 || fake.addedRx[0].channel != "C9" || fake.addedRx[0].name != "+1" {
		t.Fatalf("addedRx = %+v", fake.addedRx)
	}

	fake.addRxErr = errors.New("already_reacted")
	if _, err := platform.AddReaction(context.Background(), &core.Message{ID: "1700.9", ChatID: "C9"}, ":eyes:"); err != nil {
		t.Fatalf("already_reacted should be ignored, got %v", err)
	}

	fake.remRxErr = errors.New("no_reaction")
	if err := platform.DeleteReaction(context.Background(), &core.Message{ID: "1700.9", ChatID: "C9"}, "eyes"); err != nil {
		t.Fatalf("no_reaction should be ignored, got %v", err)
	}
}

func TestStatusAndCardMessengerCompositeRefs(t *testing.T) {
	fake := &fakeSlackAPI{}
	platform := newTestPlatform(t, fake)
	msg := &core.Message{ID: "10.1", ChatID: "C10", ChatType: "group", ReplyInThread: true}

	statusRef, err := platform.PostStatus(context.Background(), msg, "working", true)
	if err != nil || statusRef == "" {
		t.Fatalf("PostStatus = %q, %v", statusRef, err)
	}
	// Clear memory cache to simulate daemon restart.
	platform.msgChats = map[string]string{}
	if err := platform.UpdateStatus(context.Background(), statusRef, "done", true, true, false); err != nil {
		t.Fatalf("UpdateStatus after restart: %v", err)
	}
	if len(fake.updates) != 1 || fake.updates[0].channel != "C10" {
		t.Fatalf("status updates = %+v", fake.updates)
	}

	cardRef, err := platform.PostCard(context.Background(), msg, core.ChatCard{
		Title: "Daily Report",
		Tag:   "2026-11-29",
		Sections: []core.ChatCardSection{{
			Markdown: "**All green**",
			Stats:    []core.ChatCardStat{{Value: "5", Label: "done"}},
			Buttons:  []core.ChatCardButton{{Label: "Ack", Style: "primary", Action: "ack", Value: map[string]string{"id": "1"}}},
		}},
	})
	if err != nil || cardRef == "" {
		t.Fatalf("PostCard = %q, %v", cardRef, err)
	}
	platform.msgChats = map[string]string{}
	if err := platform.UpdateCard(context.Background(), cardRef, core.ChatCard{Title: "Daily Report Updated"}); err != nil {
		t.Fatalf("UpdateCard after restart: %v", err)
	}
	if len(fake.updates) != 2 || fake.updates[1].channel != "C10" {
		t.Fatalf("card updates = %+v", fake.updates)
	}
}

func TestHealthStateTransitions(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	platform := &Platform{nowFn: func() time.Time { return now }}
	platform.beginHealth()

	if health := platform.ChannelHealth(); health.State != core.ChannelStateStarting || health.Connected {
		t.Fatalf("initial health = %+v", health)
	}

	now = now.Add(50 * time.Second)
	if health := platform.ChannelHealth(); health.State != core.ChannelStateDegraded || health.Connected {
		t.Fatalf("timed out startup health = %+v", health)
	}

	platform.handleEvent(context.Background(), nil, socketmode.Event{Type: socketmode.EventTypeConnected}, nil)
	if health := platform.ChannelHealth(); health.State != core.ChannelStateRunning || !health.Connected {
		t.Fatalf("connected health = %+v", health)
	}

	platform.handleEvent(context.Background(), nil, socketmode.Event{Type: socketmode.EventTypeDisconnect}, nil)
	if health := platform.ChannelHealth(); health.State != core.ChannelStateReconnecting || health.Connected {
		t.Fatalf("disconnected health = %+v", health)
	}

	platform.handleEvent(context.Background(), nil, socketmode.Event{Type: socketmode.EventTypeInvalidAuth}, nil)
	if health := platform.ChannelHealth(); health.State != core.ChannelStateError || health.Connected {
		t.Fatalf("invalid auth health = %+v", health)
	}

	platform.handleEvent(context.Background(), nil, socketmode.Event{Type: socketmode.EventTypeHello}, nil)
	if health := platform.ChannelHealth(); health.State != core.ChannelStateRunning || !health.Connected {
		t.Fatalf("recovered health = %+v", health)
	}
}

func TestReplyImageAndFileUseUploadV2(t *testing.T) {
	fake := &fakeSlackAPI{}
	platform := newTestPlatform(t, fake)
	msg := &core.Message{ID: "55.1", ChatID: "C55", ChatType: "group", ReplyInThread: true}

	if err := platform.ReplyImage(context.Background(), msg, "preview.png", []byte("png")); err != nil {
		t.Fatalf("ReplyImage: %v", err)
	}
	if err := platform.ReplyFile(context.Background(), msg, "log.txt", []byte("logs")); err != nil {
		t.Fatalf("ReplyFile: %v", err)
	}
	if len(fake.uploads) != 2 {
		t.Fatalf("uploads = %d, want 2", len(fake.uploads))
	}
	if fake.uploads[0].Filename != "preview.png" || fake.uploads[0].ThreadTimestamp != "55.1" || fake.uploads[1].Filename != "log.txt" {
		t.Fatalf("uploads = %+v", fake.uploads)
	}
}

func TestSuperAgentProgressEmojiMappingAndStatelessReaction(t *testing.T) {
	fake := &fakeSlackAPI{}
	platform := newTestPlatform(t, fake)

	cases := []struct {
		input string
		want  string
	}{
		{"OnIt", "hourglass_flowing_sand"},
		{"Alarm", "warning"},
		{"DONE", "white_check_mark"},
		{"CrossMark", "x"},
	}
	for _, tc := range cases {
		if got := normalizeSlackEmoji(tc.input); got != tc.want {
			t.Errorf("normalizeSlackEmoji(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}

	// Encoded message ref must work without ChatID or msgChats cache (post-restart).
	refMsg := &core.Message{ID: "slackmsg:C99:1700.99", SourceMessageID: "slackmsg:C99:1700.99"}
	reactionID, err := platform.AddReaction(context.Background(), refMsg, "OnIt")
	if err != nil || reactionID != "hourglass_flowing_sand" {
		t.Fatalf("AddReaction = %q, %v", reactionID, err)
	}
	if err := platform.DeleteReaction(context.Background(), refMsg, reactionID); err != nil {
		t.Fatalf("DeleteReaction: %v", err)
	}
	if len(fake.addedRx) != 1 || fake.addedRx[0].channel != "C99" || fake.addedRx[0].ts != "1700.99" || fake.addedRx[0].name != "hourglass_flowing_sand" {
		t.Fatalf("addedRx = %+v", fake.addedRx)
	}
	if len(fake.removedRx) != 1 || fake.removedRx[0].channel != "C99" || fake.removedRx[0].ts != "1700.99" || fake.removedRx[0].name != "hourglass_flowing_sand" {
		t.Fatalf("removedRx = %+v", fake.removedRx)
	}
}
