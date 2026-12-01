package server

import (
	"net/http"
	"strings"

	"github.com/wangning19940904/AgentMux/superagent"
)

// Posts with questions an agent's brain sent people, which wait for answers
// (superagent/questions.go). Beta routes, like plans.
func (s *Server) registerSuperAgentQuestionRoutes() {
	s.mux.HandleFunc("GET /api/v1/super-agents/questions", s.handleSuperAgentQuestions)
	s.mux.HandleFunc("POST /api/v1/super-agents/questions/answer", s.handleSuperAgentQuestionAnswer)
}

func (s *Server) handleSuperAgentQuestions(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAgents(w) {
		return
	}
	asks, err := s.superAgents.QuestionAsks(r.Context(), strings.TrimSpace(r.URL.Query().Get("agent_id")))
	if err != nil {
		writeSuperAgentError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"questions": asks})
}

// handleSuperAgentQuestionAnswer records answers to a post's questions as
// the signed-in person. Once every question has one, the thread that waits
// is told. Answering only questions already answered is 409.
func (s *Server) handleSuperAgentQuestionAnswer(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAgents(w) {
		return
	}
	body, ok := decodeJSON[struct {
		AgentID string                      `json:"agent_id"`
		AskID   string                      `json:"ask_id"`
		Answers []superagent.QuestionAnswer `json:"answers"`
	}](w, r)
	if !ok {
		return
	}
	by := "Console"
	if principal := principalFrom(r.Context()); principal != nil && principal.Account != nil {
		by = firstNonEmptyString(principal.Account.DisplayName, principal.Account.Login)
	}
	ask, err := s.superAgents.AnswerQuestions(r.Context(), strings.TrimSpace(body.AgentID), strings.TrimSpace(body.AskID), body.Answers, by)
	if err != nil {
		writeSuperAgentError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ask)
}
