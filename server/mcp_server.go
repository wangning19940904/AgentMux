package server

import (
	"net/http"
	"sync"

	"github.com/wangning19940904/AgentMux/mcpserver"
)

// AgentMux's own MCP server (mcpserver/, contract/MCP_SERVER.md) for the
// workers of this machine's Tickets. It is mounted on this mux, which the
// loopback listener serves; its path is outside /api/, so neither the hub
// listener nor the hub link's proxy reaches it, and the handler itself
// answers loopback callers only. Like the dispatch routes it takes no
// account credential: the Ticket's token is the bearer token.

func (s *Server) registerMCPServer() {
	var (
		once    sync.Once
		handler http.Handler
	)
	serve := func(w http.ResponseWriter, r *http.Request) {
		// The Super Agent runtime is attached after the routes are.
		if !s.requireSuperAgents(w) {
			return
		}
		once.Do(func() {
			built, err := mcpserver.New(mcpserver.Options{Backend: s.superAgents.MCPBackend(), Version: s.version, Log: s.log})
			if err != nil {
				// A tool without an access class is a programming error the
				// mcpserver tests catch; the rest of the daemon still runs.
				s.log.Error("agentmux mcp server unavailable", "err", err)
				return
			}
			handler = built
		})
		if handler == nil {
			writeErr(w, http.StatusServiceUnavailable, "the AgentMux MCP server is unavailable")
			return
		}
		handler.ServeHTTP(w, r)
	}
	// POST carries the calls; GET and DELETE are answered too, with 405, as
	// MCP asks of a server that opens no stream and keeps no session.
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		s.mux.HandleFunc(method+" "+mcpserver.Path, serve)
	}
}
