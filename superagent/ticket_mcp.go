package superagent

import (
	"context"
	"crypto/subtle"
	"slices"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/mcpserver"
)

// A Ticket's worker reaches AgentMux's own MCP server (mcpserver/) with the
// Ticket's dispatch token. The store keeps only the token's hash, so the
// token itself is kept here, in memory, from offerDispatch on: after a
// restart a Ticket's turns run without the server, and its worker still has
// the commands its brief names. Nothing writes the token into a file.

// ticketToken is the Ticket's dispatch token while this process knows it.
func (s *Service) ticketToken(ticket core.SuperAgentTicket) string {
	value, ok := s.ticketTokens.Load(ticket.ID)
	token, _ := value.(string)
	if !ok || token == "" || ticket.DispatchKey == "" ||
		subtle.ConstantTimeCompare([]byte(ticket.DispatchKey), []byte(dispatchKey(token))) != 1 {
		return ""
	}
	return token
}

// withTicketMCP gives a Ticket's turn its token for the MCP servers that take
// one, when the worker is an Agent on this machine that selects such a
// server. Other turns, workers on other machines and Agents that select none
// get nothing; a worker never gets a server its Agent did not select.
func (s *Service) withTicketMCP(ctx context.Context, ticket core.SuperAgentTicket) context.Context {
	if ticket.Worker.HostID != "" || ticket.Worker.AgentID == "" || s.mcp == nil {
		return ctx
	}
	token := s.ticketToken(ticket)
	if token == "" {
		return ctx
	}
	instance, err := s.store.GetAgentInstance(ctx, ticket.Worker.AgentID)
	if err != nil || instance == nil || len(instance.MCPServers) == 0 {
		return ctx
	}
	definitions, err := s.mcp.List(ctx)
	if err != nil {
		s.log.Warn("mcp definitions unavailable for a ticket turn", "ticket", ticket.ID, "err", err)
		return ctx
	}
	var servers []core.TurnMCPServer
	for _, definition := range definitions {
		if definition.Enabled && definition.BearerTokenEnv == mcpserver.TokenEnv && slices.Contains(instance.MCPServers, definition.Name) {
			servers = append(servers, core.TurnMCPServer{Server: definition, Token: token})
		}
	}
	return core.WithTurnMCPServers(ctx, servers...)
}
