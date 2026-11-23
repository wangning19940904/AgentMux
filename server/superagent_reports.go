package server

import (
	"net/http"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
)

type superAgentReportsResponse struct {
	Reports []core.SuperAgentReport `json:"reports"`
}

func (s *Server) registerSuperAgentReportRoutes() {
	s.mux.HandleFunc("GET /api/v1/super-agents/reports", s.handleSuperAgentReports)
	s.mux.HandleFunc("POST /api/v1/super-agents/reports/lesson", s.handleSuperAgentReportLesson)
}

// consoleURL is where people open the Console, for the links AgentMux puts
// in what it sends to chats: the configured address, or this machine's own.
func (s *Server) consoleURL() string {
	if s.cfg == nil {
		return ""
	}
	if configured := strings.TrimSpace(s.cfg.Server.ConsoleURL); configured != "" {
		return configured
	}
	return loopbackURL(s.cfg.Server.Addr)
}

// handleSuperAgentReports lists an agent's kept daily reports, newest first.
func (s *Server) handleSuperAgentReports(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAgents(w) {
		return
	}
	reports := s.superAgents.Reports(r.Context(), strings.TrimSpace(r.URL.Query().Get("agent_id")))
	if reports == nil {
		reports = []core.SuperAgentReport{}
	}
	writeJSON(w, http.StatusOK, superAgentReportsResponse{Reports: reports})
}

// handleSuperAgentReportLesson confirms or rejects a lesson of a report. A
// lesson that was already decided is 409.
func (s *Server) handleSuperAgentReportLesson(w http.ResponseWriter, r *http.Request) {
	if !s.requireSuperAgents(w) {
		return
	}
	body, ok := decodeJSON[struct {
		AgentID  string `json:"agent_id"`
		ReportID string `json:"report_id"`
		LessonID string `json:"lesson_id"`
		Verdict  string `json:"verdict"`
	}](w, r)
	if !ok {
		return
	}
	verdict := strings.TrimSpace(body.Verdict)
	if verdict != "confirm" && verdict != "reject" {
		writeErr(w, http.StatusBadRequest, `verdict must be "confirm" or "reject"`)
		return
	}
	by := "Console"
	if principal := principalFrom(r.Context()); principal != nil && principal.Account != nil {
		by = firstNonEmptyString(principal.Account.DisplayName, principal.Account.Login)
	}
	report, err := s.superAgents.DecideReportLesson(r.Context(), strings.TrimSpace(body.AgentID), strings.TrimSpace(body.ReportID), strings.TrimSpace(body.LessonID), verdict == "confirm", by)
	if err != nil {
		writeSuperAgentError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}
