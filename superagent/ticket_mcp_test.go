package superagent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/mcpserver"
)

// turnMCPSeen records the MCP servers each worker turn was given, by
// conversation.
type turnMCPSeen struct {
	mu             sync.Mutex
	byConversation map[string][]core.TurnMCPServer
}

func (s *turnMCPSeen) get(conversation string) []core.TurnMCPServer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byConversation[conversation]
}

// withTicketMCPHarness gives the "local" worker's Agent the MCP selection and
// records what each turn's context carries. The parent waits at its gate so a
// helper can run during its turn.
func withTicketMCPHarness(t *testing.T, selection []string) (*harness, *dispatchGates, *turnMCPSeen) {
	h := newHarness(t)
	h.service.mcp = mcpStub{servers: []core.MCPServer{
		{Name: "other", Transport: "http", URL: "http://127.0.0.1:1/other", Enabled: true},
		mcpserver.BuiltIn("127.0.0.1:8765"),
	}}
	if err := h.store.UpsertAgentInstance(context.Background(), &core.AgentInstance{ID: "coder", RuntimeID: "codex", MCPServers: selection}); err != nil {
		t.Fatal(err)
	}
	gates := h.withDispatch()
	seen := &turnMCPSeen{byConversation: map[string][]core.TurnMCPServer{}}
	gatedRun := h.workers.run
	h.workers.run = func(ctx context.Context, call workerCall) (string, error) {
		seen.mu.Lock()
		seen.byConversation[call.conv] = core.TurnMCPServersFrom(ctx)
		seen.mu.Unlock()
		return gatedRun(ctx, call)
	}
	return h, gates, seen
}

func TestTicketTurnCarriesItsTokenForTheAgentMuxMCPServer(t *testing.T) {
	h, gates, seen := withTicketMCPHarness(t, []string{"agentmux"})
	h.ingest("alice", "github:o/r#1", "fix it", true)
	ticket := h.waitRunning()
	token := h.ticketToken(ticket)

	got := seen.get(ticket.ConversationID)
	if len(got) != 1 || got[0].Server.Name != "agentmux" || got[0].Token != token || got[0].Server.BearerTokenEnv != mcpserver.TokenEnv {
		t.Fatalf("Ticket turn MCP servers = %+v", got)
	}

	// A helper's turn, on the same worker, is given no token.
	started, err := h.startHelper(token, "local")
	if err != nil {
		t.Fatal(err)
	}
	h.waitHelperCall(started.ID)
	if helper := seen.get("superagent-" + started.ID); len(helper) != 0 {
		t.Fatalf("helper turn MCP servers = %+v", helper)
	}
	gates.open(gates.helper)
	gates.open(gates.parent)
	h.settle()

	// A finished Ticket keeps its token for a later turn; a stopped one,
	// which never runs again, loses it.
	if h.service.ticketToken(h.ticket(ticket.ID)) != token {
		t.Fatal("a finished Ticket lost its token")
	}
	_ = h.service.StopTicket(context.Background(), ticket.ID)
	if _, ok := h.service.ticketTokens.Load(ticket.ID); ok {
		t.Fatal("a stopped Ticket's token is still kept")
	}
}

func TestTicketTurnWithoutTheSelectionGetsNoToken(t *testing.T) {
	h, gates, seen := withTicketMCPHarness(t, []string{"other"})
	h.ingest("alice", "github:o/r#1", "fix it", true)
	ticket := h.waitRunning()
	if got := seen.get(ticket.ConversationID); len(got) != 0 {
		t.Fatalf("Ticket turn MCP servers = %+v", got)
	}
	gates.open(gates.parent)
	h.settle()
}

// waitHelperCall waits until the helper's turn reached its worker.
func (h *harness) waitHelperCall(helperID string) {
	h.t.Helper()
	for range 2000 {
		for _, call := range h.workerCalls() {
			if strings.HasSuffix(call.conv, helperID) {
				return
			}
		}
		h.service.Pass(context.Background())
	}
	h.t.Fatalf("helper %s never ran", helperID)
}
