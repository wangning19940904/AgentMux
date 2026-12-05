// Package mcp implements AgentMux MCP Registry: registration, orchestration
// and distribution of Model Context Protocol server configurations. The
// default "store" registry persists server definitions in the PostgreSQL SSOT so
// they can be rendered into per-tool MCP config files.
package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
)

type Repository interface {
	ListMCPServers(context.Context) ([]core.MCPServer, error)
	UpsertMCPServer(context.Context, *core.MCPServer) error
	DeleteMCPServer(context.Context, string) error
}

// Registry implements core.MCPRegistry backed by the store, plus the
// servers AgentMux provides itself.
type Registry struct {
	st      Repository
	builtIn []core.MCPServer
}

var _ core.MCPRegistry = (*Registry)(nil)

// New builds a store-backed MCP registry.
func New(st Repository) *Registry { return &Registry{st: st} }

// Name returns the registry id.
func (r *Registry) Name() string { return "store" }

// AddBuiltIn lists servers AgentMux provides itself, such as its own MCP
// server (mcpserver/). An Agent uses one only when it selects it by name,
// like any other; its name cannot be stored over or deleted.
func (r *Registry) AddBuiltIn(servers ...core.MCPServer) {
	r.builtIn = append(r.builtIn, servers...)
}

// IsBuiltIn reports whether name is a server AgentMux provides itself, which
// each machine has in its own right.
func (r *Registry) IsBuiltIn(name string) bool { return r.isBuiltIn(name) }

func (r *Registry) isBuiltIn(name string) bool {
	return slices.ContainsFunc(r.builtIn, func(s core.MCPServer) bool { return strings.EqualFold(s.Name, name) })
}

// List returns all registered MCP servers, the built-in ones last.
func (r *Registry) List(ctx context.Context) ([]core.MCPServer, error) {
	stored, err := r.st.ListMCPServers(ctx)
	if err != nil {
		return nil, err
	}
	servers := make([]core.MCPServer, 0, len(stored)+len(r.builtIn))
	for _, server := range stored {
		if !r.isBuiltIn(server.Name) {
			servers = append(servers, server)
		}
	}
	return append(servers, r.builtIn...), nil
}

// Upsert inserts or updates an MCP server definition.
func (r *Registry) Upsert(ctx context.Context, s *core.MCPServer) error {
	if s.Name == "" {
		return fmt.Errorf("mcp: server name is required")
	}
	if r.isBuiltIn(s.Name) {
		return fmt.Errorf("mcp: %q is built into AgentMux and cannot be changed", s.Name)
	}
	if s.Transport == "" {
		s.Transport = "stdio"
	}
	return r.st.UpsertMCPServer(ctx, s)
}

// Delete removes a server by name.
func (r *Registry) Delete(ctx context.Context, name string) error {
	if r.isBuiltIn(name) {
		return fmt.Errorf("mcp: %q is built into AgentMux and cannot be deleted", name)
	}
	return r.st.DeleteMCPServer(ctx, name)
}
