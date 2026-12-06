package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestWeChatSetupPollValidatesInput(t *testing.T) {
	s, _ := newTestServer(t)
	rec := doJSON(t, s, http.MethodPost, "/api/v1/setup/wechat/poll", map[string]any{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing qrcode: code = %d body = %s", rec.Code, rec.Body.String())
	}
	// A poll base URL comes back from the browser, so it must stay on a
	// Tencent host; anything else is refused without a request.
	rec = doJSON(t, s, http.MethodPost, "/api/v1/setup/wechat/poll", map[string]any{
		"qrcode": "qr-1", "poll_base_url": "http://127.0.0.1:1",
	})
	var out struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || out.Status != "error" || !strings.Contains(out.Error, "non-Tencent") {
		t.Fatalf("poll = %d %+v", rec.Code, out)
	}
}

func TestWeChatChannelTypeIsRegistered(t *testing.T) {
	if !knownPlatformType("wechat") {
		t.Fatal("wechat platform is not registered")
	}
}
