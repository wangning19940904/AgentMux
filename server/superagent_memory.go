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
	s.mux.HandleFunc("GET /api/v1/super-agents/memory/topics", s.handleSuperAgentMemoryTopics)
	s.mux.HandleFunc("POST /api/v1/super-agents/memory/topics/move", s.handleSuperAgentMemoryTopicMove)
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

// handleSuperAgentMemoryTopics lists an agent's memory topics by tier, with
// when each was last used (superagent/memory_forget.go).
func (s *Server) handleSuperAgentMemoryTopics(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAgents(w) {
		return
	}
	tiers, err := s.superAgents.MemoryTopics(r.Context(), strings.TrimSpace(r.URL.Query().Get("agent_id")))
	if err != nil {
		writeSuperAgentError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tiers)
}

// handleSuperAgentMemoryTopicMove sends a topic to cold storage or brings it
// back, and answers with the topics as they are then.
func (s *Server) handleSuperAgentMemoryTopicMove(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAgents(w) {
		return
	}
	body, ok := decodeJSON[struct {
		AgentID string `json:"agent_id"`
		File    string `json:"file"`
		Cold    bool   `json:"cold"`
	}](w, r)
	if !ok {
		return
	}
	by := "Console"
	if principal := principalFrom(r.Context()); principal != nil && principal.Account != nil {
		by = firstNonEmptyString(principal.Account.DisplayName, principal.Account.Login)
	}
	agentID := strings.TrimSpace(body.AgentID)
	if err := s.superAgents.MoveMemoryTopic(r.Context(), agentID, body.File, body.Cold, by); err != nil {
		writeSuperAgentError(w, err)
		return
	}
	tiers, err := s.superAgents.MemoryTopics(r.Context(), agentID)
	if err != nil {
		writeSuperAgentError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tiers)
}
