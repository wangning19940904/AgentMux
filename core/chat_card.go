package core

import (
	"context"
	"errors"
	"fmt"
)

// ChatCardActionKey is the key in a pressed card button's value that names
// what the button is for. A platform sets it from ChatCardButton.Action.
const ChatCardActionKey = "agentmux_action"

// ErrCardUnsupported means the channel's platform cannot show a ChatCard.
var ErrCardUnsupported = errors.New("the channel's platform does not support cards")

// ChatCard is a message with a title, sections and buttons, for work that
// runs outside a channel turn, such as a Super Agent's daily report. It says
// what to show, not how: each platform that can show one draws it its own way.
type ChatCard struct {
	Title string
	// Subtitle is a line under the title, and Tag a short label beside it,
	// such as a date.
	Subtitle string
	Tag      string
	// Tone colours the card: ChatCardToneAttention when something waits for
	// a person, ChatCardToneDone when nothing does. Empty is neutral.
	Tone     string
	Sections []ChatCardSection
}

// Card tones.
const (
	ChatCardToneAttention = "attention"
	ChatCardToneDone      = "done"
)

// ChatCardSection is one block of a card: Markdown text, then figures side
// by side, then a row of buttons. A section with Divider set starts below a
// rule.
type ChatCardSection struct {
	Markdown string
	Stats    []ChatCardStat
	Buttons  []ChatCardButton
	Divider  bool
}

// ChatCardStat is a figure with what it counts, such as "18" and "done".
type ChatCardStat struct {
	Value string
	Label string
}

// ChatCardButton is a button on a card. Pressing it sends the channel a
// callback whose value holds Action under ChatCardActionKey and every entry
// of Value.
type ChatCardButton struct {
	Label string
	// Style is "primary", "danger" or empty.
	Style  string
	Action string
	Value  map[string]string
}

// CardMessenger is an optional Platform capability: posting a ChatCard, in
// msg's thread when it has one, and replacing it later by message id.
type CardMessenger interface {
	PostCard(ctx context.Context, msg *Message, card ChatCard) (messageID string, err error)
	UpdateCard(ctx context.Context, messageID string, card ChatCard) error
}

// PostChatCard posts a card to a chat of a running channel, in the thread of
// messageID when there is one. It falls back to a plain post when the
// platform refuses the reply, as ReplyToChat does.
func (e *Engine) PostChatCard(ctx context.Context, channelID, chatID, messageID string, card ChatCard) (string, error) {
	rt := e.channelRuntime(channelID)
	if rt == nil {
		return "", fmt.Errorf("channel %q is not running", channelID)
	}
	poster, ok := rt.platform.(CardMessenger)
	if !ok {
		return "", ErrCardUnsupported
	}
	if messageID != "" {
		msg := &Message{ID: messageID, SourceMessageID: messageID, ChatID: chatID, ChannelID: channelID, ReplyInThread: true}
		if id, err := poster.PostCard(ctx, msg, card); err == nil {
			return id, nil
		}
	}
	return poster.PostCard(ctx, &Message{ChatID: chatID, ChannelID: channelID}, card)
}

// UpdateChatCard replaces a card PostChatCard posted.
func (e *Engine) UpdateChatCard(ctx context.Context, channelID, messageID string, card ChatCard) error {
	rt := e.channelRuntime(channelID)
	if rt == nil {
		return fmt.Errorf("channel %q is not running", channelID)
	}
	poster, ok := rt.platform.(CardMessenger)
	if !ok {
		return ErrCardUnsupported
	}
	return poster.UpdateCard(ctx, messageID, card)
}
