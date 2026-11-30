package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

func TestSlackSetupVerifyAndBotInfoEnrichment(t *testing.T) {
	avatarServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG\r\n\x1a\nfake"))
	}))
	defer avatarServer.Close()

	slackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/auth.test":
			if auth != "Bearer xoxb-good" {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_auth"})
				return
			}
			w.Header().Set("X-OAuth-Scopes", "app_mentions:read, channels:history, channels:read, chat:write, files:read, files:write, groups:history, groups:read, im:history, reactions:write, users:read")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":      true,
				"user":    "agentmux",
				"user_id": "U_BOT",
				"team":    "AniChikage",
				"url":     "https://anichikage.slack.com/",
			})
		case "/users.info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"user": map[string]any{
					"id":        "U_BOT",
					"real_name": "AgentMux Bot",
					"profile": map[string]string{
						"display_name": "AgentMux",
						"image_192":    avatarServer.URL + "/bot.png",
					},
				},
			})
		case "/apps.connections.open":
			if auth != "Bearer xapp-good" {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "not_allowed_token_type"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": "wss://wss-primary.slack.com/link"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer slackServer.Close()

	prevBase := slackSetupAPIBase
	slackSetupAPIBase = slackServer.URL
	defer func() { slackSetupAPIBase = prevBase }()

	srv, st := newTestServer(t)
	if err := st.UpsertChannel(context.Background(), &core.Channel{
		ID: "sl1", Name: "Slack Team", Type: "slack", Enabled: true,
		Config: map[string]string{"bot_token": "xoxb-good", "app_token": "xapp-good"},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Direct token verification succeeds with zero missing scopes.
	rec := doJSON(t, srv, http.MethodPost, "/api/v1/setup/slack/verify", map[string]string{
		"bot_token": "xoxb-good",
		"app_token": "xapp-good",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("verify status = %d body = %s", rec.Code, rec.Body.String())
	}
	var verify slackVerifyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &verify); err != nil {
		t.Fatal(err)
	}
	if !verify.OK || !verify.BotOK || !verify.SocketOK || verify.BotName != "AgentMux" || verify.Team != "AniChikage" || len(verify.MissingScopes) != 0 {
		t.Fatalf("verify = %+v", verify)
	}

	// 2. Saved channel re-verification works with redacted tokens.
	rec = doJSON(t, srv, http.MethodPost, "/api/v1/setup/slack/verify", map[string]string{
		"channel_id": "sl1",
		"bot_token":  "<redacted>",
		"app_token":  "<redacted>",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("saved channel verify = %d %s", rec.Code, rec.Body.String())
	}

	// 3. Swapped token prefixes give clear diagnostics.
	rec = doJSON(t, srv, http.MethodPost, "/api/v1/setup/slack/verify", map[string]string{
		"bot_token": "xapp-good",
		"app_token": "xoxb-good",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":false`) || !strings.Contains(rec.Body.String(), "xoxb-") || !strings.Contains(rec.Body.String(), "xapp-") {
		t.Fatalf("swapped verify = %d %s", rec.Code, rec.Body.String())
	}

	// 4. GET /api/v1/channels enriches Slack bot_name, bot_open_id, and bot_avatar_proxy_url.
	rec = doJSON(t, srv, http.MethodGet, "/api/v1/channels", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list channels = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"bot_name":"AgentMux"`) || !strings.Contains(rec.Body.String(), `"bot_avatar_proxy_url":"/api/v1/channel-avatar?id=sl1"`) {
		t.Fatalf("channels missing slack bot enrichment: %s", rec.Body.String())
	}

	// 5. Console-only route must not be exposed to members.
	if memberRouteAllowed(http.MethodPost, "/api/v1/setup/slack/verify") {
		t.Fatal("POST /api/v1/setup/slack/verify must stay Console-only")
	}
	if !fleetOperationAllowed(http.MethodPost, "/api/v1/setup/slack/verify", false) {
		t.Fatal("POST /api/v1/setup/slack/verify must be fleet-executable for remote saved channels")
	}
}
