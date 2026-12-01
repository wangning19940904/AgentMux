package server

import (
	"net/http"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
)

// A Ticket's change, and a person's notes on its lines sent back to its
// worker as one rework round (superagent/ticket_diff.go, review_notes.go).
// Beta routes for administrators.
func (s *Server) registerSuperAgentReviewNoteRoutes() {
	s.mux.HandleFunc("GET /api/v1/super-agents/tickets/diff", s.handleSuperAgentTicketDiff)
	s.mux.HandleFunc("POST /api/v1/super-agents/tickets/notes", s.handleSuperAgentTicketNotes)
}

func (s *Server) handleSuperAgentTicketDiff(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAgents(w) {
		return
	}
	diff, err := s.superAgents.TicketDiff(r.Context(), strings.TrimSpace(r.URL.Query().Get("id")))
	if err != nil {
		writeSuperAgentError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, diff)
}

func (s *Server) handleSuperAgentTicketNotes(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAgents(w) {
		return
	}
	body, ok := decodeJSON[struct {
		ID      string                      `json:"id"`
		Summary string                      `json:"summary"`
		Notes   []core.SuperAgentReviewNote `json:"notes"`
	}](w, r)
	if !ok {
		return
	}
	by := "Console"
	if principal := principalFrom(r.Context()); principal != nil && principal.Account != nil {
		by = firstNonEmptyString(principal.Account.DisplayName, principal.Account.Login)
	}
	ticket, err := s.superAgents.SendReviewNotes(r.Context(), strings.TrimSpace(body.ID), body.Notes, body.Summary, by)
	if err != nil {
		writeSuperAgentError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ticket)
}
