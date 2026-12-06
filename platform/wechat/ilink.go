package wechat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The iLink bot API is the transport Tencent's official OpenClaw plugin
// (@tencent-weixin/openclaw-weixin) uses for personal WeChat. The wire format
// below follows that plugin's 2.4.x source and Tencent's protocol notes.
const (
	// DefaultBaseURL is where QR login always starts; a confirmed login may
	// hand back a different base URL for the account's later calls.
	DefaultBaseURL = "https://ilinkai.weixin.qq.com"

	// protocolVersion is the plugin protocol AgentMux speaks. The server
	// reads only major.minor.patch; the suffix names the host, as Tencent's
	// notes suggest for hosts other than OpenClaw.
	protocolVersion = "2.4.10"
	channelVersion  = protocolVersion + "/agentmux"
	botAgent        = "AgentMux"
	// clientVersion is protocolVersion packed as (major<<16)|(minor<<8)|patch.
	clientVersion = "132106"
	appID         = "bot"
	botType       = "3"

	longPollTimeout = 35 * time.Second
	sendTimeout     = 15 * time.Second
	configTimeout   = 10 * time.Second

	// errSessionExpired is the ret/errcode iLink returns once a bot token is
	// no longer accepted; the account must be logged in again.
	errSessionExpired = -14
)

// Message types and states on the wire.
const (
	messageTypeUser  = 1
	messageTypeBot   = 2
	messageStateDone = 2

	itemText  = 1
	itemImage = 2
	itemVoice = 3
	itemFile  = 4
	itemVideo = 5

	typingStart  = 1
	typingCancel = 2
)

// apiError is a non-zero ret/errcode from an iLink call.
type apiError struct {
	Op      string
	Code    int
	Message string
}

func (e *apiError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("wechat %s: ret=%d %s", e.Op, e.Code, e.Message)
	}
	return fmt.Sprintf("wechat %s: ret=%d", e.Op, e.Code)
}

// SessionExpired reports whether err means the bot token was revoked or has
// expired, so only a new QR login will help.
func SessionExpired(err error) bool {
	var apiErr *apiError
	return errors.As(err, &apiErr) && apiErr.Code == errSessionExpired
}

type client struct {
	http    *http.Client
	baseURL string
	token   string
}

type baseInfo struct {
	ChannelVersion string `json:"channel_version"`
	BotAgent       string `json:"bot_agent"`
}

func defaultBaseInfo() baseInfo {
	return baseInfo{ChannelVersion: channelVersion, BotAgent: botAgent}
}

// wireMessage is an iLink WeixinMessage. Ids are uint64 on the wire.
type wireMessage struct {
	Seq          json.Number `json:"seq,omitempty"`
	MessageID    json.Number `json:"message_id,omitempty"`
	FromUserID   string      `json:"from_user_id"`
	ToUserID     string      `json:"to_user_id"`
	ClientID     string      `json:"client_id,omitempty"`
	CreateTimeMs json.Number `json:"create_time_ms,omitempty"`
	SessionID    string      `json:"session_id,omitempty"`
	GroupID      string      `json:"group_id,omitempty"`
	MessageType  int         `json:"message_type"`
	MessageState int         `json:"message_state"`
	ItemList     []wireItem  `json:"item_list"`
	ContextToken string      `json:"context_token,omitempty"`
}

type wireItem struct {
	Type      int        `json:"type"`
	TextItem  *textItem  `json:"text_item,omitempty"`
	ImageItem *imageItem `json:"image_item,omitempty"`
	VoiceItem *voiceItem `json:"voice_item,omitempty"`
	FileItem  *fileItem  `json:"file_item,omitempty"`
	VideoItem *videoItem `json:"video_item,omitempty"`
	RefMsg    *refMsg    `json:"ref_msg,omitempty"`
}

// cdnMedia points at an AES-128-ECB encrypted object on WeChat's CDN.
type cdnMedia struct {
	EncryptQueryParam string `json:"encrypt_query_param,omitempty"`
	// AESKey is base64 of either the 16 raw key bytes or their 32-char hex.
	AESKey      string `json:"aes_key,omitempty"`
	EncryptType int    `json:"encrypt_type,omitempty"`
	FullURL     string `json:"full_url,omitempty"`
}

type imageItem struct {
	Media *cdnMedia `json:"media,omitempty"`
	// AESKey is the hex key; inbound images prefer it over Media.AESKey.
	AESKey  string `json:"aeskey,omitempty"`
	MidSize int64  `json:"mid_size,omitempty"`
}

type videoItem struct {
	Media     *cdnMedia `json:"media,omitempty"`
	VideoSize int64     `json:"video_size,omitempty"`
}

type textItem struct {
	Text string `json:"text"`
}

type voiceItem struct {
	// Text is WeChat's own speech-to-text transcript of the voice note.
	Text string `json:"text,omitempty"`
}

type fileItem struct {
	Media    *cdnMedia `json:"media,omitempty"`
	FileName string    `json:"file_name,omitempty"`
	// Len is the plaintext size in bytes, as a decimal string.
	Len string `json:"len,omitempty"`
}

type refMsg struct {
	Title       string    `json:"title,omitempty"`
	MessageItem *wireItem `json:"message_item,omitempty"`
}

type updatesResponse struct {
	Ret                  int           `json:"ret"`
	ErrCode              int           `json:"errcode"`
	ErrMsg               string        `json:"errmsg"`
	Msgs                 []wireMessage `json:"msgs"`
	GetUpdatesBuf        string        `json:"get_updates_buf"`
	LongPollingTimeoutMs int64         `json:"longpolling_timeout_ms"`
}

// getUpdates long-polls for new messages after cursor. A client-side timeout
// is an empty, successful poll.
func (c *client) getUpdates(ctx context.Context, cursor string, timeout time.Duration) (*updatesResponse, error) {
	if timeout <= 0 {
		timeout = longPollTimeout
	}
	pollCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var out updatesResponse
	err := c.post(pollCtx, "ilink/bot/getupdates", map[string]any{
		"get_updates_buf": cursor,
		"base_info":       defaultBaseInfo(),
	}, &out)
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return &updatesResponse{GetUpdatesBuf: cursor}, nil
		}
		return nil, err
	}
	if code := firstNonZero(out.Ret, out.ErrCode); code != 0 {
		return nil, &apiError{Op: "getupdates", Code: code, Message: out.ErrMsg}
	}
	return &out, nil
}

// sendText delivers one text message to a WeChat user.
func (c *client) sendText(ctx context.Context, toUserID, contextToken, text string) (string, error) {
	return c.sendItem(ctx, toUserID, contextToken, wireItem{Type: itemText, TextItem: &textItem{Text: text}})
}

// sendItem delivers one message item; iLink takes exactly one per message.
func (c *client) sendItem(ctx context.Context, toUserID, contextToken string, item wireItem) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	msg := map[string]any{
		"from_user_id":  "",
		"to_user_id":    toUserID,
		"client_id":     newClientID(),
		"message_type":  messageTypeBot,
		"message_state": messageStateDone,
		"item_list":     []wireItem{item},
	}
	if contextToken != "" {
		msg["context_token"] = contextToken
	}
	var out struct {
		Ret       int         `json:"ret"`
		ErrMsg    string      `json:"errmsg"`
		MessageID json.Number `json:"message_id"`
	}
	if err := c.post(ctx, "ilink/bot/sendmessage", map[string]any{"msg": msg, "base_info": defaultBaseInfo()}, &out); err != nil {
		return "", err
	}
	if out.Ret != 0 {
		return "", &apiError{Op: "sendmessage", Code: out.Ret, Message: out.ErrMsg}
	}
	return out.MessageID.String(), nil
}

// typingTicket fetches the per-user ticket sendtyping requires.
func (c *client) typingTicket(ctx context.Context, userID, contextToken string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, configTimeout)
	defer cancel()
	body := map[string]any{"ilink_user_id": userID, "base_info": defaultBaseInfo()}
	if contextToken != "" {
		body["context_token"] = contextToken
	}
	var out struct {
		Ret          int    `json:"ret"`
		ErrMsg       string `json:"errmsg"`
		TypingTicket string `json:"typing_ticket"`
	}
	if err := c.post(ctx, "ilink/bot/getconfig", body, &out); err != nil {
		return "", err
	}
	if out.Ret != 0 {
		return "", &apiError{Op: "getconfig", Code: out.Ret, Message: out.ErrMsg}
	}
	return out.TypingTicket, nil
}

// sendTyping shows or clears the "typing…" hint in the user's chat.
func (c *client) sendTyping(ctx context.Context, userID, ticket string, status int) error {
	ctx, cancel := context.WithTimeout(ctx, configTimeout)
	defer cancel()
	return c.post(ctx, "ilink/bot/sendtyping", map[string]any{
		"ilink_user_id": userID,
		"typing_ticket": ticket,
		"status":        status,
		"base_info":     defaultBaseInfo(),
	}, nil)
}

func (c *client) post(ctx context.Context, path string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	endpoint, err := joinURL(c.baseURL, path)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	setAppHeaders(req)
	if c.token != "" {
		req.Header.Set("AuthorizationType", "ilink_bot_token")
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("X-WECHAT-UIN", randomUIN())
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("wechat %s: http %d: %s", path, resp.StatusCode, truncate(strings.TrimSpace(string(data)), 200))
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := decodeJSON(bytes.NewReader(data), out); err != nil {
		return fmt.Errorf("wechat %s: %w", path, err)
	}
	return nil
}

// decodeJSON keeps numbers as json.Number: iLink ids are uint64.
func decodeJSON(r io.Reader, out any) error {
	dec := json.NewDecoder(io.LimitReader(r, 8<<20))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	return nil
}

func setAppHeaders(req *http.Request) {
	req.Header.Set("iLink-App-Id", appID)
	req.Header.Set("iLink-App-ClientVersion", clientVersion)
}

// randomUIN is a fresh X-WECHAT-UIN: base64 of a random uint32 in decimal.
func randomUIN() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	n := binary.BigEndian.Uint32(b[:])
	return base64.StdEncoding.EncodeToString([]byte(strconv.FormatUint(uint64(n), 10)))
}

func newClientID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("agentmux:%d-%s", time.Now().UnixMilli(), hex.EncodeToString(b[:]))
}

func joinURL(base, path string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		base = DefaultBaseURL
	}
	u, err := url.Parse(strings.TrimRight(base, "/") + "/")
	if err != nil {
		return "", fmt.Errorf("wechat: invalid base url %q: %w", base, err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", fmt.Errorf("wechat: invalid base url %q", base)
	}
	ref, err := url.Parse(path)
	if err != nil {
		return "", err
	}
	return u.ResolveReference(ref).String(), nil
}

func firstNonZero(values ...int) int {
	for _, v := range values {
		if v != 0 {
			return v
		}
	}
	return 0
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
