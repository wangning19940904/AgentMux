// Package slack implements the Slack platform adapter using Socket Mode and the Slack Web API.
package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	slackapi "github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"
	"github.com/slack-go/slack/socketmode"
	"github.com/wangning19940904/AgentMux/core"
)

const (
	defaultStreamUpdateInterval = 1200 * time.Millisecond
	defaultSlackStartupTimeout  = 45 * time.Second
	maxSeenMessages             = 2048
)

var (
	slackMentionAllPattern = regexp.MustCompile(`<!(?:channel|here|everyone)(?:\|[^>]*)?>`)
	slackLeadingMentionRe  = regexp.MustCompile(`^<@[A-Z0-9]+(?:\|[^>]*)?>[\s,:：，]*`)
)

type slackAPI interface {
	AuthTestContext(ctx context.Context) (*slackapi.AuthTestResponse, error)
	PostMessageContext(ctx context.Context, channelID string, options ...slackapi.MsgOption) (string, string, error)
	UpdateMessageContext(ctx context.Context, channelID, timestamp string, options ...slackapi.MsgOption) (string, string, string, error)
	AddReactionContext(ctx context.Context, name string, item slackapi.ItemRef) error
	RemoveReactionContext(ctx context.Context, name string, item slackapi.ItemRef) error
	UploadFileV2Context(ctx context.Context, params slackapi.UploadFileV2Parameters) (*slackapi.FileSummary, error)
	GetFileContext(ctx context.Context, downloadURL string, writer io.Writer) error
	GetConversationInfoContext(ctx context.Context, input *slackapi.GetConversationInfoInput) (*slackapi.Channel, error)
	GetUserInfoContext(ctx context.Context, user string) (*slackapi.User, error)
	CreateConversationContext(ctx context.Context, params slackapi.CreateConversationParams) (*slackapi.Channel, error)
	InviteUsersToConversationContext(ctx context.Context, channelID string, users ...string) (*slackapi.Channel, error)
	OpenViewContext(ctx context.Context, triggerID string, view slackapi.ModalViewRequest) (*slackapi.ViewResponse, error)
}

var (
	_ core.Platform                      = (*Platform)(nil)
	_ core.PlatformHealthReporter        = (*Platform)(nil)
	_ core.StreamReplier                 = (*Platform)(nil)
	_ core.TaskStreamReplier             = (*Platform)(nil)
	_ core.FeedbackTaskStreamReplier     = (*Platform)(nil)
	_ core.StreamMessageReplier          = (*Platform)(nil)
	_ core.HelpCardReplier               = (*Platform)(nil)
	_ core.ModelPickerReplier            = (*Platform)(nil)
	_ core.RuntimeSettingsPickerReplier  = (*Platform)(nil)
	_ core.AgentInteractionReplier       = (*Platform)(nil)
	_ core.AgentInteractionUpdateReplier = (*Platform)(nil)
	_ core.QueueReplier                  = (*Platform)(nil)
	_ core.ConversationPlatform          = (*Platform)(nil)
	_ core.ConversationModeReplier       = (*Platform)(nil)
	_ core.ChannelImageReplier           = (*Platform)(nil)
	_ core.ChannelFileReplier            = (*Platform)(nil)
	_ core.MessageReactioner             = (*Platform)(nil)
	_ core.MessagePoster                 = (*Platform)(nil)
	_ core.StatusMessenger               = (*Platform)(nil)
	_ core.CardMessenger                 = (*Platform)(nil)
)

func init() {
	core.RegisterPlatform("slack", func(cfg map[string]any) (core.Platform, error) {
		platform := &Platform{}
		platform.botToken, _ = cfg["bot_token"].(string)
		platform.appToken, _ = cfg["app_token"].(string)
		platform.project, _ = cfg["project"].(string)
		if platform.botToken == "" || platform.appToken == "" {
			return nil, fmt.Errorf("slack: bot_token and app_token are required")
		}
		return platform, nil
	})
}

type Platform struct {
	botToken string
	appToken string
	project  string

	mu             sync.Mutex
	api            slackAPI
	botUserID      string
	seen           map[string]bool
	msgChats       map[string]string
	streamInterval time.Duration
	attachmentDir  string
	nowFn          func() time.Time

	chatInfo  sync.Map
	userAdmin sync.Map
	userNames sync.Map
	modals    sync.Map

	healthMu        sync.Mutex
	closing         bool
	healthState     string
	healthError     string
	healthStartedAt time.Time
	connectedAt     time.Time
	lastHeartbeatAt time.Time
	lastEventAt     time.Time
	lastInboundAt   time.Time
}

func (platform *Platform) Name() string { return "slack" }

func (platform *Platform) now() time.Time {
	if platform.nowFn != nil {
		return platform.nowFn()
	}
	return time.Now()
}

func (platform *Platform) updateInterval() time.Duration {
	if platform.streamInterval > 0 {
		return platform.streamInterval
	}
	return defaultStreamUpdateInterval
}

func (platform *Platform) filesDir() string {
	if strings.TrimSpace(platform.attachmentDir) != "" {
		return platform.attachmentDir
	}
	return filepath.Join(os.TempDir(), "agentmux-slack-files")
}

func (platform *Platform) slackAPI() slackAPI {
	platform.mu.Lock()
	defer platform.mu.Unlock()
	if platform.api == nil {
		platform.api = slackapi.New(platform.botToken, slackapi.OptionAppLevelToken(platform.appToken))
	}
	return platform.api
}

func (platform *Platform) currentBotUserID() string {
	platform.mu.Lock()
	defer platform.mu.Unlock()
	return platform.botUserID
}

func (platform *Platform) ensureBotUserID(ctx context.Context) string {
	if id := platform.currentBotUserID(); id != "" {
		return id
	}
	platform.mu.Lock()
	hasAPI := platform.api != nil
	platform.mu.Unlock()
	if !hasAPI {
		return ""
	}
	authCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if resp, err := platform.slackAPI().AuthTestContext(authCtx); err == nil && resp != nil && resp.UserID != "" {
		platform.mu.Lock()
		platform.botUserID = resp.UserID
		platform.mu.Unlock()
		return resp.UserID
	}
	return ""
}

func (platform *Platform) Start(ctx context.Context, inbound chan<- *core.Message) error {
	platform.beginHealth()
	client := slackapi.New(platform.botToken, slackapi.OptionAppLevelToken(platform.appToken))
	socket := socketmode.New(client)
	platform.mu.Lock()
	platform.api = client
	platform.seen = map[string]bool{}
	platform.msgChats = map[string]string{}
	platform.mu.Unlock()

	authCtx, cancelAuth := context.WithTimeout(ctx, 10*time.Second)
	if authResp, err := client.AuthTestContext(authCtx); err == nil && authResp != nil && authResp.UserID != "" {
		platform.mu.Lock()
		platform.botUserID = authResp.UserID
		platform.mu.Unlock()
	}
	cancelAuth()

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case evt, ok := <-socket.Events:
				if !ok {
					return
				}
				platform.handleEvent(ctx, socket.Ack, evt, inbound)
			}
		}
	}()

	err := socket.RunContext(ctx)
	if ctx.Err() != nil {
		platform.markClosing()
		return nil
	}
	if err != nil {
		platform.markError(err)
	}
	return err
}

func (platform *Platform) handleEvent(ctx context.Context, ack func(socketmode.Request, ...any), evt socketmode.Event, inbound chan<- *core.Message) {
	switch evt.Type {
	case socketmode.EventTypeConnecting:
		platform.markConnecting()
		return
	case socketmode.EventTypeConnected, socketmode.EventTypeHello:
		platform.markReady()
		return
	case socketmode.EventTypeDisconnect:
		platform.markDisconnected()
		return
	case socketmode.EventTypeInvalidAuth:
		platform.markError(errors.New("slack: invalid app_token or authentication failed"))
		return
	case socketmode.EventTypeConnectionError:
		platform.markConnectionError(evt.Data)
		return
	case socketmode.EventTypeIncomingError:
		platform.markIncomingError(evt.Data)
		return
	case socketmode.EventTypeInteractive, socketmode.EventTypeEventsAPI, socketmode.EventTypeSlashCommand:
		platform.markEvent()
	default:
		return
	}

	if evt.Request != nil {
		ack(*evt.Request)
	}
	var msg *core.Message
	switch data := evt.Data.(type) {
	case slackevents.EventsAPIEvent:
		if data.Type == slackevents.CallbackEvent {
			msg = platform.messageFromEventsAPI(ctx, data)
		}
	case slackapi.InteractionCallback:
		msg = platform.messageFromInteractiveCallback(ctx, data)
	case slackapi.SlashCommand:
		msg = platform.messageFromSlashCommand(data, evt.Request)
	}
	if msg == nil {
		return
	}
	platform.markInbound()
	select {
	case inbound <- msg:
	case <-ctx.Done():
	}
}

func (platform *Platform) messageFromSlashCommand(command slackapi.SlashCommand, req *socketmode.Request) *core.Message {
	if command.Command != "/amux" || command.ChannelID == "" || command.UserID == "" {
		return nil
	}
	id := command.TriggerID
	if id == "" && req != nil {
		id = req.EnvelopeID
	}
	if id != "" && platform.duplicate(command.ChannelID, "slash:"+id) {
		return nil
	}
	args := strings.TrimSpace(command.Text)
	text, ok := slackChannelCommand(strings.TrimPrefix(args, "/"))
	if !ok {
		text = "/help"
	}
	display := strings.TrimSpace(command.Command + " " + args)
	// Slack delivers slash commands outside threads, without a message timestamp.
	// Route to the main conversation and leave reaction and thread targets empty.
	return &core.Message{
		ChatID: command.ChannelID, ChatType: slackChatTypeFromChannelID(command.ChannelID),
		ConversationKey: "chat:" + command.ChannelID, ChatMode: "chat", MentionedBot: true,
		UserID: command.UserID, Text: text, DisplayText: &display,
		Platform: "slack", Project: platform.project, Timestamp: platform.now(),
	}
}

func slackChannelCommand(input string) (string, bool) {
	end := strings.IndexFunc(input, unicode.IsSpace)
	if end < 0 {
		end = len(input)
	}
	name := "/" + strings.ToLower(input[:end])
	switch name {
	case "/help", "/new", "/reset", "/steer", "/steer-task", "/bind", "/retry-group", "/permissions", "/yolo":
	default:
		if !core.IsHelpCommandAction(name) {
			return "", false
		}
	}
	if args := strings.TrimLeftFunc(input[end:], unicode.IsSpace); args != "" {
		return name + " " + args, true
	}
	return name, true
}

func (platform *Platform) messageFromEventsAPI(ctx context.Context, data slackevents.EventsAPIEvent) *core.Message {
	var event *slackevents.MessageEvent
	var forceMentioned bool
	switch ev := data.InnerEvent.Data.(type) {
	case *slackevents.MessageEvent:
		event = ev
	case *slackevents.AppMentionEvent:
		if ev.Edited != nil {
			return nil
		}
		forceMentioned = true
		event = &slackevents.MessageEvent{
			Channel: ev.Channel, User: ev.User, BotID: ev.BotID, Text: ev.Text,
			TimeStamp: ev.TimeStamp, ThreadTimeStamp: ev.ThreadTimeStamp,
		}
		// The SDK's AppMentionEvent omits files. Keep the original payload when
		// app_mention arrives before the matching message.channels event.
		if cb, ok := data.Data.(*slackevents.EventsAPICallbackEvent); ok && cb.InnerEvent != nil {
			if err := json.Unmarshal(*cb.InnerEvent, event); err != nil {
				return nil
			}
		}
	default:
		return nil
	}
	botUserID := platform.ensureBotUserID(ctx)
	if event.BotID != "" || event.User == "" || (botUserID != "" && event.User == botUserID) {
		return nil
	}
	if !allowedMessageSubType(event.SubType) {
		return nil
	}
	chatType, ok := normalizeSlackChatType(event.ChannelType, event.Channel)
	if !ok {
		return nil
	}
	text, displayText, mentionedBot, mentionAll := parseInboundSlackText(event.Text, botUserID, forceMentioned)
	if text == "" && len(event.Files) == 0 {
		return nil
	}
	if platform.duplicate(event.Channel, event.TimeStamp) {
		return nil
	}
	text = platform.resolveMentionNames(ctx, text)
	displayText = platform.resolveMentionNames(ctx, displayText)
	userName := platform.resolveUserDisplayName(ctx, event.User)
	var attachments []core.AgentAttachment
	var notes []string
	if len(event.Files) > 0 {
		attachments, notes = platform.downloadInboundFiles(ctx, event.Channel, event.TimeStamp, event.Files)
	}
	if len(notes) > 0 {
		noteBlock := strings.Join(notes, "\n")
		if text != "" {
			text += "\n\n" + noteBlock
		} else {
			text = noteBlock
		}
	}
	if text == "" && len(attachments) > 0 {
		text = "请查看附件。"
		if displayText == "" {
			displayText = attachmentSummary(attachments)
		}
	}
	if text == "" {
		return nil
	}
	rootID, threadID := normalizeSlackThread(event.TimeStamp, event.ThreadTimeStamp)
	platform.recordMessageChat(event.TimeStamp, event.Channel)
	return &core.Message{
		SourceMessageID: event.TimeStamp,
		ID:              event.TimeStamp,
		ChatID:          event.Channel,
		ChatType:        chatType,
		RootID:          rootID,
		ThreadID:        threadID,
		UserID:          event.User,
		UserName:        userName,
		Text:            text,
		DisplayText:     &displayText,
		Attachments:     attachments,
		MentionedBot:    mentionedBot,
		MentionAll:      mentionAll,
		Platform:        "slack",
		Project:         platform.project,
		Timestamp:       platform.now(),
	}
}

func allowedMessageSubType(subType string) bool {
	switch strings.TrimSpace(subType) {
	case "", "file_share", "thread_broadcast":
		return true
	default:
		return false
	}
}

func normalizeSlackChatType(channelType, channelID string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(channelType)) {
	case "im":
		return "dm", true
	case "channel", "group", "mpim":
		return "group", true
	case "":
		if channelID == "" {
			return "", false
		}
		return slackChatTypeFromChannelID(channelID), true
	default:
		return "", false
	}
}

func slackChatTypeFromChannelID(channelID string) string {
	if strings.HasPrefix(strings.TrimSpace(channelID), "D") {
		return "dm"
	}
	return "group"
}

func normalizeSlackThread(messageTS, threadTS string) (rootID, threadID string) {
	threadTS = strings.TrimSpace(threadTS)
	if threadTS == "" || threadTS == strings.TrimSpace(messageTS) {
		return "", ""
	}
	return threadTS, threadTS
}

func parseInboundSlackText(raw, botUserID string, forceMentioned bool) (text, displayText string, mentionedBot, mentionAll bool) {
	trimmed := strings.TrimSpace(raw)
	mentionAll = slackMentionAllPattern.MatchString(trimmed)
	mentionedBot = forceMentioned || containsBotMention(trimmed, botUserID)
	if trimmed == "" {
		return "", "", mentionedBot, mentionAll
	}
	cleaned := stripBotMentionPrefix(trimmed, botUserID, forceMentioned)
	if strings.HasPrefix(cleaned, "!") {
		if command, ok := slackChannelCommand(cleaned[1:]); ok {
			return command, cleaned, mentionedBot, mentionAll
		}
	}
	return cleaned, cleaned, mentionedBot, mentionAll
}

func containsBotMention(text, botUserID string) bool {
	if botUserID == "" || text == "" {
		return false
	}
	return strings.Contains(text, "<@"+botUserID+">") || strings.Contains(text, "<@"+botUserID+"|")
}

func stripBotMentionPrefix(text, botUserID string, forceMentioned bool) string {
	trimmed := strings.TrimSpace(text)
	if botUserID != "" {
		prefixExact := "<@" + botUserID + ">"
		prefixNamed := "<@" + botUserID + "|"
		for {
			if strings.HasPrefix(trimmed, prefixExact) {
				trimmed = strings.TrimLeft(trimmed[len(prefixExact):], " \t,:：，")
				continue
			}
			if strings.HasPrefix(trimmed, prefixNamed) {
				if closeIdx := strings.Index(trimmed, ">"); closeIdx != -1 {
					trimmed = strings.TrimLeft(trimmed[closeIdx+1:], " \t,:：，")
					continue
				}
			}
			break
		}
		return strings.TrimSpace(trimmed)
	}
	if forceMentioned {
		return strings.TrimSpace(slackLeadingMentionRe.ReplaceAllString(trimmed, ""))
	}
	return trimmed
}

func (platform *Platform) duplicate(channelID, ts string) bool {
	if ts == "" {
		return false
	}
	key := channelID + ":" + ts
	platform.mu.Lock()
	defer platform.mu.Unlock()
	if platform.seen == nil {
		platform.seen = map[string]bool{}
	}
	if platform.seen[key] {
		return true
	}
	if len(platform.seen) > maxSeenMessages {
		platform.seen = map[string]bool{}
	}
	platform.seen[key] = true
	return false
}

func (platform *Platform) recordMessageChat(ts, channelID string) {
	if ts == "" || channelID == "" {
		return
	}
	platform.mu.Lock()
	defer platform.mu.Unlock()
	if platform.msgChats == nil {
		platform.msgChats = map[string]string{}
	}
	if len(platform.msgChats) > maxSeenMessages {
		platform.msgChats = map[string]string{}
	}
	platform.msgChats[ts] = channelID
}

func (platform *Platform) lookupMessageChat(ts string) string {
	platform.mu.Lock()
	defer platform.mu.Unlock()
	return platform.msgChats[ts]
}

func shouldReplyInThread(msg *core.Message) bool {
	if msg == nil {
		return false
	}
	if msg.ID == "" && msg.SourceMessageID == "" && msg.RootID == "" && msg.ThreadID == "" && msg.InteractionMessageID == "" {
		return false
	}
	if msg.ReplyInThread {
		return true
	}
	if msg.ChatMode == "chat" && strings.HasPrefix(msg.ConversationKey, "chat:") {
		return false
	}
	if msg.ThreadID != "" || msg.RootID != "" {
		return true
	}
	chatType := strings.ToLower(strings.TrimSpace(msg.ChatType))
	return chatType != "" && chatType != "dm" && chatType != "p2p" && chatType != "direct" && chatType != "private"
}

func slackThreadTS(msg *core.Message) string {
	if !shouldReplyInThread(msg) {
		return ""
	}
	for _, candidate := range []string{msg.RootID, msg.ThreadID, msg.InteractionMessageID, msg.SourceMessageID, msg.ID} {
		if candidate = strings.TrimSpace(candidate); candidate != "" {
			_, rawTS := parseMessageRef(candidate)
			if rawTS != "" {
				return rawTS
			}
			return candidate
		}
	}
	return ""
}

func threadOptions(msg *core.Message) []slackapi.MsgOption {
	if threadTS := slackThreadTS(msg); threadTS != "" {
		return []slackapi.MsgOption{slackapi.MsgOptionTS(threadTS)}
	}
	return nil
}

func (platform *Platform) Reply(ctx context.Context, msg *core.Message, text string) error {
	_, err := platform.ReplyMessage(ctx, msg, text)
	return err
}

func (platform *Platform) ReplyMessage(ctx context.Context, msg *core.Message, text string) (string, error) {
	if msg == nil || msg.ChatID == "" {
		return "", fmt.Errorf("slack: empty chat id")
	}
	formatted := markdownToMrkdwn(text)
	options := append([]slackapi.MsgOption{slackapi.MsgOptionText(formatted, false)}, threadOptions(msg)...)
	channelID, ts, err := platform.slackAPI().PostMessageContext(ctx, msg.ChatID, options...)
	if err != nil {
		return "", fmt.Errorf("slack reply: %w", err)
	}
	if channelID == "" {
		channelID = msg.ChatID
	}
	platform.recordMessageChat(ts, channelID)
	return encodeMessageRef(channelID, ts), nil
}

func (platform *Platform) Send(ctx context.Context, chatID, text string) error {
	_, err := platform.SendMessage(ctx, chatID, text)
	return err
}

func (platform *Platform) SendMessage(ctx context.Context, chatID, text string) (string, error) {
	if chatID == "" {
		return "", fmt.Errorf("slack: empty chat id")
	}
	formatted := markdownToMrkdwn(text)
	channelID, ts, err := platform.slackAPI().PostMessageContext(ctx, chatID, slackapi.MsgOptionText(formatted, false))
	if err != nil {
		return "", fmt.Errorf("slack send: %w", err)
	}
	if channelID == "" {
		channelID = chatID
	}
	platform.recordMessageChat(ts, channelID)
	return encodeMessageRef(channelID, ts), nil
}

func (platform *Platform) ReplyRuntimeSettingsPicker(ctx context.Context, msg *core.Message, state core.RuntimeSettingsPickerState) error {
	if msg == nil || msg.ChatID == "" {
		return fmt.Errorf("slack: empty chat id")
	}
	options := append([]slackapi.MsgOption{
		slackapi.MsgOptionText("Runtime settings", false),
		slackapi.MsgOptionBlocks(slackRuntimeSettingsBlocks(state)...),
	}, threadOptions(msg)...)
	_, _, err := platform.slackAPI().PostMessageContext(ctx, msg.ChatID, options...)
	if err != nil {
		return fmt.Errorf("slack settings picker: %w", err)
	}
	return nil
}

func (platform *Platform) UpdateRuntimeSettingsPicker(ctx context.Context, msg *core.Message, state core.RuntimeSettingsPickerState) error {
	if msg == nil || msg.ChatID == "" {
		return fmt.Errorf("slack: missing picker message reference")
	}
	messageTS := firstNonEmpty(msg.InteractionMessageID, msg.ID)
	if messageTS == "" {
		return fmt.Errorf("slack: missing picker message reference")
	}
	_, _, _, err := platform.slackAPI().UpdateMessageContext(ctx, msg.ChatID, messageTS,
		slackapi.MsgOptionText("Runtime settings", false),
		slackapi.MsgOptionBlocks(slackRuntimeSettingsBlocks(state)...),
	)
	if err != nil {
		return fmt.Errorf("slack update settings picker: %w", err)
	}
	return nil
}

func (platform *Platform) ReplyHelpCard(ctx context.Context, msg *core.Message, state core.HelpCardState) error {
	if msg == nil || msg.ChatID == "" {
		return fmt.Errorf("slack: empty chat id")
	}
	options := append([]slackapi.MsgOption{
		slackapi.MsgOptionText(state.Introduction, false),
		slackapi.MsgOptionBlocks(slackHelpBlocks(state)...),
	}, threadOptions(msg)...)
	_, _, err := platform.slackAPI().PostMessageContext(ctx, msg.ChatID, options...)
	if err != nil {
		return fmt.Errorf("slack help card: %w", err)
	}
	return nil
}

func (platform *Platform) ReplyModelPicker(ctx context.Context, msg *core.Message, state core.ModelPickerState) error {
	if msg == nil || msg.ChatID == "" {
		return fmt.Errorf("slack: empty chat id")
	}
	options := append([]slackapi.MsgOption{
		slackapi.MsgOptionText("Model settings", false),
		slackapi.MsgOptionBlocks(slackModelPickerBlocks(state)...),
	}, threadOptions(msg)...)
	_, _, err := platform.slackAPI().PostMessageContext(ctx, msg.ChatID, options...)
	if err != nil {
		return fmt.Errorf("slack model picker: %w", err)
	}
	return nil
}

func (platform *Platform) Stop(ctx context.Context) error {
	platform.markClosing()
	return nil
}
