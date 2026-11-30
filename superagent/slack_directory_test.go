package superagent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

func newSlackTestAPI(t *testing.T, handler http.HandlerFunc) *SlackAPI {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &SlackAPI{
		Channels: func(_ context.Context, id string) (*core.Channel, error) {
			switch id {
			case "sl1":
				return &core.Channel{ID: "sl1", Name: "Slack Bot", Type: "slack", Config: map[string]string{"bot_token": "xoxb-test"}}, nil
			case "fs1":
				return &core.Channel{ID: "fs1", Name: "Feishu Bot", Type: "feishu", Config: map[string]string{"app_id": "cli_a", "app_secret": "sec"}}, nil
			default:
				return nil, nil
			}
		},
		HTTP: server.Client(),
		Base: server.URL,
	}
}

func TestSlackAPIChatsFallbackAndPagination(t *testing.T) {
	var seenTypes []string
	api := newSlackTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer xoxb-test" {
			t.Errorf("unexpected auth header %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/conversations.list":
			types := r.URL.Query().Get("types")
			seenTypes = append(seenTypes, types)
			if strings.Contains(types, "private_channel") {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "missing_scope", "needed": "groups:read"})
				return
			}
			cursor := r.URL.Query().Get("cursor")
			if cursor == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"channels": []map[string]any{
						{"id": "C_Z", "name": "zeta", "is_member": false, "purpose": map[string]string{"value": "Zeta chat"}},
					},
					"response_metadata": map[string]string{"next_cursor": "p2"},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"channels": []map[string]any{
					{"id": "C_A", "name": "alpha", "is_member": true, "topic": map[string]string{"value": "Alpha topic"}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	})

	list, err := api.Chats(context.Background(), "sl1")
	if err != nil {
		t.Fatalf("Chats: %v", err)
	}
	if len(list.Items) != 2 || list.Items[0].ChatID != "C_A" || list.Items[1].ChatID != "C_Z" {
		t.Fatalf("bot-joined channel must sort first, got %+v", list.Items)
	}
	if list.Items[0].Description != "Alpha topic" || list.Items[1].Description != "Zeta chat" {
		t.Fatalf("descriptions = %+v", list.Items)
	}
	if len(seenTypes) < 2 || seenTypes[0] != "public_channel,private_channel" || seenTypes[1] != "public_channel" {
		t.Fatalf("expected fallback to public_channel, saw %v", seenTypes)
	}
}

func TestSlackAPIMembersUsersAndScopes(t *testing.T) {
	api := newSlackTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users.list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"members": []map[string]any{
					{"id": "U001ALICE", "name": "alice", "profile": map[string]string{"display_name": "Alice Chen", "email": "alice@acme.com", "image_192": "https://img/a.png"}},
					{"id": "U002BOT", "name": "bot", "is_bot": true},
					{"id": "U003DEL", "name": "gone", "deleted": true},
				},
			})
		case "/conversations.members":
			if r.URL.Query().Get("channel") == "C_BAD" {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "channel_not_found"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "members": []string{"U001ALICE", "U002BOT", "USLACKBOT"}})
		case "/users.info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":   true,
				"user": map[string]any{"id": "U004BOB", "real_name": "Bob Wu", "profile": map[string]string{"email": "bob@acme.com"}},
			})
		case "/users.lookupByEmail":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":   true,
				"user": map[string]any{"id": "U005CAROL", "real_name": "Carol Lin", "profile": map[string]string{"email": "carol@acme.com"}},
			})
		case "/auth.test":
			w.Header().Set("X-OAuth-Scopes", "chat:write, app_mentions:read, im:history, channels:read, users:read")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": "agentmux", "team": "Acme"})
		default:
			http.NotFound(w, r)
		}
	})

	members, err := api.Members(context.Background(), "sl1", []string{"C_OK", "C_BAD"})
	if err != nil {
		t.Fatalf("Members: %v", err)
	}
	if len(members.Items) != 1 || members.Items[0].UserID != "U001ALICE" || members.Items[0].DisplayName != "Alice Chen" || len(members.Warnings) != 1 {
		t.Fatalf("members = %+v", members)
	}

	users, err := api.Users(context.Background(), "sl1", []string{"U001ALICE", "U004BOB"}, []string{"carol@acme.com"})
	if err != nil {
		t.Fatalf("Users: %v", err)
	}
	if len(users) != 3 {
		t.Fatalf("users = %+v", users)
	}

	scopes, err := api.ScopeStatus(context.Background(), "sl1")
	if err != nil {
		t.Fatalf("ScopeStatus: %v", err)
	}
	if scopes.BotName != "agentmux" || scopes.Team != "Acme" || !slices.Contains(scopes.Missing, "channels:history") || slices.Contains(scopes.Missing, "chat:write") {
		t.Fatalf("scopes = %+v", scopes)
	}

	// ChatDirectory routes slack channels to SlackAPI and maps fields cleanly.
	router := &ChatDirectory{Channels: api.Channels, Slack: api}
	dirUsers, err := router.Users(context.Background(), "sl1", []string{"U001ALICE"}, nil)
	if err != nil || len(dirUsers) != 1 || dirUsers[0].OpenID != "U001ALICE" || dirUsers[0].Name != "Alice Chen" {
		t.Fatalf("ChatDirectory.Users = %+v, %v", dirUsers, err)
	}
}

func TestSlackAPIMissingScopeReturnsTypedError(t *testing.T) {
	api := newSlackTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "missing_scope", "needed": "channels:read", "provided": "chat:write"})
	})
	_, err := api.Chats(context.Background(), "sl1")
	var scopeErr *SlackScopeError
	if !errors.As(err, &scopeErr) || scopeErr.Needed != "channels:read" {
		t.Fatalf("err = %v, want SlackScopeError(channels:read)", err)
	}
}
