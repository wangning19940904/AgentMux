package wechat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func useLoginServer(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	oldBase, oldCheck := loginBaseURL, checkLoginURL
	loginBaseURL = server.URL
	checkLoginURL = func(string) error { return nil }
	t.Cleanup(func() { loginBaseURL, checkLoginURL = oldBase, oldCheck })
	return server
}

func TestBeginLogin(t *testing.T) {
	useLoginServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/ilink/bot/get_bot_qrcode" || r.URL.Query().Get("bot_type") != "3" {
			t.Errorf("request = %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("iLink-App-Id") != "bot" {
			t.Errorf("headers = %v", r.Header)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if list, ok := body["local_token_list"].([]any); !ok || len(list) != 0 {
			t.Errorf("body = %v", body)
		}
		_, _ = w.Write([]byte(`{"qrcode":"qr-1","qrcode_img_content":"https://liteapp.weixin.qq.com/q/abc"}`))
	}))
	qr, err := BeginLogin(context.Background(), http.DefaultClient)
	if err != nil || qr.Code != "qr-1" || qr.Content != "https://liteapp.weixin.qq.com/q/abc" {
		t.Fatalf("qr = %+v, err = %v", qr, err)
	}
}

func TestPollLoginStatuses(t *testing.T) {
	var reply string
	var gotVerify string
	server := useLoginServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/ilink/bot/get_qrcode_status" || r.URL.Query().Get("qrcode") != "qr-1" {
			t.Errorf("request = %s %s", r.Method, r.URL)
		}
		gotVerify = r.URL.Query().Get("verify_code")
		_, _ = w.Write([]byte(reply))
	}))
	for _, tc := range []struct {
		reply, want string
	}{
		{`{"status":"wait"}`, LoginWaiting},
		{`{"status":"scaned"}`, LoginScanned},
		{`{"status":"confirmed_but_need_verifycode"}`, LoginNeedPIN},
		{`{"status":"verify_code_blocked"}`, LoginPINBlocked},
		{`{"status":"expired"}`, LoginExpired},
		{`{"status":"binded_redirect"}`, LoginAlreadyBound},
	} {
		reply = tc.reply
		got, err := PollLogin(context.Background(), http.DefaultClient, "", "qr-1", "")
		if err != nil || got.Status != tc.want || got.PollBaseURL != server.URL {
			t.Errorf("%s -> %+v, %v", tc.reply, got, err)
		}
	}

	reply = `{"status":"scaned_but_redirect","redirect_host":"sz.ilinkai.weixin.qq.com"}`
	got, err := PollLogin(context.Background(), http.DefaultClient, "", "qr-1", "")
	if err != nil || got.Status != LoginScanned || got.PollBaseURL != "https://sz.ilinkai.weixin.qq.com" {
		t.Fatalf("redirect -> %+v, %v", got, err)
	}

	reply = `{"status":"confirmed","bot_token":"tok","ilink_bot_id":"abc@im.bot","baseurl":"https://ilinkai.weixin.qq.com","ilink_user_id":"me@im.wechat"}`
	got, err = PollLogin(context.Background(), http.DefaultClient, server.URL, "qr-1", " 1234 ")
	if err != nil || got.Status != LoginConfirmed || got.BotToken != "tok" || got.AccountID != "abc@im.bot" ||
		got.UserID != "me@im.wechat" || got.BaseURL != "https://ilinkai.weixin.qq.com" || gotVerify != "1234" {
		t.Fatalf("confirmed -> %+v, %v (verify %q)", got, err, gotVerify)
	}

	reply = `{"status":"confirmed","bot_token":"tok"}`
	if _, err := PollLogin(context.Background(), http.DefaultClient, server.URL, "qr-1", ""); err == nil {
		t.Fatal("confirmed without an account id should fail")
	}
}

func TestLoginURLsStayOnTencentHosts(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://ilinkai.weixin.qq.com":      true,
		"https://sz.ilinkai.weixin.qq.com":   true,
		"http://ilinkai.weixin.qq.com":       false,
		"https://evil.example.com":           false,
		"https://qq.com.evil.example":        false,
		"https://user@ilinkai.weixin.qq.com": false,
	} {
		if err := checkTencentURL(raw); (err == nil) != ok {
			t.Errorf("checkTencentURL(%q) = %v", raw, err)
		}
	}
	if _, err := PollLogin(context.Background(), http.DefaultClient, "https://evil.example.com", "qr", ""); err == nil {
		t.Fatal("poll to a non-Tencent host should be refused")
	}
}
