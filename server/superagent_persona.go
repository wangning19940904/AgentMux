package server

import (
	"net/http"
	"strings"
)

// An agent's PERSONA.md, which a person reads and edits in the Console
// (superagent/persona.go). Beta routes for administrators.
func (s *Server) registerSuperAgentPersonaRoutes() {
	s.mux.HandleFunc("GET /api/v1/super-agents/persona", s.handleSuperAgentPersona)
	s.mux.HandleFunc("PUT /api/v1/super-agents/persona", s.handleSuperAgentPersonaSave)
}

type superAgentPersonaResponse struct {
	Text string `json:"text"`
	// Seed says the file is still what AgentMux seeded: it says nothing
	// about the agent, is not shown to it and gives no card description.
	Seed bool `json:"seed"`
	// Summary is the first paragraph, offered as the network card's
	// description when its owner wrote none.
	Summary string `json:"summary,omitempty"`
}

func (s *Server) handleSuperAgentPersona(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAgents(w) {
		return
	}
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	text, seed, err := s.superAgents.Persona(r.Context(), agentID)
	if err != nil {
		writeSuperAgentError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, superAgentPersonaResponse{Text: text, Seed: seed, Summary: s.superAgents.PersonaSummary(agentID)})
}

func (s *Server) handleSuperAgentPersonaSave(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAgents(w) {
		return
	}
	body, ok := decodeJSON[struct {
		AgentID string `json:"agent_id"`
		Text    string `json:"text"`
	}](w, r)
	if !ok {
		return
	}
	agentID := strings.TrimSpace(body.AgentID)
	text, err := s.superAgents.SetPersona(r.Context(), agentID, body.Text)
	if err != nil {
		writeSuperAgentError(w, err)
		return
	}
	_, seed, _ := s.superAgents.Persona(r.Context(), agentID)
	writeJSON(w, http.StatusOK, superAgentPersonaResponse{Text: text, Seed: seed, Summary: s.superAgents.PersonaSummary(agentID)})
}
