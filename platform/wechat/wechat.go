// Package wechat connects personal WeChat (微信) to AgentMux through Tencent's
// iLink bot API, the transport behind the official OpenClaw WeChat plugin.
// The account is created by scanning a QR code with WeChat; messages arrive by
// HTTP long polling, so no public IP or webhook is needed.
//
// iLink bots chat one to one. Group messages are ignored, as they are in the
// OpenClaw plugin. A reply needs the context_token of the user's latest
// message, so the adapter keeps one per user on disk next to its poll cursor.
package wechat

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// Channel config keys. bot_token is a secret; the rest are filled in by the
// Console's QR login.
const (
	ConfigBotToken  = "bot_token"
	ConfigBaseURL   = "base_url"
	ConfigAccountID = "account_id"
	// ConfigOwnerUserID is the WeChat user who scanned the login QR code.
	ConfigOwnerUserID = "owner_user_id"
	// ConfigAllowUsers lists more WeChat user ids allowed to talk to the
	// agent, separated by commas or whitespace. "*" allows anyone.
	ConfigAllowUsers = "allow_users"
	// ConfigCDNBaseURL overrides WeChat's media CDN; tests point it at a
	// local server.
	ConfigCDNBaseURL = "cdn_base_url"
)

const (
	// textChunkLimit matches the OpenClaw plugin's outbound chunk size.
	textChunkLimit = 4000
	// typingKeepalive re-sends "typing…" while a turn runs; WeChat clears the
	// hint on its own after a few seconds.
	typingKeepalive = 5 * time.Second
	ticketTTL       = 12 * time.Hour
	// expiredPause is how long polling rests once iLink says the login
	// expired, as the plugin does; only a new QR login fixes it.
	expiredPause = time.Hour
)

func init() {
	core.RegisterPlatform("wechat", func(cfg map[string]any) (core.Platform, error) {
		// Every call carries its own deadline, sized to the call; a client
		// timeout would cut long polls the server asks to lengthen.
		return newPlatform(cfg, &http.Client{})
	})
}

// Platform is the WeChat adapter.
type Platform struct {
	api     *client
	project string
	owner   string
	allow   map[string]bool
	anyone  bool
	// cdnBaseURL is where media is fetched and uploaded when iLink gives no
	// full URL; mediaDir is where inbound media is saved for the agent.
	cdnBaseURL string
	mediaDir   string
	state      *state
	log        *slog.Logger
	now        func() time.Time
	sleep      func(context.Context, time.Duration) bool

	ticketsMu sync.Mutex
	tickets   map[string]typingTicket

	healthMu   sync.Mutex
	health     core.PlatformHealth
	pollWindow time.Duration
}

type typingTicket struct {
	value   string
	fetched time.Time
}

func newPlatform(cfg map[string]any, httpClient *http.Client) (*Platform, error) {
	str := func(key string) string {
		value, _ := cfg[key].(string)
		return strings.TrimSpace(value)
	}
	token := str(ConfigBotToken)
	if token == "" || token == "<redacted>" {
		return nil, errors.New("wechat: not logged in; scan the QR code in the channel settings")
	}
	baseURL := str(ConfigBaseURL)
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	if _, err := joinURL(baseURL, "ilink/bot/getupdates"); err != nil {
		return nil, err
	}
	p := &Platform{
		api:        &client{http: httpClient, baseURL: baseURL, token: token},
		project:    str("project"),
		owner:      str(ConfigOwnerUserID),
		allow:      map[string]bool{},
		log:        slog.Default().With("platform", "wechat"),
		now:        time.Now,
		sleep:      sleepContext,
		tickets:    map[string]typingTicket{},
		cdnBaseURL: DefaultCDNBaseURL,
		health:     core.PlatformHealth{State: core.ChannelStateStarting},
	}
	for _, id := range strings.FieldsFunc(str(ConfigAllowUsers), func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == ' ' || r == '\n' || r == '\t'
	}) {
		if id == "*" {
			p.anyone = true
			continue
		}
		p.allow[id] = true
	}
	if p.owner != "" {
		p.allow[p.owner] = true
	}
	// Without an owner or a list (credentials typed in by hand), the bot
	// answers anyone who can reach it, as the plugin does.
	if len(p.allow) == 0 {
		p.anyone = true
	}
	if cdn := str(ConfigCDNBaseURL); cdn != "" {
		if err := checkMediaURL(cdn); err != nil {
			return nil, err
		}
		p.cdnBaseURL = cdn
	}
	stateKey := strings.TrimPrefix(p.project, "channel:")
	if stateKey == "" {
		stateKey = str(ConfigAccountID)
	}
	p.state = loadState(defaultStatePath(stateKey))
	return p, nil
}

// Name returns the registered platform name.
func (p *Platform) Name() string { return "wechat" }

// Start long-polls getupdates and forwards each user's messages.
func (p *Platform) Start(ctx context.Context, inbound chan<- *core.Message) error {
	failures := 0
	for ctx.Err() == nil {
		resp, err := p.api.getUpdates(ctx, p.state.cursor(), p.pollWindow)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if SessionExpired(err) {
				p.markHealth(core.ChannelStateError, "WeChat login expired; scan the QR code again in the channel settings")
				p.log.Warn("wechat session expired", "err", err)
				if !p.sleep(ctx, expiredPause) {
					return nil
				}
				continue
			}
			failures++
			p.markHealth(core.ChannelStateReconnecting, err.Error())
			p.log.Warn("wechat getupdates", "err", err, "failures", failures)
			wait := 2 * time.Second
			if failures >= 3 {
				wait = 30 * time.Second
				failures = 0
			}
			if !p.sleep(ctx, wait) {
				return nil
			}
			continue
		}
		failures = 0
		p.markHealth(core.ChannelStateRunning, "")
		if resp.LongPollingTimeoutMs > 0 {
			p.pollWindow = min(max(time.Duration(resp.LongPollingTimeoutMs)*time.Millisecond, 5*time.Second), 2*time.Minute)
		}
		for i := range resp.Msgs {
			msg := p.inboundMessage(ctx, &resp.Msgs[i])
			if msg == nil {
				continue
			}
			p.markInbound()
			select {
			case inbound <- msg:
			case <-ctx.Done():
				return nil
			}
		}
		// Advance the cursor only after the batch was handed over, so a
		// crash replays it rather than losing it.
		if resp.GetUpdatesBuf != "" {
			if err := p.state.setCursor(resp.GetUpdatesBuf); err != nil {
				p.log.Warn("wechat save cursor", "err", err)
			}
		}
	}
	return nil
}

// inboundMessage converts an iLink message, or returns nil for one the agent
// should not see: the bot's own messages, group messages and senders outside
// the allow list.
func (p *Platform) inboundMessage(ctx context.Context, m *wireMessage) *core.Message {
	if m.MessageType == messageTypeBot || m.FromUserID == "" || m.GroupID != "" {
		return nil
	}
	// The token is stored even for messages the agent will not see, so the
	// next allowed reply to this user still goes through.
	if err := p.state.setContextToken(m.FromUserID, m.ContextToken, p.now()); err != nil {
		p.log.Warn("wechat save context token", "err", err)
	}
	if !p.allowed(m.FromUserID) {
		p.log.Info("wechat message from a user outside the allow list", "user", m.FromUserID)
		return nil
	}
	text := messageText(m.ItemList)
	if text == "" {
		return nil
	}
	// Images, files and videos are saved for the agent; the text keeps the
	// [图片]-style label, and a download that fails is explained there.
	attachments, notes := p.downloadAttachments(ctx, m)
	for _, note := range notes {
		text += "\n[" + note + "]"
	}
	id := m.MessageID.String()
	if id == "" {
		id = m.ClientID
	}
	ts := p.now()
	if ms, err := m.CreateTimeMs.Int64(); err == nil && ms > 0 {
		ts = time.UnixMilli(ms)
	}
	return &core.Message{
		ID:          id,
		ChatID:      m.FromUserID,
		ChatType:    "p2p",
		UserID:      m.FromUserID,
		Text:        text,
		Attachments: attachments,
		Timestamp:   ts,
		Platform:    "wechat",
		Project:     p.project,
	}
}

func (p *Platform) allowed(userID string) bool {
	return p.anyone || p.allow[userID]
}

// messageText is what the agent reads: the text, else WeChat's transcript of
// a voice note, else a label for media AgentMux does not download yet. A
// quoted message is kept as a "> " prefix.
func messageText(items []wireItem) string {
	var body, quote string
	for _, item := range items {
		if item.RefMsg != nil && quote == "" {
			quote = quotedText(item.RefMsg)
		}
		if body == "" {
			body = describeItem(item)
		}
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	if quote = strings.TrimSpace(quote); quote != "" {
		return "> " + strings.ReplaceAll(quote, "\n", "\n> ") + "\n\n" + body
	}
	return body
}

func describeItem(item wireItem) string {
	switch item.Type {
	case itemText:
		if item.TextItem != nil {
			return item.TextItem.Text
		}
	case itemVoice:
		if item.VoiceItem != nil && strings.TrimSpace(item.VoiceItem.Text) != "" {
			return item.VoiceItem.Text
		}
		return "[语音]"
	case itemImage:
		return "[图片]"
	case itemVideo:
		return "[视频]"
	case itemFile:
		if item.FileItem != nil && item.FileItem.FileName != "" {
			return "[文件] " + item.FileItem.FileName
		}
		return "[文件]"
	}
	return ""
}

func quotedText(ref *refMsg) string {
	if ref.MessageItem != nil {
		if text := strings.TrimSpace(describeItem(*ref.MessageItem)); text != "" {
			return text
		}
	}
	return ref.Title
}

// Reply answers the user who sent msg.
func (p *Platform) Reply(ctx context.Context, msg *core.Message, text string) error {
	_, err := p.ReplyMessage(ctx, msg, text)
	return err
}

// Send delivers text to a WeChat user. iLink delivers only to users who have
// messaged the bot, using the token from their latest message.
func (p *Platform) Send(ctx context.Context, chatID, text string) error {
	_, err := p.SendMessage(ctx, chatID, text)
	return err
}

// ReplyMessage implements core.MessagePoster.
func (p *Platform) ReplyMessage(ctx context.Context, msg *core.Message, text string) (string, error) {
	if msg == nil {
		return "", errors.New("wechat: nil message")
	}
	return p.SendMessage(ctx, msg.ChatID, text)
}

// SendMessage implements core.MessagePoster; the id is the last chunk's.
func (p *Platform) SendMessage(ctx context.Context, chatID, text string) (string, error) {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return "", errors.New("wechat: empty user id")
	}
	token := p.state.contextToken(chatID)
	if token == "" {
		p.log.Warn("wechat send without a context token; the user has not messaged this bot", "user", chatID)
	}
	var lastID string
	for _, chunk := range chunkText(plainText(text), textChunkLimit) {
		id, err := p.api.sendText(ctx, chatID, token, chunk)
		if err != nil {
			if SessionExpired(err) {
				p.markHealth(core.ChannelStateError, "WeChat login expired; scan the QR code again in the channel settings")
			}
			return lastID, err
		}
		lastID = id
	}
	return lastID, nil
}

// BeginMessageReply implements core.StreamMessageReplier. WeChat cannot edit
// a sent message, so the stream shows "typing…" while the turn runs and sends
// the answer once, on the final update.
func (p *Platform) BeginMessageReply(ctx context.Context, msg *core.Message) (core.ReplyStream, error) {
	if msg == nil || msg.ChatID == "" {
		return nil, errors.New("wechat: empty user id")
	}
	typingCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s := &replyStream{platform: p, msg: msg, cancelTyping: cancel}
	s.wg.Add(1)
	go s.keepTyping(typingCtx)
	return s, nil
}

type replyStream struct {
	platform *Platform
	msg      *core.Message
	// cancelTyping ends the typing loop, including a ticket fetch still in
	// flight, so a quick answer is never held up by the cosmetic hint.
	cancelTyping context.CancelFunc
	wg           sync.WaitGroup
	sent         bool
}

func (s *replyStream) PlainText() bool  { return true }
func (s *replyStream) AnswerOnly() bool { return true }

func (s *replyStream) Update(ctx context.Context, text string, done, failed bool) error {
	if !done {
		return nil
	}
	s.stopTyping()
	if s.sent {
		return nil
	}
	if _, err := s.platform.ReplyMessage(ctx, s.msg, text); err != nil {
		return err
	}
	s.sent = true
	return nil
}

func (s *replyStream) Close(context.Context) error {
	s.stopTyping()
	return nil
}

func (s *replyStream) stopTyping() {
	s.cancelTyping()
	s.wg.Wait()
}

func (s *replyStream) keepTyping(ctx context.Context) {
	defer s.wg.Done()
	p := s.platform
	user := s.msg.ChatID
	ticket := p.typingTicket(ctx, user)
	if ticket == "" || ctx.Err() != nil {
		return
	}
	_ = p.api.sendTyping(ctx, user, ticket, typingStart)
	ticker := time.NewTicker(typingKeepalive)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			// Clear the hint before the answer lands; the call gets its own
			// deadline since ctx is already cancelled.
			_ = p.api.sendTyping(context.Background(), user, ticket, typingCancel)
			return
		case <-ticker.C:
			_ = p.api.sendTyping(ctx, user, ticket, typingStart)
		}
	}
}

// typingTicket returns a cached ticket for user, fetching one when needed.
// Typing is cosmetic, so failures just mean no hint.
func (p *Platform) typingTicket(ctx context.Context, user string) string {
	p.ticketsMu.Lock()
	cached, ok := p.tickets[user]
	p.ticketsMu.Unlock()
	if ok && p.now().Sub(cached.fetched) < ticketTTL {
		return cached.value
	}
	ticket, err := p.api.typingTicket(ctx, user, p.state.contextToken(user))
	if err != nil || ticket == "" {
		return ""
	}
	p.ticketsMu.Lock()
	p.tickets[user] = typingTicket{value: ticket, fetched: p.now()}
	p.ticketsMu.Unlock()
	return ticket
}

// Stop is a no-op; the poll loop exits when its context is cancelled.
func (p *Platform) Stop(context.Context) error { return nil }

// ChannelHealth implements core.PlatformHealthReporter.
func (p *Platform) ChannelHealth() core.PlatformHealth {
	p.healthMu.Lock()
	defer p.healthMu.Unlock()
	return p.health
}

func (p *Platform) markHealth(state, message string) {
	now := p.now()
	p.healthMu.Lock()
	defer p.healthMu.Unlock()
	p.health.State = state
	p.health.Error = message
	p.health.CheckedAt = now
	p.health.Connected = state == core.ChannelStateRunning
	if p.health.Connected {
		if p.health.ConnectedAt.IsZero() {
			p.health.ConnectedAt = now
		}
		p.health.LastHeartbeatAt = now
	} else {
		p.health.ConnectedAt = time.Time{}
	}
}

func (p *Platform) markInbound() {
	now := p.now()
	p.healthMu.Lock()
	p.health.LastEventAt = now
	p.health.LastInboundAt = now
	p.healthMu.Unlock()
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

var _ interface {
	core.Platform
	core.ChannelImageReplier
	core.ChannelFileReplier
	core.StreamMessageReplier
	core.MessagePoster
	core.PlatformHealthReporter
} = (*Platform)(nil)

var _ interface {
	core.PlainTextReplyStream
	core.AnswerOnlyReplyStream
} = (*replyStream)(nil)
