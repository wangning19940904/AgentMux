package superagent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/mcpserver"
)

// mcpClient speaks MCP's streamable HTTP transport to the server, as an
// agent CLI would.
type mcpClient struct {
	t     *testing.T
	url   string
	token string
	next  int
}

func (c *mcpClient) post(method string, params any) (int, map[string]any) {
	c.t.Helper()
	c.next++
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params})
	request, err := http.NewRequest(http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", "2025-06-18")
	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		c.t.Fatal(err)
	}
	defer response.Body.Close()
	var decoded map[string]any
	_ = json.NewDecoder(response.Body).Decode(&decoded)
	return response.StatusCode, decoded
}

// call runs a tool and returns its text and whether it failed.
func (c *mcpClient) call(name string, args map[string]any) (string, bool) {
	c.t.Helper()
	status, response := c.post("tools/call", map[string]any{"name": name, "arguments": args})
	if status != http.StatusOK {
		c.t.Fatalf("%s: HTTP %d %v", name, status, response)
	}
	result, ok := response["result"].(map[string]any)
	if !ok {
		c.t.Fatalf("%s: no result in %v", name, response)
	}
	content, _ := result["content"].([]any)
	first, _ := content[0].(map[string]any)
	text, _ := first["text"].(string)
	isError, _ := result["isError"].(bool)
	return text, isError
}

// structured runs a tool that must succeed and decodes its answer.
func (c *mcpClient) structured(name string, args map[string]any, out any) {
	c.t.Helper()
	text, isError := c.call(name, args)
	if isError {
		c.t.Fatalf("%s failed: %s", name, text)
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		c.t.Fatalf("%s: %v in %s", name, err, text)
	}
}

func (c *mcpClient) refused(method string) string {
	c.t.Helper()
	status, response := c.post(method, map[string]any{})
	if status != http.StatusUnauthorized {
		c.t.Fatalf("%s with token %q: HTTP %d %v", method, c.token, status, response)
	}
	failure, _ := response["error"].(map[string]any)
	message, _ := failure["message"].(string)
	return message
}

// twoRunning runs passes until two Tickets run, and returns them.
func (h *harness) twoRunning() (core.SuperAgentTicket, core.SuperAgentTicket) {
	h.t.Helper()
	for range 3000 {
		h.service.Pass(context.Background())
		running, _ := h.store.ListSuperAgentTicketsByStatus(context.Background(), core.SuperAgentTicketRunning)
		h.service.mu.Lock()
		turns := len(h.service.running)
		h.service.mu.Unlock()
		if len(running) == 2 && turns == 2 {
			slices.SortFunc(running, func(a, b core.SuperAgentTicket) int { return strings.Compare(a.ThreadKey, b.ThreadKey) })
			return running[0], running[1]
		}
		time.Sleep(time.Millisecond)
	}
	h.t.Fatal("two Tickets never ran at once")
	return core.SuperAgentTicket{}, core.SuperAgentTicket{}
}

// The MCP server end to end, on the real service: a worker authenticates
// with its Ticket's token, lists the tools and calls each one, and is
// refused with a wrong token, another Ticket's, and its own once its turn
// ended.
func TestMCPServerActsForTheTicketItsTokenNames(t *testing.T) {
	h := newHarness(t)
	gates := h.withDispatch()
	h.withModes()
	box := h.withMailbox(
		core.MailParty{Address: "agent:reviewer", Kind: core.MailPartyAgent, Name: "Reviewer", Online: true},
		core.MailParty{Address: "person:alice", Kind: core.MailPartyPerson, Name: "Alice"},
	)
	h.agent.MaxConcurrency = 2
	if err := h.store.UpsertSuperAgent(context.Background(), h.agent); err != nil {
		t.Fatal(err)
	}
	h.router.answer = func(req core.InvocationRequest) (string, error) {
		if isWorkerAsk(req.Input) {
			return "Use option B: the team chose it last week.", nil
		}
		return acceptAnswer("editor"), nil
	}
	handler, err := mcpserver.New(mcpserver.Options{Backend: h.service.MCPBackend(), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()

	h.ingest("alice", "github:o/r#1", "fix it", true)
	h.ingest("alice", "github:o/r#2", "and this", true)
	first, second := h.twoRunning()
	firstToken, secondToken := h.ticketToken(first), h.ticketToken(second)
	client := &mcpClient{t: t, url: server.URL + mcpserver.Path, token: firstToken}

	// Initialize and list.
	status, response := client.post("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "test", "version": "1"}})
	if result, _ := response["result"].(map[string]any); status != http.StatusOK || result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize: %d %v", status, response)
	}
	_, response = client.post("tools/list", map[string]any{})
	result, _ := response["result"].(map[string]any)
	var names []string
	for _, entry := range result["tools"].([]any) {
		names = append(names, entry.(map[string]any)["name"].(string))
	}
	want := []string{"agentmux_roster", "agentmux_dispatch_start", "agentmux_dispatch_read", "agentmux_ask", "agentmux_ask_read", "agentmux_post"}
	if !slices.Equal(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}

	// The roster names the caller and what it may involve.
	var roster TicketRoster
	client.structured("agentmux_roster", nil, &roster)
	if roster.Caller.TicketID != first.ID || roster.Caller.WorkerID != "editor" || roster.Caller.ApprovalMode != core.ApprovalModeAutoEdit {
		t.Fatalf("caller = %+v", roster.Caller)
	}
	within := map[string]bool{}
	for _, worker := range roster.Workers {
		within[worker.ID] = worker.WithinCaller
	}
	if !within["planner"] || !within["editor"] || within["yolo"] || within["auto:codex"] || len(roster.Contacts) != 2 {
		t.Fatalf("roster = %+v", roster)
	}

	// Start a helper within the caller's mode, and be refused a broader one.
	var helper DispatchResult
	client.structured("agentmux_dispatch_start", map[string]any{"worker": "planner", "title": "look it up", "instructions": "find the config file"}, &helper)
	if !strings.HasPrefix(helper.ID, helperIDPrefix) || helper.Status != core.SuperAgentHelperRunning || helper.WorkerID != "planner" {
		t.Fatalf("helper = %+v", helper)
	}
	if text, isError := client.call("agentmux_dispatch_start", map[string]any{"worker": "yolo", "instructions": "delete the build"}); !isError || !strings.Contains(text, "approval mode yolo") {
		t.Fatalf("broader helper: %s", text)
	}
	if text, isError := client.call("agentmux_dispatch_start", map[string]any{"worker": "nobody", "instructions": "x"}); !isError || !strings.Contains(text, "not on the roster") {
		t.Fatalf("worker off the roster: %s", text)
	}
	gates.open(gates.helper)
	var read DispatchResult
	client.structured("agentmux_dispatch_read", map[string]any{"id": helper.ID, "wait_seconds": 5}, &read)
	if read.Status != core.SuperAgentHelperDone || read.Result != "helper found it" {
		t.Fatalf("read = %+v", read)
	}

	// Ask the router: the call returns while the question waits, and a read
	// returns the answer once the router gave it.
	var asked WorkerAskResult
	client.structured("agentmux_ask", map[string]any{"question": "A or B?", "wait_seconds": 0}, &asked)
	if asked.Status != core.SuperAgentWorkerAskWaiting || !strings.HasPrefix(asked.ID, workerAskPrefix) {
		t.Fatalf("asked = %+v", asked)
	}
	h.passUntil(func() bool {
		for _, event := range h.askEvents() {
			if strings.HasSuffix(event.DedupeKey, asked.ID) && event.Disposition != core.SuperAgentDispositionPending {
				return true
			}
		}
		return false
	})
	var answered WorkerAskResult
	client.structured("agentmux_ask_read", map[string]any{"id": asked.ID, "wait_seconds": 5}, &answered)
	if answered.Status != core.SuperAgentWorkerAskAnswered || !strings.Contains(answered.Answer, "option B") {
		t.Fatalf("answered = %+v", answered)
	}

	// Post to a contact; other addresses are refused by the same rules the
	// brain's post action follows.
	var posted TicketPostResult
	client.structured("agentmux_post", map[string]any{"to": "agent:reviewer", "text": "Please review PR 12 in o/r."}, &posted)
	if sent := box.all(); !posted.Sent || len(sent) != 1 || sent[0].from != "agent:"+h.agent.ID || sent[0].to != "agent:reviewer" {
		t.Fatalf("posted = %+v, sent = %+v", posted, sent)
	}
	for _, to := range []string{"agent:stranger", "chat:oc_elsewhere", "github:o/r#1"} {
		if text, isError := client.call("agentmux_post", map[string]any{"to": to, "text": "hi"}); !isError {
			t.Fatalf("post to %s was sent: %s", to, text)
		}
	}
	if len(box.all()) != 1 {
		t.Fatal("a refused post was sent")
	}

	// Another Ticket's token acts for that Ticket only.
	other := &mcpClient{t: t, url: client.url, token: secondToken}
	var otherRoster TicketRoster
	other.structured("agentmux_roster", nil, &otherRoster)
	if otherRoster.Caller.TicketID != second.ID {
		t.Fatalf("the second token acts for %s", otherRoster.Caller.TicketID)
	}
	if text, isError := other.call("agentmux_dispatch_read", map[string]any{"id": helper.ID}); !isError || !strings.Contains(text, "has no helper") {
		t.Fatalf("read another Ticket's helper: %s", text)
	}
	if text, isError := other.call("agentmux_ask_read", map[string]any{"id": asked.ID, "wait_seconds": 0}); !isError {
		t.Fatalf("read another Ticket's question: %s", text)
	}

	// Wrong tokens never reach a tool.
	for _, token := range []string{"", "nonsense", strings.Replace(firstToken, first.ID, second.ID, 1), firstToken + "x"} {
		wrong := &mcpClient{t: t, url: client.url, token: token}
		wrong.refused("tools/list")
	}

	// Once the turns end, the tokens no longer work.
	gates.open(gates.parent)
	h.settle()
	if message := client.refused("tools/list"); !strings.Contains(message, "not running") {
		t.Fatalf("expired token: %s", message)
	}
	other.refused("initialize")
}
