package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

// a2aCall makes one JSON-RPC call to a hub's A2A gateway.
func a2aCall(t *testing.T, hub *networkHub, handle, secret, method string, params any) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "method": method, "params": params})
	request, _ := http.NewRequest(http.MethodPost, "http://"+hub.addr+core.A2APath+handle, bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+secret)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(response.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, out
}

func taskState(out map[string]any) string {
	result, _ := out["result"].(map[string]any)
	status, _ := result["status"].(map[string]any)
	state, _ := status["state"].(string)
	return state
}

func TestAnAgentWithA2AOnIsReachedThroughTheMailboxWithAKey(t *testing.T) {
	hub := newNetworkHub(t, "A2A hub")
	ctx := context.Background()
	agent := core.SuperAgent{ID: "a1", Name: "Reviewer", RouterAgentID: "a1", Enabled: true, A2A: true,
		Sources: []core.SuperAgentSource{{ID: "src_mail", Kind: core.SuperAgentSourceEmail, Name: "Inbox", Enabled: true,
			Config: map[string]string{"username": "reviewer@example.com", "password": "secret"}}}}
	if err := hub.records.UpsertAgentInstance(ctx, &core.AgentInstance{ID: "a1", Name: "Reviewer", RuntimeID: "claudecode", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := hub.records.UpsertSuperAgent(ctx, agent); err != nil {
		t.Fatal(err)
	}
	if err := hub.st.UpsertChannel(ctx, &core.Channel{ID: "ch_bot", Name: "Review bot", Type: "feishu", AgentID: "a1", Enabled: true,
		Config: map[string]string{"app_id": "cli_123", "app_secret": "s"}}); err != nil {
		t.Fatal(err)
	}

	// The card lists the A2A address the hub generated; the owner typed none.
	card := hub.card("reviewer", "agent:a1", core.CardVisibilityPrivate)
	want := "http://" + hub.addr + "/a2a/reviewer"
	if card.A2A == nil || !card.A2A.Enabled || card.A2A.URL != want || !card.A2A.Public {
		t.Fatalf("card a2a = %+v", card.A2A)
	}
	if !hasContact(card.Contacts, core.ContactA2A, want) {
		t.Fatalf("contacts = %+v", card.Contacts)
	}

	// The card editor is offered what the agent already has.
	var suggestions subjectSuggestions
	hub.must(http.MethodGet, "/api/v1/network/contact-suggestions?subject="+url.QueryEscape("agent:a1"), nil, &suggestions)
	if !hasSuggestion(suggestions.Contacts, core.ContactEmail, "reviewer@example.com") ||
		!hasSuggestion(suggestions.Contacts, core.ContactFeishuBot, "https://applink.feishu.cn/client/bot/open?appId=cli_123") ||
		suggestions.A2A == nil || !suggestions.A2A.Enabled || suggestions.A2A.Base != "http://"+hub.addr {
		t.Fatalf("suggestions = %+v", suggestions)
	}

	var issued struct {
		Key    core.A2AKey `json:"key"`
		Secret string      `json:"secret"`
	}
	hub.must(http.MethodPost, "/api/v1/network/cards/"+card.ID+"/a2a/keys", map[string]any{"name": "Acme bot"}, &issued)
	if issued.Secret == "" || issued.Key.Grant != core.GrantAsk {
		t.Fatalf("issued = %+v", issued)
	}

	status, out := a2aCall(t, hub, "reviewer", issued.Secret, "message/send", map[string]any{
		"message":       map[string]any{"role": "user", "messageId": "m1", "parts": []any{map[string]any{"kind": "text", "text": "Is PR 12 safe?"}}},
		"configuration": map[string]any{"blocking": false},
	})
	if status != http.StatusOK || taskState(out) != core.A2AStateWorking {
		t.Fatalf("send = %d %+v", status, out)
	}
	events := hub.records.events("a1")
	if len(events) != 1 || events[0].Text != "Is PR 12 safe?" || events[0].Actor != issued.Key.Address() ||
		events[0].External == nil || events[0].External.Grant != core.GrantAsk {
		t.Fatalf("events = %+v", events)
	}

	// The agent's answer, sent the way its router replies, completes the task.
	if _, err := hub.srv.mail.Send(ctx, "agent:a1", issued.Key.Address(), "Yes, it is."); err != nil {
		t.Fatal(err)
	}
	taskID := out["result"].(map[string]any)["id"].(string)
	_, out = a2aCall(t, hub, "reviewer", issued.Secret, "tasks/get", map[string]any{"id": taskID})
	if taskState(out) != core.A2AStateCompleted || !strings.Contains(string(asJSONBytes(t, out)), "Yes, it is.") {
		t.Fatalf("task = %+v", out)
	}

	// Turning A2A off takes the address off the card.
	agent.A2A = false
	if err := hub.records.UpsertSuperAgent(ctx, agent); err != nil {
		t.Fatal(err)
	}
	var cards []networkCardView
	hub.must(http.MethodGet, "/api/v1/network/cards", nil, &cards)
	if len(cards) != 1 || hasContact(cards[0].Contacts, core.ContactA2A, want) || cards[0].A2A == nil || cards[0].A2A.Enabled {
		t.Fatalf("cards = %+v", cards)
	}
	if status, _ := a2aCall(t, hub, "reviewer", issued.Secret, "tasks/get", map[string]any{"id": taskID}); status != http.StatusNotFound {
		t.Fatalf("an agent with A2A off answers: %d", status)
	}
}

func TestA2AAddressFallsBackToTheLocalNetwork(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.net.listenAddress = "0.0.0.0:8768"
	reach := srv.a2aBase(context.Background())
	if lanAddress() == "" {
		if reach.problem != "no_lan_address" {
			t.Fatalf("reach = %+v", reach)
		}
	} else if reach.url != "http://"+lanAddress()+":8768" || reach.public {
		t.Fatalf("reach = %+v", reach)
	}
	srv.net.listenAddress = "127.0.0.1:8768"
	if reach := srv.a2aBase(context.Background()); reach.problem != "loopback_only" {
		t.Fatalf("loopback reach = %+v", reach)
	}
	srv.net.listenAddress = ""
	if reach := srv.a2aBase(context.Background()); reach.problem != "listener_off" {
		t.Fatalf("off reach = %+v", reach)
	}
	if link := feishuBotLink(core.Channel{Type: "lark", Config: map[string]string{"app_id": "cli_9"}}); link != "https://applink.larksuite.com/client/bot/open?appId=cli_9" {
		t.Fatalf("lark link = %q", link)
	}
}

func hasContact(contacts []core.CardContact, kind, value string) bool {
	for _, method := range contacts {
		if method.Kind == kind && method.Value == value {
			return true
		}
	}
	return false
}

func hasSuggestion(suggestions []contactSuggestion, kind, value string) bool {
	for _, suggestion := range suggestions {
		if suggestion.Kind == kind && suggestion.Value == value {
			return true
		}
	}
	return false
}

func asJSONBytes(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
