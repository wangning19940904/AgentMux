package superagent

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/mcpserver"
)

// registryStub is an MCP registry holding fixed servers.
type registryStub struct{ servers []core.MCPServer }

func (r *registryStub) Name() string                                   { return "stub" }
func (r *registryStub) List(context.Context) ([]core.MCPServer, error) { return r.servers, nil }
func (r *registryStub) Upsert(context.Context, *core.MCPServer) error  { return nil }
func (r *registryStub) Delete(context.Context, string) error           { return nil }

// mcpHarness is a harness whose router holds "search" and "files"; the
// registry also has "private", which the router does not hold, "off", which
// is turned off, and AgentMux's own server.
func mcpHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.service.mcp = &registryStub{servers: []core.MCPServer{
		{Name: "search", Transport: "stdio", Command: "search-mcp", Env: map[string]string{"KEY": "v"}, Enabled: true},
		{Name: "files", Transport: "http", URL: "https://files.example.com/mcp", Enabled: true},
		{Name: "private", Transport: "stdio", Command: "private-mcp", Enabled: true},
		{Name: "off", Transport: "stdio", Command: "off-mcp"},
		{Name: "agentmux", Transport: "http", URL: "http://127.0.0.1/mcp", BearerTokenEnv: mcpserver.TokenEnv, Enabled: true},
	}}
	h.store.mu.Lock()
	router := h.store.local["router"]
	router.MCPServers = []string{"search", "files", "off", "agentmux"}
	h.store.local["router"] = router
	h.store.mu.Unlock()
	return h
}

func TestABrainGivesOnlyTheMCPServersItHolds(t *testing.T) {
	h := mcpHarness(t)
	if got := h.service.assignableMCPNames(context.Background(), h.agent); !slices.Equal(got, []string{"files", "search"}) {
		t.Fatalf("assignable = %v", got)
	}
	var prompt strings.Builder
	writeLibrary(&prompt, nil, []string{"files", "search"})
	if text := prompt.String(); !strings.Contains(text, `"mcp_servers"`) || !strings.Contains(text, `"search"`) || strings.Contains(text, `"skills"`) {
		t.Errorf("a brain with servers and no library is shown:\n%s", text)
	}
}

func TestATicketsTurnsGetItsMCPServers(t *testing.T) {
	h := mcpHarness(t)
	var mu sync.Mutex
	var given [][]core.MCPServer
	var inputs []string
	h.workers.run = func(ctx context.Context, call workerCall) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		given = append(given, core.TurnMCPDefinitionsFrom(ctx))
		inputs = append(inputs, call.input)
		return "done", nil
	}
	h.router.answer = onFirstEvent(actions("On it.", `{"action":"accept","worker_id":"local","title":"Look it up","mcp_servers":["search"," search ",""]}`))
	h.ingest("alice", "github:o/r#1", "look it up", true)
	h.settle()
	mu.Lock()
	defer mu.Unlock()
	if len(given) != 1 || len(given[0]) != 1 || given[0][0].Name != "search" || given[0][0].Env["KEY"] != "v" {
		t.Fatalf("the turn's MCP servers = %+v", given)
	}
	if !strings.Contains(inputs[0], "MCP SERVERS FOR THIS TICKET") || !strings.Contains(inputs[0], "search") {
		t.Errorf("the worker is not told of its servers:\n%s", inputs[0])
	}
	tickets := h.store.allTickets()
	if len(tickets) != 1 || !slices.Equal(tickets[0].MCPServers, []string{"search"}) {
		t.Fatalf("ticket servers = %+v", tickets)
	}

	// A server taken from the router no longer reaches the Ticket's turns.
	h.store.mu.Lock()
	router := h.store.local["router"]
	router.MCPServers = []string{"files"}
	h.store.local["router"] = router
	h.store.mu.Unlock()
	if got := h.service.ticketMCPDefinitions(context.Background(), tickets[0]); len(got) != 0 {
		t.Errorf("a withdrawn server still reaches the ticket: %+v", got)
	}
}

func TestAnAcceptWithMCPServersItsWorkerCannotGetIsSentBack(t *testing.T) {
	for name, tc := range map[string]struct{ action, want string }{
		"not the router's": {`{"action":"accept","worker_id":"local","title":"T","mcp_servers":["private"]}`, `"private" is not one you can give`},
		"turned off":       {`{"action":"accept","worker_id":"local","title":"T","mcp_servers":["off"]}`, `"off" is not one you can give`},
		"own server":       {`{"action":"accept","worker_id":"local","title":"T","mcp_servers":["agentmux"]}`, `"agentmux" is not one you can give`},
		"another machine":  {`{"action":"accept","worker_id":"remote","title":"T","mcp_servers":["search"]}`, "runs on another machine"},
	} {
		t.Run(name, func(t *testing.T) {
			h := mcpHarness(t)
			calls := 0
			h.router.answer = func(req core.InvocationRequest) (string, error) {
				if calls++; calls == 1 {
					return actions("On it.", tc.action)(req)
				}
				return "", nil
			}
			h.ingest("alice", "github:o/r#1", "do it", true)
			h.settle()
			if len(h.store.allTickets()) != 0 {
				t.Fatalf("a ticket started without its server: %+v", h.store.allTickets())
			}
			h.advance(retryDelay + 1)
			h.settle()
			if len(h.router.prompts) < 2 || !strings.Contains(h.router.prompts[1], tc.want) {
				t.Fatalf("the brain was not told why (%q): %d prompts", tc.want, len(h.router.prompts))
			}
			if len(h.store.allTickets()) != 0 {
				t.Fatalf("a ticket started without its server: %+v", h.store.allTickets())
			}
		})
	}
}
