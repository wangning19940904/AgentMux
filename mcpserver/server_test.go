package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeBackend accepts one token and records what the tools asked of it.
type fakeBackend struct {
	mu       sync.Mutex
	token    string
	caller   Caller
	starts   []DispatchStart
	asks     []AskCall
	answerAt int
}

func (f *fakeBackend) Caller(_ context.Context, token string) (Caller, error) {
	if token != f.token {
		return Caller{}, Refusal{Status: http.StatusUnauthorized, Message: "the token is not this Ticket's"}
	}
	return f.caller, nil
}

func (f *fakeBackend) Roster(context.Context, string) (any, error) {
	return map[string]any{"workers": []string{"auto:codex"}}, nil
}

func (f *fakeBackend) DispatchStart(_ context.Context, _ string, start DispatchStart) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, start)
	return map[string]any{"id": "hlp_1", "status": "running"}, nil
}

func (f *fakeBackend) DispatchRead(_ context.Context, _, id string, _ int) (any, error) {
	if id != "hlp_1" {
		return nil, Refusal{Status: http.StatusNotFound, Message: "this Ticket has no helper " + id}
	}
	return map[string]any{"id": id, "status": "done", "result": "found it"}, nil
}

func (f *fakeBackend) Ask(_ context.Context, _ string, call AskCall) (AskState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, call)
	status := "waiting"
	if len(f.asks) >= f.answerAt {
		status = "answered"
	}
	return AskState{ID: "ask_1", Status: status, Result: map[string]any{"id": "ask_1", "status": status}}, nil
}

func (f *fakeBackend) Post(_ context.Context, _, to, _ string) (any, error) {
	return map[string]any{"to": to, "sent": true}, nil
}

func newFake(dispatch bool) *fakeBackend {
	return &fakeBackend{token: "amd1..tkt_a.secret", caller: Caller{TicketID: "tkt_a", AgentName: "sa", Dispatch: dispatch}, answerAt: 2}
}

func newTestHandler(t *testing.T, backend Backend) *Handler {
	t.Helper()
	handler, err := New(Options{Backend: backend, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

// rpc posts one JSON-RPC request from the loopback address.
func rpc(t *testing.T, handler http.Handler, token, method string, params any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	request := httptest.NewRequest(http.MethodPost, Path, bytes.NewReader(body))
	request.RemoteAddr = "127.0.0.1:50000"
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	var decoded map[string]any
	_ = json.Unmarshal(recorder.Body.Bytes(), &decoded)
	return recorder, decoded
}

func toolResult(t *testing.T, response map[string]any) (map[string]any, bool) {
	t.Helper()
	result, ok := response["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in %v", response)
	}
	isError, _ := result["isError"].(bool)
	return result, isError
}

// sampleArguments builds the smallest valid arguments from a tool's schema.
func sampleArguments(schema *Schema) map[string]any {
	args := map[string]any{}
	for _, name := range schema.Required {
		property := schema.Properties[name]
		switch property.Type {
		case "string":
			args[name] = "x"
		case "integer":
			args[name] = *property.Minimum
		}
	}
	return args
}

func TestEveryToolHasAnAccessClass(t *testing.T) {
	served := map[string]bool{}
	for _, tool := range tools() {
		served[tool.name] = true
		access, ok := toolAccess[tool.name]
		if !ok {
			t.Errorf("tool %s is served without an access class in toolAccess", tool.name)
			continue
		}
		if !knownAccess(access) {
			t.Errorf("tool %s has unknown access class %q", tool.name, access)
		}
	}
	for name := range toolAccess {
		if !served[name] {
			t.Errorf("toolAccess declares %s, which no tool is", name)
		}
	}
	if _, err := newToolset(tools()); err != nil {
		t.Fatal(err)
	}
	undeclared := append(tools(), tool{name: "agentmux_undeclared", description: "x", input: object(nil, map[string]*Schema{}),
		handle: func(context.Context, Backend, call) (any, error) { return nil, nil }})
	if _, err := newToolset(undeclared); err == nil || !strings.Contains(err.Error(), "no access class") {
		t.Fatalf("a tool without an access class was accepted: %v", err)
	}
}

func TestStartsWorkToolsNarrowTheApprovalMode(t *testing.T) {
	backend := newFake(true)
	handler := newTestHandler(t, backend)
	starting := 0
	for _, tool := range tools() {
		if toolAccess[tool.name] != AccessStartsWork {
			continue
		}
		starting++
		before := len(backend.starts)
		_, response := rpc(t, handler, backend.token, "tools/call", map[string]any{"name": tool.name, "arguments": sampleArguments(tool.input)})
		if _, isError := toolResult(t, response); isError {
			t.Fatalf("%s failed: %v", tool.name, response)
		}
		if len(backend.starts) != before+1 {
			t.Fatalf("%s started nothing", tool.name)
		}
		if !backend.starts[len(backend.starts)-1].WithinCallerApproval {
			t.Errorf("%s starts work without holding it to the caller's approval mode", tool.name)
		}
	}
	if starting == 0 {
		t.Fatal("no tool starts work; the test checks nothing")
	}
}

func TestStartsWorkToolsNeedAnAgentThatAllowsDispatch(t *testing.T) {
	backend := newFake(false)
	handler := newTestHandler(t, backend)
	_, response := rpc(t, handler, backend.token, "tools/list", map[string]any{})
	listed := listedTools(t, response)
	for name, access := range toolAccess {
		if access == AccessStartsWork && slices.Contains(listed, name) {
			t.Errorf("%s is listed for an agent without dispatch", name)
		}
		if access != AccessStartsWork && !slices.Contains(listed, name) {
			t.Errorf("%s is missing from the list", name)
		}
	}
	_, response = rpc(t, handler, backend.token, "tools/call", map[string]any{"name": toolDispatchStart, "arguments": map[string]any{"worker": "auto:codex", "instructions": "x"}})
	if result, isError := toolResult(t, response); !isError || !strings.Contains(textOf(result), "does not let its workers start helpers") {
		t.Fatalf("dispatch without permission: %v", response)
	}
	if len(backend.starts) != 0 {
		t.Fatal("the backend was reached")
	}
}

func listedTools(t *testing.T, response map[string]any) []string {
	t.Helper()
	result, _ := response["result"].(map[string]any)
	list, _ := result["tools"].([]any)
	var names []string
	for _, entry := range list {
		tool, _ := entry.(map[string]any)
		name, _ := tool["name"].(string)
		names = append(names, name)
		schema, _ := tool["inputSchema"].(map[string]any)
		if schema["type"] != "object" || schema["additionalProperties"] != false {
			t.Errorf("%s advertises schema %v", name, schema)
		}
	}
	return names
}

func textOf(result map[string]any) string {
	content, _ := result["content"].([]any)
	if len(content) == 0 {
		return ""
	}
	first, _ := content[0].(map[string]any)
	text, _ := first["text"].(string)
	return text
}

func TestArgumentsAreCheckedAgainstTheSchema(t *testing.T) {
	backend := newFake(true)
	handler := newTestHandler(t, backend)
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"worker": "auto:codex"}, "instructions is required"},
		{map[string]any{"worker": "auto:codex", "instructions": ""}, "instructions must not be empty"},
		{map[string]any{"worker": 3, "instructions": "x"}, "worker must be a string"},
		{map[string]any{"worker": "auto:codex", "instructions": "x", "approval_mode": "yolo"}, "approval_mode is not an argument"},
		{map[string]any{"worker": "auto:codex", "instructions": strings.Repeat("é", maxInstructions+1)}, "longer than 20000 characters"},
	}
	for _, c := range cases {
		_, response := rpc(t, handler, backend.token, "tools/call", map[string]any{"name": toolDispatchStart, "arguments": c.args})
		result, isError := toolResult(t, response)
		if !isError || !strings.Contains(textOf(result), c.want) {
			t.Errorf("%v: %v, want %q", c.args, result, c.want)
		}
	}
	_, response := rpc(t, handler, backend.token, "tools/call", map[string]any{"name": toolDispatchRead, "arguments": map[string]any{"id": "hlp_1", "wait_seconds": 31}})
	if result, isError := toolResult(t, response); !isError || !strings.Contains(textOf(result), "at most 30") {
		t.Errorf("wait over the limit: %v", result)
	}
	_, response = rpc(t, handler, backend.token, "tools/call", map[string]any{"name": toolDispatchRead, "arguments": map[string]any{"id": "hlp_1", "wait_seconds": 1.5}})
	if result, isError := toolResult(t, response); !isError || !strings.Contains(textOf(result), "whole number") {
		t.Errorf("fractional wait: %v", result)
	}
	if len(backend.starts) != 0 {
		t.Fatal("an invalid call reached the backend")
	}
}

func TestAskWaitsWithinTheCall(t *testing.T) {
	backend := newFake(true)
	handler := newTestHandler(t, backend)
	_, response := rpc(t, handler, backend.token, "tools/call", map[string]any{"name": toolAsk, "arguments": map[string]any{"question": "which one?", "wait_seconds": 5}})
	result, isError := toolResult(t, response)
	if isError || !strings.Contains(textOf(result), `"answered"`) {
		t.Fatalf("ask = %v", result)
	}
	if len(backend.asks) != 2 || backend.asks[0].Question != "which one?" || backend.asks[1].ID != "ask_1" || backend.asks[1].PollSeconds < 1 || backend.asks[1].PollSeconds > 30 {
		t.Fatalf("asks = %+v", backend.asks)
	}
	// With no time to wait, the call answers with the question still waiting.
	backend.asks, backend.answerAt = nil, 99
	_, response = rpc(t, handler, backend.token, "tools/call", map[string]any{"name": toolAskRead, "arguments": map[string]any{"id": "ask_1", "wait_seconds": 0}})
	if result, _ := toolResult(t, response); !strings.Contains(textOf(result), `"waiting"`) || len(backend.asks) != 1 {
		t.Fatalf("read without waiting = %v, %+v", result, backend.asks)
	}
}

func TestTransportRefusals(t *testing.T) {
	backend := newFake(true)
	handler := newTestHandler(t, backend)

	recorder, response := rpc(t, handler, "", "tools/list", nil)
	if recorder.Code != http.StatusUnauthorized || recorder.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("no token: %d %v", recorder.Code, response)
	}
	recorder, _ = rpc(t, handler, "amd1..tkt_a.wrong", "initialize", map[string]any{})
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", recorder.Code)
	}

	send := func(mutate func(*http.Request)) int {
		request := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		request.RemoteAddr = "127.0.0.1:50000"
		request.Header.Set("Authorization", "Bearer "+backend.token)
		mutate(request)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder.Code
	}
	if code := send(func(*http.Request) {}); code != http.StatusOK {
		t.Fatalf("ping = %d", code)
	}
	if code := send(func(r *http.Request) { r.RemoteAddr = "192.168.1.20:50000" }); code != http.StatusForbidden {
		t.Fatalf("from the network = %d", code)
	}
	if code := send(func(r *http.Request) { r.Header.Set("X-AgentMux-Hub-Link", "1") }); code != http.StatusForbidden {
		t.Fatalf("through the hub link = %d", code)
	}
	if code := send(func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }); code != http.StatusForbidden {
		t.Fatalf("from a web page = %d", code)
	}
	if code := send(func(r *http.Request) { r.Method = http.MethodGet }); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET = %d", code)
	}
	notification := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	notification.RemoteAddr = "[::1]:50000"
	notification.Header.Set("Authorization", "Bearer "+backend.token)
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, notification)
	if recorder.Code != http.StatusAccepted || recorder.Body.Len() != 0 {
		t.Fatalf("notification = %d %q", recorder.Code, recorder.Body.String())
	}
}

func TestInitializeNegotiatesTheProtocol(t *testing.T) {
	backend := newFake(true)
	handler := newTestHandler(t, backend)
	for requested, want := range map[string]string{"2025-03-26": "2025-03-26", "2099-01-01": protocolVersions[0]} {
		_, response := rpc(t, handler, backend.token, "initialize", map[string]any{"protocolVersion": requested, "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "test"}})
		result, _ := response["result"].(map[string]any)
		if result["protocolVersion"] != want {
			t.Errorf("asked %s, got %v", requested, result["protocolVersion"])
		}
		capabilities, _ := result["capabilities"].(map[string]any)
		if _, ok := capabilities["tools"]; !ok {
			t.Errorf("no tools capability: %v", result)
		}
	}
	_, response := rpc(t, handler, backend.token, "resources/list", nil)
	if failure, _ := response["error"].(map[string]any); failure["code"] != float64(codeMethodNotFound) {
		t.Fatalf("unknown method: %v", response)
	}
	_, response = rpc(t, handler, backend.token, "tools/call", map[string]any{"name": "agentmux_nothing"})
	if failure, _ := response["error"].(map[string]any); failure["code"] != float64(codeInvalidParams) {
		t.Fatalf("unknown tool: %v", response)
	}
}
