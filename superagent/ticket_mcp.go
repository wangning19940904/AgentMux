package superagent

import (
	"context"
	"crypto/subtle"
	"fmt"
	"slices"
	"strings"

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

// withTicketMCP gives a Ticket's turn two things, when its worker is an Agent
// on this machine: its token for the MCP servers that take one, where the
// Agent selects such a server; and the MCP servers its brain gave the Ticket
// (ticketMCPDefinitions). A worker on another machine gets neither: its
// daemon runs the turn with the servers its own Agent selects.
func (s *Service) withTicketMCP(ctx context.Context, ticket core.SuperAgentTicket) context.Context {
	if ticket.Worker.HostID != "" || ticket.Worker.AgentID == "" || s.mcp == nil {
		return ctx
	}
	ctx = core.WithTurnMCPDefinitions(ctx, s.ticketMCPDefinitions(ctx, ticket)...)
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

// A brain can give a Ticket's worker MCP servers for that Ticket alone, with
// "mcp_servers" on its accept. It can give only what it holds itself: the
// registered servers the operator selected on its router agent. So nothing an
// event says reaches a server the operator did not hand this agent, and
// taking a server away from the router takes it away from its Tickets' next
// turns. AgentMux's own server is left out: it takes a Ticket's token, and a
// worker gets it through its Agent.

// maxTicketMCP is how many MCP servers one Ticket may be given.
const maxTicketMCP = 8

const workerMCPNote = "MCP SERVERS FOR THIS TICKET (the router added them to your tools for this work; use them where it helps):"

// assignableMCP are the servers the agent's brain may give a worker.
func (s *Service) assignableMCP(ctx context.Context, agent core.SuperAgent) []core.MCPServer {
	if s.mcp == nil || agent.RouterAgentID == "" {
		return nil
	}
	router, err := s.store.GetAgentInstance(ctx, agent.RouterAgentID)
	if err != nil || router == nil || len(router.MCPServers) == 0 {
		return nil
	}
	definitions, err := s.mcp.List(ctx)
	if err != nil {
		s.log.Warn("mcp definitions unavailable", "super_agent", agent.ID, "err", err)
		return nil
	}
	var out []core.MCPServer
	for _, definition := range definitions {
		if definition.Enabled && definition.BearerTokenEnv != mcpserver.TokenEnv && slices.Contains(router.MCPServers, definition.Name) {
			out = append(out, definition)
		}
	}
	return out
}

func (s *Service) assignableMCPNames(ctx context.Context, agent core.SuperAgent) []string {
	var names []string
	for _, server := range s.assignableMCP(ctx, agent) {
		names = append(names, server.Name)
	}
	slices.Sort(names)
	return names
}

// cleanNames trims names and drops empty and repeated ones.
func cleanNames(names []string) []string {
	var out []string
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// checkTicketMCP refuses an accept whose mcp_servers its worker would not
// get, before anything is carried out, so the brain can choose again instead
// of starting work without a tool it counted on.
func (s *Service) checkTicketMCP(ctx context.Context, agent core.SuperAgent, names []string, place workerPlace) error {
	names = cleanNames(names)
	if len(names) == 0 {
		return nil
	}
	if len(names) > maxTicketMCP {
		return fmt.Errorf("a ticket takes at most %d mcp_servers", maxTicketMCP)
	}
	allowed := s.assignableMCPNames(ctx, agent)
	for _, name := range names {
		if !slices.Contains(allowed, name) {
			if len(allowed) == 0 {
				return fmt.Errorf("you have no MCP servers to give a worker, so drop mcp_servers %q: the operator selects them on this agent's router", name)
			}
			return fmt.Errorf("mcp server %q is not one you can give a worker; those are: %s", name, strings.Join(allowed, ", "))
		}
	}
	if place.HostID != "" {
		return fmt.Errorf("worker %q runs on another machine, and mcp_servers reach only workers on this machine: choose a local worker, or drop mcp_servers", place.WorkerID)
	}
	if place.Runtime != "" && !routerMCPSupported(place.Runtime) {
		return fmt.Errorf("a %s worker cannot be given mcp_servers: choose a Claude Code or Codex worker, or drop mcp_servers", place.Runtime)
	}
	return nil
}

// ticketMCPDefinitions are the servers a Ticket was given that its brain may
// still give, as the registry defines them now.
func (s *Service) ticketMCPDefinitions(ctx context.Context, ticket core.SuperAgentTicket) []core.MCPServer {
	if len(ticket.MCPServers) == 0 {
		return nil
	}
	agent, err := s.store.GetSuperAgent(ctx, ticket.SuperAgentID)
	if err != nil || agent == nil {
		return nil
	}
	var out []core.MCPServer
	for _, definition := range s.assignableMCP(ctx, *agent) {
		if slices.Contains(ticket.MCPServers, definition.Name) {
			out = append(out, definition)
		}
	}
	if len(out) < len(ticket.MCPServers) {
		s.log.Warn("a ticket's turn runs without some of its MCP servers: they are no longer registered, turned on or the router's", "ticket", ticket.ID, "given", strings.Join(ticket.MCPServers, ", "))
	}
	return out
}
