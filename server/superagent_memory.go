package server

import (
	"net/http"
	"strings"
)

// The history of an agent's memory files and PERSONA.md, kept outside its
// home (superagent/memory_guard.go): list a file's earlier versions, read one
// and restore it. Beta routes for administrators.
func (s *Server) registerSuperAgentMemoryRoutes() {
	s.mux.HandleFunc("GET /api/v1/super-agents/memory/history", s.handleSuperAgentMemoryHistory)
	s.mux.HandleFunc("POST /api/v1/super-agents/memory/restore", s.handleSuperAgentMemoryRestore)
}

// handleSuperAgentMemoryHistory lists a file's earlier versions, newest
// first, or with version= returns that one with its content.
func (s *Server) handleSuperAgentMemoryHistory(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAgents(w) {
		return
	}
	query := r.URL.Query()
	agentID, file := strings.TrimSpace(query.Get("agent_id")), strings.TrimSpace(query.Get("file"))
	if id := strings.TrimSpace(query.Get("version")); id != "" {
		version, err := s.superAgents.MemoryVersionContent(r.Context(), agentID, file, id)
		if err != nil {
			writeSuperAgentError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, version)
		return
	}
	versions, err := s.superAgents.MemoryVersions(r.Context(), agentID, file)
	if err != nil {
		writeSuperAgentError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": versions})
}

func (s *Server) handleSuperAgentMemoryRestore(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAgents(w) {
		return
	}
	body, ok := decodeJSON[struct {
		AgentID string `json:"agent_id"`
		File    string `json:"file"`
		Version string `json:"version"`
	}](w, r)
	if !ok {
		return
	}
	by := "Console"
	if principal := principalFrom(r.Context()); principal != nil && principal.Account != nil {
		by = firstNonEmptyString(principal.Account.DisplayName, principal.Account.Login)
	}
	version, err := s.superAgents.RestoreMemoryVersion(r.Context(), strings.TrimSpace(body.AgentID), body.File, strings.TrimSpace(body.Version), by)
	if err != nil {
		writeSuperAgentError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, version)
}
