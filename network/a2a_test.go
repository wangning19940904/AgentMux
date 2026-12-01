package network

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/store"
)

type fakeA2AMail struct {
	mu     sync.Mutex
	sent   []core.MailMessage
	refuse string
}

func (f *fakeA2AMail) Send(_ context.Context, from, to, text string) (core.MailMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse != "" {
		return core.MailMessage{}, core.RefuseMail("%s", f.refuse)
	}
	message := core.MailMessage{ID: "mail_" + strings.Repeat("x", len(f.sent)+1), From: from, To: to, Text: text}
	f.sent = append(f.sent, message)
	return message, nil
}

type a2aFixture struct {
	st      *store.Store
	cards   *Cards
	gateway *A2A
	mail    *fakeA2AMail
	card    *core.Card
	server  *httptest.Server
	enabled bool
}

func newA2AFixture(t *testing.T) *a2aFixture {
	t.Helper()
	st, err := store.OpenLegacySQLite(filepath.Join(t.TempDir(), "a2a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	identity, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	self := func(context.Context) (*Identity, core.HubDescriptor, error) {
		return identity, identity.Descriptor("Test hub", nil, time.Now()), nil
	}
	f := &a2aFixture{st: st, mail: &fakeA2AMail{}, enabled: true}
	subjects := fakeSubjects{"agent:a1": {Address: "agent:a1", Kind: core.MailPartyAgent, Name: "Reviewer", A2A: true}}
	base := func(context.Context) string { return "http://192.168.1.20:8768" }
	f.cards = NewCards(CardsOptions{Store: st, Self: self, Subjects: subjects,
		A2AURL: func(ctx context.Context, handle string) string { return A2AURL(base(ctx), handle) }})
	f.gateway = NewA2A(A2AOptions{
		Store: st, Cards: f.cards, BaseURL: base,
		Enabled: func(context.Context, core.Card) bool { return f.enabled },
	})
	f.gateway.SetMail(f.mail)
	card, err := f.cards.Create(context.Background(), CardDraft{Handle: text("reviewer"), Subject: text("agent:a1")}, "")
	if err != nil {
		t.Fatal(err)
	}
	f.card = card
	mux := http.NewServeMux()
	f.gateway.Register(mux)
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *a2aFixture) call(t *testing.T, secret, method string, params any) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": method, "params": params})
	request, _ := http.NewRequest(http.MethodPost, f.server.URL+"/a2a/reviewer", bytes.NewReader(body))
	if secret != "" {
		request.Header.Set("Authorization", "Bearer "+secret)
	}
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

func TestAnAgentCardWithA2AOnListsTheGatewayAddress(t *testing.T) {
	f := newA2AFixture(t)
	want := "http://192.168.1.20:8768/a2a/reviewer"
	if len(f.card.Contacts) != 2 || f.card.Contacts[1].Kind != core.ContactA2A || f.card.Contacts[1].Value != want {
		t.Fatalf("contacts = %+v", f.card.Contacts)
	}
	// An owner cannot replace the gateway's address, and keeps one of their own.
	updated, err := f.cards.Update(context.Background(), f.card.ID, CardDraft{Contacts: &[]core.CardContact{
		{Kind: core.ContactA2A, Value: "http://evil.example/a2a/reviewer"},
		{Kind: core.ContactA2A, Value: "https://other.example/agent"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	values := []string{}
	for _, method := range updated.Contacts {
		values = append(values, method.Kind+"="+method.Value)
	}
	if got := strings.Join(values, " "); !strings.Contains(got, "a2a="+want) || strings.Contains(got, "evil") || !strings.Contains(got, "other.example") {
		t.Fatalf("contacts = %s", got)
	}

	response, err := http.Get(f.server.URL + "/a2a/reviewer/.well-known/agent-card.json")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var agentCard A2AAgentCard
	if err := json.NewDecoder(response.Body).Decode(&agentCard); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("agent card: %d, %v", response.StatusCode, err)
	}
	if agentCard.URL != want || agentCard.ProtocolVersion != A2AProtocolVersion || len(agentCard.Skills) == 0 || len(agentCard.Security) != 1 {
		t.Fatalf("agent card = %+v", agentCard)
	}

	f.enabled = false
	if response, err := http.Get(f.server.URL + "/a2a/reviewer/.well-known/agent-card.json"); err != nil || response.StatusCode != http.StatusNotFound {
		t.Fatalf("an agent with A2A off is served: %v %v", response.StatusCode, err)
	}
}

func TestAKeyedCallerAsksAndTheAgentsReplyCompletesTheTask(t *testing.T) {
	f := newA2AFixture(t)
	ctx := context.Background()
	key, secret, err := f.gateway.IssueKey(ctx, *f.card, "Acme bot", "", "person:ning")
	if err != nil {
		t.Fatal(err)
	}
	if !core.IsA2ACaller(key.Address()) || key.Grant != core.GrantAsk || strings.Contains(key.SecretHash, secret) {
		t.Fatalf("key = %+v", key)
	}
	contact, err := f.st.GetMailContact(ctx, "agent:a1", key.Address())
	if err != nil || contact == nil || contact.Status != core.MailContactAccepted {
		t.Fatalf("contact = %+v, %v", contact, err)
	}
	parties, err := f.gateway.Parties(ctx)
	if err != nil || len(parties) != 1 || parties[0].Address != key.Address() || parties[0].Owner == "" {
		t.Fatalf("parties = %+v, %v", parties, err)
	}

	params := map[string]any{
		"message":       map[string]any{"role": "user", "messageId": "m1", "parts": []any{map[string]any{"kind": "text", "text": "Review PR 12"}}},
		"configuration": map[string]any{"blocking": false},
	}
	if status, _ := f.call(t, "", "message/send", params); status != http.StatusUnauthorized {
		t.Fatalf("no key: %d", status)
	}
	if status, _ := f.call(t, "amxa2a_wrong", "message/send", params); status != http.StatusUnauthorized {
		t.Fatalf("a wrong key: %d", status)
	}
	_, out := f.call(t, secret, "message/send", params)
	result, _ := out["result"].(map[string]any)
	if result == nil || result["kind"] != "task" || result["status"].(map[string]any)["state"] != core.A2AStateWorking {
		t.Fatalf("send = %+v", out)
	}
	if len(f.mail.sent) != 1 || f.mail.sent[0].From != key.Address() || f.mail.sent[0].To != "agent:a1" || f.mail.sent[0].Text != "Review PR 12" {
		t.Fatalf("mail = %+v", f.mail.sent)
	}
	taskID := result["id"].(string)

	agents := f.gateway.Agents(nil)
	if err := agents.ReceiveMail(ctx, key.ID, core.MailMessage{ID: "mail_r0", From: "agent:other", Text: "spoof"}); !core.IsMailRefusal(err) {
		t.Fatalf("an answer from another agent = %v", err)
	}
	if err := agents.ReceiveMail(ctx, key.ID, core.MailMessage{ID: "mail_r1", From: "agent:a1", Text: "Looks good."}); err != nil {
		t.Fatal(err)
	}
	_, out = f.call(t, secret, "tasks/get", map[string]any{"id": taskID})
	result, _ = out["result"].(map[string]any)
	status, _ := result["status"].(map[string]any)
	artifacts, _ := result["artifacts"].([]any)
	if status["state"] != core.A2AStateCompleted || len(artifacts) != 1 || !strings.Contains(string(asJSON(t, artifacts)), "Looks good.") {
		t.Fatalf("task = %+v", out)
	}
	if _, out = f.call(t, secret, "tasks/cancel", map[string]any{"id": taskID}); out["error"].(map[string]any)["code"].(float64) != a2aTaskNotCancelable {
		t.Fatalf("cancel a completed task = %+v", out)
	}

	// A blocking send returns once the agent answers.
	done := make(chan map[string]any, 1)
	go func() {
		_, out := f.call(t, secret, "message/send", map[string]any{
			"message": map[string]any{"role": "user", "messageId": "m2", "parts": []any{map[string]any{"kind": "text", "text": "And PR 13?"}}},
		})
		done <- out
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		tasks, _ := f.st.ListA2ATasks(ctx, key.ID, 10)
		if len(tasks) == 2 && tasks[1].State == core.A2AStateWorking {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second task never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := agents.ReceiveMail(ctx, key.ID, core.MailMessage{ID: "mail_r2", From: "agent:a1", Text: "Also fine."}); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-done:
		if out["result"].(map[string]any)["status"].(map[string]any)["state"] != core.A2AStateCompleted {
			t.Fatalf("blocking send = %+v", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a blocking send did not return after the answer")
	}

	if err := f.gateway.RevokeKey(ctx, *f.card, key.ID); err != nil {
		t.Fatal(err)
	}
	if contact, _ := f.st.GetMailContact(ctx, "agent:a1", key.Address()); contact != nil {
		t.Fatalf("a revoked key keeps its contact: %+v", contact)
	}
	if status, _ := f.call(t, secret, "tasks/get", map[string]any{"id": taskID}); status != http.StatusUnauthorized {
		t.Fatalf("a revoked key: %d", status)
	}
}

func TestARefusedRequestIsARejectedTask(t *testing.T) {
	f := newA2AFixture(t)
	_, secret, err := f.gateway.IssueKey(context.Background(), *f.card, "Acme bot", core.GrantDelegate, "")
	if err != nil {
		t.Fatal(err)
	}
	f.mail.refuse = "the conversation is paused"
	_, out := f.call(t, secret, "message/send", map[string]any{
		"message": map[string]any{"role": "user", "messageId": "m1", "parts": []any{map[string]any{"kind": "text", "text": "Hi"}}},
	})
	status := out["result"].(map[string]any)["status"].(map[string]any)
	if status["state"] != core.A2AStateRejected || !strings.Contains(string(asJSON(t, status)), "paused") {
		t.Fatalf("send = %+v", out)
	}
	if _, out := f.call(t, secret, "message/stream", map[string]any{}); out["error"].(map[string]any)["code"].(float64) != a2aUnsupportedOp {
		t.Fatalf("stream = %+v", out)
	}
	if _, out := f.call(t, secret, "message/send", map[string]any{"message": map[string]any{"role": "user", "parts": []any{map[string]any{"kind": "file"}}}}); out["error"].(map[string]any)["code"].(float64) != a2aContentNotSupported {
		t.Fatalf("file = %+v", out)
	}
}

func asJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
