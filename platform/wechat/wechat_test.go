package wechat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// fakeILink serves the iLink bot endpoints from scripted responses and
// records what the adapter sent.
type fakeILink struct {
	t       *testing.T
	mu      sync.Mutex
	updates []string // getupdates responses, in order; then empty polls
	sent    []map[string]any
	typing  []float64
	headers http.Header
	polls   []string // get_updates_buf of each poll

	// Fake CDN: objects by download param; uploads recorded in order.
	cdn          map[string][]byte
	uploadReqs   []map[string]any
	uploads      [][]byte
	uploadStatus []int // statuses to answer uploads with before succeeding
	fullUpload   bool  // answer getuploadurl with upload_full_url
	baseURL      string
}

func (f *fakeILink) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /ilink/bot/getupdates", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Buf      string   `json:"get_updates_buf"`
			BaseInfo baseInfo `json:"base_info"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.headers = r.Header.Clone()
		f.polls = append(f.polls, body.Buf)
		var next string
		if len(f.updates) > 0 {
			next, f.updates = f.updates[0], f.updates[1:]
		}
		f.mu.Unlock()
		if body.BaseInfo.ChannelVersion != channelVersion || body.BaseInfo.BotAgent != botAgent {
			f.t.Errorf("base_info = %+v", body.BaseInfo)
		}
		if next == "" {
			select {
			case <-r.Context().Done():
			case <-time.After(50 * time.Millisecond):
			}
			next = `{"ret":0,"msgs":[],"get_updates_buf":""}`
		}
		_, _ = w.Write([]byte(next))
	})
	mux.HandleFunc("POST /ilink/bot/sendmessage", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.sent = append(f.sent, body["msg"].(map[string]any))
		n := len(f.sent)
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"ret":0,"message_id":1844674407370955` + strconv.Itoa(n) + `}`))
	})
	mux.HandleFunc("POST /ilink/bot/getconfig", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ret":0,"typing_ticket":"ticket-1"}`))
	})
	mux.HandleFunc("POST /ilink/bot/sendtyping", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Ticket string  `json:"typing_ticket"`
			Status float64 `json:"status"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Ticket != "ticket-1" {
			f.t.Errorf("typing ticket = %q", body.Ticket)
		}
		f.mu.Lock()
		f.typing = append(f.typing, body.Status)
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"ret":0}`))
	})
	mux.HandleFunc("POST /ilink/bot/getuploadurl", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.uploadReqs = append(f.uploadReqs, body)
		full := f.fullUpload
		f.mu.Unlock()
		if full {
			_, _ = w.Write([]byte(`{"ret":0,"upload_full_url":"` + f.baseURL + `/c2c/upload?direct=1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ret":0,"upload_param":"up+param/1"}`))
	})
	mux.HandleFunc("POST /c2c/upload", func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Content-Type") != "application/octet-stream" {
			f.t.Errorf("upload content type = %q", r.Header.Get("Content-Type"))
		}
		if len(f.uploadStatus) > 0 {
			status := f.uploadStatus[0]
			f.uploadStatus = f.uploadStatus[1:]
			w.Header().Set("x-error-message", "busy")
			w.WriteHeader(status)
			return
		}
		f.uploads = append(f.uploads, data)
		if r.URL.Query().Get("direct") == "" && (r.URL.Query().Get("encrypted_query_param") != "up+param/1" || r.URL.Query().Get("filekey") == "") {
			f.t.Errorf("upload query = %s", r.URL.RawQuery)
		}
		w.Header().Set("x-encrypted-param", "dl-"+strconv.Itoa(len(f.uploads)))
	})
	mux.HandleFunc("GET /c2c/download", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		data, ok := f.cdn[r.URL.Query().Get("encrypted_query_param")]
		f.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	})
	return mux
}

func newTestPlatform(t *testing.T, f *fakeILink, extra map[string]any) *Platform {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(f.handler())
	t.Cleanup(server.Close)
	f.baseURL = server.URL
	cfg := map[string]any{
		ConfigBotToken: "tok-1", ConfigBaseURL: server.URL, ConfigOwnerUserID: "owner@im.wechat",
		ConfigCDNBaseURL: server.URL + "/c2c", "project": "channel:channel-abc",
	}
	for k, v := range extra {
		cfg[k] = v
	}
	p, err := newPlatform(cfg, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	p.sleep = func(ctx context.Context, d time.Duration) bool { return ctx.Err() == nil }
	p.mediaDir = t.TempDir()
	return p
}

func receive(t *testing.T, inbound <-chan *core.Message) *core.Message {
	t.Helper()
	select {
	case msg := <-inbound:
		return msg
	case <-time.After(3 * time.Second):
		t.Fatal("no inbound message")
		return nil
	}
}

func TestStartForwardsOwnerMessagesAndPersistsState(t *testing.T) {
	f := &fakeILink{t: t, updates: []string{`{"ret":0,"get_updates_buf":"cursor-1","msgs":[
		{"message_id":18446744073709551615,"from_user_id":"bot@im.bot","to_user_id":"owner@im.wechat","message_type":2,"item_list":[{"type":1,"text_item":{"text":"echo"}}]},
		{"message_id":2,"from_user_id":"owner@im.wechat","group_id":"g1","message_type":1,"item_list":[{"type":1,"text_item":{"text":"group"}}]},
		{"message_id":3,"from_user_id":"stranger@im.wechat","message_type":1,"context_token":"ctx-s","item_list":[{"type":1,"text_item":{"text":"hi"}}]},
		{"message_id":18446744073709551614,"from_user_id":"owner@im.wechat","message_type":1,"create_time_ms":1700000000000,"context_token":"ctx-1",
		 "item_list":[{"type":1,"text_item":{"text":"帮我看看日志"},"ref_msg":{"message_item":{"type":1,"text_item":{"text":"earlier"}}}}]}
	]}`}}
	p := newTestPlatform(t, f, nil)
	ctx, cancel := context.WithCancel(context.Background())
	inbound := make(chan *core.Message, 4)
	done := make(chan struct{})
	go func() { _ = p.Start(ctx, inbound); close(done) }()
	msg := receive(t, inbound)
	if msg.ID != "18446744073709551614" || msg.ChatID != "owner@im.wechat" || msg.ChatType != "p2p" ||
		msg.Text != "> earlier\n\n帮我看看日志" || msg.Platform != "wechat" || msg.Project != "channel:channel-abc" ||
		!msg.Timestamp.Equal(time.UnixMilli(1700000000000)) {
		t.Fatalf("inbound = %+v", msg)
	}
	// Wait for the next poll so the cursor has been saved.
	deadline := time.Now().Add(3 * time.Second)
	for {
		f.mu.Lock()
		polled := len(f.polls)
		f.mu.Unlock()
		if polled >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	select {
	case extra := <-inbound:
		t.Fatalf("unexpected inbound %+v", extra)
	default:
	}
	f.mu.Lock()
	polls, headers := f.polls, f.headers
	f.mu.Unlock()
	if polls[0] != "" || polls[1] != "cursor-1" {
		t.Fatalf("poll cursors = %q", polls)
	}
	if headers.Get("Authorization") != "Bearer tok-1" || headers.Get("AuthorizationType") != "ilink_bot_token" ||
		headers.Get("iLink-App-Id") != "bot" || headers.Get("iLink-App-ClientVersion") != clientVersion {
		t.Fatalf("headers = %v", headers)
	}
	uin, err := base64.StdEncoding.DecodeString(headers.Get("X-WECHAT-UIN"))
	if _, convErr := strconv.ParseUint(string(uin), 10, 32); err != nil || convErr != nil {
		t.Fatalf("X-WECHAT-UIN = %q", headers.Get("X-WECHAT-UIN"))
	}
	if h := p.ChannelHealth(); h.State != core.ChannelStateRunning || !h.Connected || h.LastInboundAt.IsZero() {
		t.Fatalf("health = %+v", h)
	}

	// A restart resumes from the saved cursor and still knows reply tokens,
	// including the stranger's, whose message the agent never saw.
	raw, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".agentmux", "channels", "wechat", "channel-abc.json"))
	if err != nil {
		t.Fatal(err)
	}
	restored := loadState(defaultStatePath("channel-abc"))
	if restored.cursor() != "cursor-1" || restored.contextToken("owner@im.wechat") != "ctx-1" || restored.contextToken("stranger@im.wechat") != "ctx-s" {
		t.Fatalf("state = %s", raw)
	}
}

func TestAllowList(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cfg   map[string]any
		user  string
		allow bool
	}{
		{"owner", nil, "owner@im.wechat", true},
		{"stranger", nil, "x@im.wechat", false},
		{"listed", map[string]any{ConfigAllowUsers: "a@im.wechat, x@im.wechat"}, "x@im.wechat", true},
		{"anyone", map[string]any{ConfigAllowUsers: "*"}, "y@im.wechat", true},
		{"no owner", map[string]any{ConfigOwnerUserID: ""}, "y@im.wechat", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newTestPlatform(t, &fakeILink{t: t}, tc.cfg)
			if got := p.allowed(tc.user); got != tc.allow {
				t.Fatalf("allowed(%q) = %v", tc.user, got)
			}
		})
	}
}

func TestMessageTextForMedia(t *testing.T) {
	for _, tc := range []struct {
		items []wireItem
		want  string
	}{
		{[]wireItem{{Type: itemVoice, VoiceItem: &voiceItem{Text: "语音转文字"}}}, "语音转文字"},
		{[]wireItem{{Type: itemVoice}}, "[语音]"},
		{[]wireItem{{Type: itemImage}}, "[图片]"},
		{[]wireItem{{Type: itemFile, FileItem: &fileItem{FileName: "a.pdf"}}}, "[文件] a.pdf"},
		{[]wireItem{{Type: 11}}, ""},
	} {
		if got := messageText(tc.items); got != tc.want {
			t.Errorf("messageText(%+v) = %q, want %q", tc.items, got, tc.want)
		}
	}
}

func TestReplyStreamTypesThenSendsOnlyTheFinalAnswer(t *testing.T) {
	f := &fakeILink{t: t}
	p := newTestPlatform(t, f, nil)
	if err := p.state.setContextToken("owner@im.wechat", "ctx-9", time.Now()); err != nil {
		t.Fatal(err)
	}
	msg := &core.Message{ChatID: "owner@im.wechat"}
	stream, err := p.BeginMessageReply(context.Background(), msg)
	if err != nil {
		t.Fatal(err)
	}
	// A real turn takes a while; wait for the typing hint to start.
	deadline := time.Now().Add(3 * time.Second)
	for {
		f.mu.Lock()
		started := len(f.typing) > 0
		f.mu.Unlock()
		if started || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := stream.Update(context.Background(), "thinking…", false, false); err != nil {
		t.Fatal(err)
	}
	long := "## Result\n\n**Done** — see [the docs](https://example.com).\n\n" + strings.Repeat("x", textChunkLimit)
	if err := stream.Update(context.Background(), long, true, false); err != nil {
		t.Fatal(err)
	}
	if err := stream.Update(context.Background(), long, true, false); err != nil {
		t.Fatal(err)
	}
	_ = stream.Close(context.Background())

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) != 2 {
		t.Fatalf("sent %d messages, want 2 chunks", len(f.sent))
	}
	first := f.sent[0]
	if first["to_user_id"] != "owner@im.wechat" || first["context_token"] != "ctx-9" ||
		first["message_type"] != float64(messageTypeBot) || first["message_state"] != float64(messageStateDone) ||
		!strings.HasPrefix(first["client_id"].(string), "agentmux:") {
		t.Fatalf("sendmessage = %+v", first)
	}
	items := first["item_list"].([]any)
	text := items[0].(map[string]any)["text_item"].(map[string]any)["text"].(string)
	if !strings.HasPrefix(text, "Result\n\nDone — see the docs (https://example.com).\n\nxxx") || len([]rune(text)) != textChunkLimit {
		t.Fatalf("first chunk = %.80q… (%d runes)", text, len([]rune(text)))
	}
	if len(f.typing) < 2 || f.typing[0] != typingStart || f.typing[len(f.typing)-1] != typingCancel {
		t.Fatalf("typing = %v", f.typing)
	}
}

func TestSessionExpiredMarksChannelError(t *testing.T) {
	f := &fakeILink{t: t, updates: []string{`{"ret":-14,"errmsg":"session timeout"}`}}
	p := newTestPlatform(t, f, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	paused := make(chan time.Duration, 1)
	p.sleep = func(ctx context.Context, d time.Duration) bool {
		paused <- d
		cancel()
		return false
	}
	_ = p.Start(ctx, make(chan *core.Message))
	if d := <-paused; d != expiredPause {
		t.Fatalf("paused %v", d)
	}
	if h := p.ChannelHealth(); h.State != core.ChannelStateError || !strings.Contains(h.Error, "QR") {
		t.Fatalf("health = %+v", h)
	}
}

func TestNewPlatformNeedsALogin(t *testing.T) {
	if _, err := newPlatform(map[string]any{}, http.DefaultClient); err == nil {
		t.Fatal("expected an error without a bot token")
	}
	if _, err := newPlatform(map[string]any{ConfigBotToken: "t", ConfigBaseURL: "ftp://x"}, http.DefaultClient); err == nil {
		t.Fatal("expected an error for a bad base url")
	}
}

func TestPlainTextAndChunks(t *testing.T) {
	in := "# Title\n```go\nfmt.Println(1)\n```\nUse `make check` and ~~old~~ __new__.\n\n---\n\n- item"
	want := "Title\nfmt.Println(1)\nUse make check and old new.\n\n- item"
	if got := plainText(in); got != want {
		t.Fatalf("plainText = %q", got)
	}
	text := strings.Repeat("a", 30) + "\n" + strings.Repeat("b", 30)
	chunks := chunkText(text, 40)
	if len(chunks) != 2 || chunks[0] != strings.Repeat("a", 30) || chunks[1] != strings.Repeat("b", 30) {
		t.Fatalf("chunks = %q", chunks)
	}
	if chunks := chunkText(strings.Repeat("汉", 9), 4); len(chunks) != 3 || chunks[2] != "汉" {
		t.Fatalf("rune chunks = %q", chunks)
	}
}
