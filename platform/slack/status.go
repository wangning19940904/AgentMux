package slack

import (
	"context"
	"fmt"
	"strings"

	slackapi "github.com/slack-go/slack"
	"github.com/wangning19940904/AgentMux/core"
)

const slackMessageRefPrefix = "slackmsg:"

func encodeMessageRef(channelID, ts string) string {
	if channelID == "" || ts == "" {
		return ts
	}
	return slackMessageRefPrefix + channelID + ":" + ts
}

func parseMessageRef(ref string) (channelID, ts string) {
	trimmed := strings.TrimSpace(ref)
	if !strings.HasPrefix(trimmed, slackMessageRefPrefix) {
		return "", trimmed
	}
	rest := strings.TrimPrefix(trimmed, slackMessageRefPrefix)
	parts := strings.SplitN(rest, ":", 2)
	if len(parts) != 2 {
		return "", trimmed
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
}

func (platform *Platform) resolveMessageTarget(messageID string) (string, string, error) {
	channelID, ts := parseMessageRef(messageID)
	if ts == "" {
		return "", "", fmt.Errorf("slack: empty message id")
	}
	if channelID == "" {
		channelID = platform.lookupMessageChat(ts)
	}
	if channelID == "" {
		return "", "", fmt.Errorf("slack: unknown channel for message %q", messageID)
	}
	return channelID, ts, nil
}

func (platform *Platform) PostStatus(ctx context.Context, msg *core.Message, text string, card bool) (string, error) {
	if msg == nil || msg.ChatID == "" {
		return "", fmt.Errorf("slack: empty chat id")
	}
	options := threadOptions(msg)
	if card {
		blocks, _ := buildStatusCardBlocks(text, false, false)
		options = append([]slackapi.MsgOption{
			slackapi.MsgOptionText(fallbackPlainText(text, "AgentMux · 进行中"), false),
			slackapi.MsgOptionBlocks(blocks...),
		}, options...)
	} else {
		options = append([]slackapi.MsgOption{slackapi.MsgOptionText(markdownToMrkdwn(text), false)}, options...)
	}
	channelID, ts, err := platform.slackAPI().PostMessageContext(ctx, msg.ChatID, options...)
	if err != nil {
		return "", fmt.Errorf("slack post status: %w", err)
	}
	if channelID == "" {
		channelID = msg.ChatID
	}
	platform.recordMessageChat(ts, channelID)
	return encodeMessageRef(channelID, ts), nil
}

func (platform *Platform) UpdateStatus(ctx context.Context, messageID, text string, card, done, failed bool) error {
	channelID, ts, err := platform.resolveMessageTarget(messageID)
	if err != nil {
		return err
	}
	var options []slackapi.MsgOption
	if card {
		blocks, _ := buildStatusCardBlocks(text, done, failed)
		options = []slackapi.MsgOption{
			slackapi.MsgOptionText(fallbackPlainText(text, "AgentMux"), false),
			slackapi.MsgOptionBlocks(blocks...),
		}
	} else {
		options = []slackapi.MsgOption{slackapi.MsgOptionText(markdownToMrkdwn(text), false)}
	}
	_, _, _, err = platform.slackAPI().UpdateMessageContext(ctx, channelID, ts, options...)
	if err != nil {
		return fmt.Errorf("slack update status: %w", err)
	}
	return nil
}

func (platform *Platform) PostCard(ctx context.Context, msg *core.Message, card core.ChatCard) (string, error) {
	if msg == nil || msg.ChatID == "" {
		return "", fmt.Errorf("slack: empty chat id")
	}
	blocks := buildChatCardBlocks(card)
	fallback := strings.TrimSpace(card.Title)
	if fallback == "" {
		fallback = "AgentMux"
	}
	options := append([]slackapi.MsgOption{
		slackapi.MsgOptionText(fallback, false),
		slackapi.MsgOptionBlocks(blocks...),
	}, threadOptions(msg)...)
	channelID, ts, err := platform.slackAPI().PostMessageContext(ctx, msg.ChatID, options...)
	if err != nil {
		return "", fmt.Errorf("slack post card: %w", err)
	}
	if channelID == "" {
		channelID = msg.ChatID
	}
	platform.recordMessageChat(ts, channelID)
	return encodeMessageRef(channelID, ts), nil
}

func (platform *Platform) UpdateCard(ctx context.Context, messageID string, card core.ChatCard) error {
	channelID, ts, err := platform.resolveMessageTarget(messageID)
	if err != nil {
		return err
	}
	blocks := buildChatCardBlocks(card)
	fallback := strings.TrimSpace(card.Title)
	if fallback == "" {
		fallback = "AgentMux"
	}
	_, _, _, err = platform.slackAPI().UpdateMessageContext(ctx, channelID, ts,
		slackapi.MsgOptionText(fallback, false),
		slackapi.MsgOptionBlocks(blocks...),
	)
	if err != nil {
		return fmt.Errorf("slack update card: %w", err)
	}
	return nil
}
