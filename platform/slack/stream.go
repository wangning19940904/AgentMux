package slack

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	slackapi "github.com/slack-go/slack"
	"github.com/wangning19940904/AgentMux/core"
)

func (platform *Platform) BeginReply(ctx context.Context, msg *core.Message) (core.ReplyStream, error) {
	return platform.openReplyStream(ctx, msg, true, nil)
}

func (platform *Platform) BeginTaskReply(ctx context.Context, msg *core.Message, taskID string) (core.ReplyStream, error) {
	return platform.openReplyStream(ctx, msg, true, &streamCardControl{
		taskID:          taskID,
		chatID:          msg.ChatID,
		chatType:        msg.ChatType,
		conversationKey: core.ResolveConversationKey(msg),
	})
}

func (platform *Platform) BeginFeedbackTaskReply(ctx context.Context, msg *core.Message, task core.ChannelTask) (core.ReplyStream, error) {
	return platform.openReplyStream(ctx, msg, true, &streamCardControl{
		taskID:          task.ID,
		feedbackNonce:   task.FeedbackNonce,
		chatID:          msg.ChatID,
		chatType:        msg.ChatType,
		conversationKey: task.ConversationKey,
	})
}

func (platform *Platform) BeginMessageReply(ctx context.Context, msg *core.Message) (core.ReplyStream, error) {
	return platform.openReplyStream(ctx, msg, false, nil)
}

func (platform *Platform) openReplyStream(ctx context.Context, msg *core.Message, card bool, control *streamCardControl) (core.ReplyStream, error) {
	if msg == nil || msg.ChatID == "" {
		return nil, fmt.Errorf("slack: empty chat id")
	}
	initialText := "正在处理…"
	options := threadOptions(msg)
	if card {
		blocks, _ := buildStreamCardBlocks(initialText, false, false, control)
		options = append([]slackapi.MsgOption{
			slackapi.MsgOptionText(initialText, false),
			slackapi.MsgOptionBlocks(blocks...),
		}, options...)
	} else {
		options = append([]slackapi.MsgOption{
			slackapi.MsgOptionText(initialText, false),
		}, options...)
	}
	channelID, ts, err := platform.slackAPI().PostMessageContext(ctx, msg.ChatID, options...)
	if err != nil {
		return nil, fmt.Errorf("slack open stream: %w", err)
	}
	if channelID == "" {
		channelID = msg.ChatID
	}
	platform.recordMessageChat(ts, channelID)
	return &slackReplyStream{
		platform:  platform,
		msg:       msg,
		channelID: channelID,
		ts:        ts,
		card:      card,
		control:   control,
		lastPush:  platform.now(),
		lastSent:  initialText,
	}, nil
}

type slackReplyStream struct {
	platform  *Platform
	msg       *core.Message
	channelID string
	ts        string
	card      bool
	control   *streamCardControl

	mu          sync.Mutex
	lastPush    time.Time
	retryAfter  time.Time
	lastSent    string
	pendingText string
	dirty       bool
	finished    bool
}

func (stream *slackReplyStream) Update(ctx context.Context, text string, done, failed bool) error {
	stream.mu.Lock()
	defer stream.mu.Unlock()
	if stream.finished {
		return nil
	}
	now := stream.platform.now()
	if !done {
		if text == stream.lastSent {
			return nil
		}
		stream.pendingText = text
		stream.dirty = true
		if !stream.retryAfter.IsZero() && now.Before(stream.retryAfter) {
			return nil
		}
		if now.Sub(stream.lastPush) < stream.platform.updateInterval() {
			return nil
		}
		return stream.pushLocked(ctx, text, false, false)
	}

	stream.finished = true
	finalText := text
	if strings.TrimSpace(finalText) == "" && stream.pendingText != "" {
		finalText = stream.pendingText
	}
	if !stream.retryAfter.IsZero() && now.Before(stream.retryAfter) {
		wait := stream.retryAfter.Sub(now)
		if wait > 5*time.Second {
			wait = 5 * time.Second
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return stream.pushLocked(ctx, finalText, true, failed)
}

func (stream *slackReplyStream) pushLocked(ctx context.Context, text string, done, failed bool) error {
	var options []slackapi.MsgOption
	truncated := false
	if stream.card {
		var blocks []slackapi.Block
		blocks, truncated = buildStreamCardBlocks(text, done, failed, stream.control)
		options = []slackapi.MsgOption{
			slackapi.MsgOptionText(fallbackPlainText(text, "AgentMux"), false),
			slackapi.MsgOptionBlocks(blocks...),
		}
	} else {
		chunks, wasTruncated := splitMrkdwnChunks(text, 3800, 1)
		truncated = wasTruncated
		rendered := chunks[0]
		if truncated {
			rendered += "\n\n_内容较长，完整结果已作为 Markdown 文件上传。_"
		}
		options = []slackapi.MsgOption{slackapi.MsgOptionText(rendered, false)}
	}

	err := stream.updateWithRetry(ctx, options, done)
	if err != nil {
		return err
	}
	stream.lastSent = text
	stream.lastPush = stream.platform.now()
	stream.dirty = false

	if done && truncated && strings.TrimSpace(text) != "" {
		_ = stream.platform.ReplyFile(ctx, stream.msg, "response.md", []byte(text))
	}
	return nil
}

func (stream *slackReplyStream) updateWithRetry(ctx context.Context, options []slackapi.MsgOption, mustDeliver bool) error {
	maxAttempts := 1
	if mustDeliver {
		maxAttempts = 3
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		_, _, _, err := stream.platform.slackAPI().UpdateMessageContext(ctx, stream.channelID, stream.ts, options...)
		if err == nil {
			stream.retryAfter = time.Time{}
			return nil
		}
		var rateLimited *slackapi.RateLimitedError
		if errors.As(err, &rateLimited) {
			wait := rateLimited.RetryAfter
			if wait <= 0 {
				wait = time.Second
			}
			stream.retryAfter = stream.platform.now().Add(wait)
			if !mustDeliver || attempt == maxAttempts-1 {
				if !mustDeliver {
					return nil
				}
				return fmt.Errorf("slack update stream: %w", err)
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			continue
		}
		return fmt.Errorf("slack update stream: %w", err)
	}
	return nil
}

func (stream *slackReplyStream) Close(ctx context.Context) error {
	stream.mu.Lock()
	defer stream.mu.Unlock()
	if stream.finished || !stream.dirty {
		return nil
	}
	stream.finished = true
	return stream.pushLocked(ctx, stream.pendingText, true, false)
}
