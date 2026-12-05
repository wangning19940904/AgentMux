package core

import (
	"context"
	"strings"
)

// TurnMCPServer is a managed MCP server whose bearer token the caller of a
// turn holds, such as AgentMux's own server and a Ticket's token. The token
// lives only in memory and reaches the agent's MCP client for the turns
// started with the context: Claude Code reads it from the process
// environment (Server.BearerTokenEnv), and Codex gets it as a header in its
// thread's configuration. It is never written into a file.
type TurnMCPServer struct {
	// Server is the definition, as the Agent selected it.
	Server MCPServer
	Token  string
}

type turnMCPKey struct{}

// WithTurnMCPServers returns ctx carrying servers for the agent turns started
// with it. Servers without a token or a name are left out.
func WithTurnMCPServers(ctx context.Context, servers ...TurnMCPServer) context.Context {
	kept := make([]TurnMCPServer, 0, len(servers))
	for _, server := range servers {
		if strings.TrimSpace(server.Token) != "" && strings.TrimSpace(server.Server.Name) != "" {
			kept = append(kept, server)
		}
	}
	if len(kept) == 0 {
		return ctx
	}
	return context.WithValue(ctx, turnMCPKey{}, kept)
}

// TurnMCPServersFrom returns the servers WithTurnMCPServers set, if any.
func TurnMCPServersFrom(ctx context.Context) []TurnMCPServer {
	if ctx == nil {
		return nil
	}
	servers, _ := ctx.Value(turnMCPKey{}).([]TurnMCPServer)
	return servers
}

// TurnMCPEnv is the environment ctx's turn adds to an agent process that
// reads MCP tokens from its environment: NAME=token for each server that
// names its variable.
func TurnMCPEnv(ctx context.Context) []string {
	var env []string
	for _, server := range TurnMCPServersFrom(ctx) {
		if name := strings.TrimSpace(server.Server.BearerTokenEnv); name != "" {
			env = append(env, name+"="+server.Token)
		}
	}
	return env
}

type turnMCPDefinitionsKey struct{}

// WithTurnMCPDefinitions returns ctx carrying MCP servers that the agent
// turns started with it get on top of the ones their Agent selected: the
// servers a Super Agent's brain gave one Ticket. Each is a whole definition,
// with its environment; an agent runtime that can add servers to one turn
// (Claude Code, Codex) does, and the others ignore them. Definitions that
// are turned off or unnamed are left out.
func WithTurnMCPDefinitions(ctx context.Context, servers ...MCPServer) context.Context {
	kept := make([]MCPServer, 0, len(servers))
	for _, server := range servers {
		if server.Enabled && strings.TrimSpace(server.Name) != "" {
			kept = append(kept, server)
		}
	}
	if len(kept) == 0 {
		return ctx
	}
	return context.WithValue(ctx, turnMCPDefinitionsKey{}, kept)
}

// TurnMCPDefinitionsFrom returns the servers WithTurnMCPDefinitions set, if any.
func TurnMCPDefinitionsFrom(ctx context.Context) []MCPServer {
	if ctx == nil {
		return nil
	}
	servers, _ := ctx.Value(turnMCPDefinitionsKey{}).([]MCPServer)
	return servers
}
