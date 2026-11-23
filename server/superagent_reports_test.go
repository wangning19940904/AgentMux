package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/config"
	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/superagent"
)

// reportStore keeps one agent and the settings its reports live in.
type reportStore struct {
	superagent.Store
	mu       sync.Mutex
	settings map[string]string
}

func (s *reportStore) GetSuperAgent(_ context.Context, id string) (*core.SuperAgent, error) {
	if id != "sa_1" {
		return nil, nil
	}
	return &core.SuperAgent{ID: "sa_1", Name: "Work Agent", Enabled: true}, nil
}

func (s *reportStore) GetSetting(_ context.Context, key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.settings[key]
	return value, ok, nil
}

func (s *reportStore) SetSetting(_ context.Context, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings[key] = value
	return nil
}

func TestSuperAgentReportsAreListedAndTheirLessonsDecided(t *testing.T) {
	kept, _ := json.Marshal([]core.SuperAgentReport{{
		ID: "rpt_1", SuperAgentID: "sa_1", Title: "Daily report 2026-11-22", CreatedAt: time.Date(2026, 11, 22, 1, 0, 0, 0, time.UTC),
		Summary: "Five regions done.",
		Lessons: []core.SuperAgentReportLesson{{ID: "l1", Title: "Multi-region DDL tickets", Status: core.SuperAgentLessonProposed}},
	}})
	store := &reportStore{settings: map[string]string{"super_agent_reports:sa_1": string(kept)}}
	srv := &Server{mux: http.NewServeMux(), superAgents: superagent.New(superagent.Options{Store: store, StateDir: t.TempDir()})}
	srv.registerSuperAgentRoutes()
	call := func(method, path, body string) (int, string) {
		recorder := httptest.NewRecorder()
		srv.mux.ServeHTTP(recorder, httptest.NewRequest(method, path, strings.NewReader(body)))
		return recorder.Code, recorder.Body.String()
	}

	code, body := call(http.MethodGet, "/api/v1/super-agents/reports?agent_id=sa_1", "")
	var listed superAgentReportsResponse
	if err := json.Unmarshal([]byte(body), &listed); err != nil || code != http.StatusOK || len(listed.Reports) != 1 || listed.Reports[0].Summary != "Five regions done." {
		t.Fatalf("list: %d %s", code, body)
	}
	if code, body := call(http.MethodGet, "/api/v1/super-agents/reports?agent_id=other", ""); code != http.StatusOK || strings.TrimSpace(body) != `{"reports":[]}` {
		t.Fatalf("an agent without reports: %d %s", code, body)
	}

	if code, _ := call(http.MethodPost, "/api/v1/super-agents/reports/lesson", `{"agent_id":"sa_1","report_id":"rpt_1","lesson_id":"l1","verdict":"maybe"}`); code != http.StatusBadRequest {
		t.Fatalf("an unknown verdict: %d", code)
	}
	if code, _ := call(http.MethodPost, "/api/v1/super-agents/reports/lesson", `{"agent_id":"sa_1","report_id":"rpt_9","lesson_id":"l1","verdict":"reject"}`); code != http.StatusNotFound {
		t.Fatalf("a missing report: %d", code)
	}
	code, body = call(http.MethodPost, "/api/v1/super-agents/reports/lesson", `{"agent_id":"sa_1","report_id":"rpt_1","lesson_id":"l1","verdict":"reject"}`)
	var decided core.SuperAgentReport
	if err := json.Unmarshal([]byte(body), &decided); err != nil || code != http.StatusOK || decided.Lessons[0].Status != core.SuperAgentLessonRejected || decided.Lessons[0].DecidedBy != "Console" {
		t.Fatalf("reject: %d %s", code, body)
	}
	if code, _ := call(http.MethodPost, "/api/v1/super-agents/reports/lesson", `{"agent_id":"sa_1","report_id":"rpt_1","lesson_id":"l1","verdict":"confirm"}`); code != http.StatusConflict {
		t.Fatalf("deciding twice: %d", code)
	}
	if memberRouteAllowed(http.MethodPost, "/api/v1/super-agents/reports/lesson") || memberRouteAllowed(http.MethodGet, "/api/v1/super-agents/reports") {
		t.Fatal("reports are for the Console's administrators")
	}
}

func TestConsoleURLIsTheConfiguredOneOrThisMachines(t *testing.T) {
	srv := &Server{cfg: &config.Config{Server: config.ServerConfig{Addr: "0.0.0.0:9000"}}}
	if got := srv.consoleURL(); got != "http://127.0.0.1:9000" {
		t.Fatalf("default = %q", got)
	}
	srv.cfg.Server.ConsoleURL = "https://agentmux.example.com"
	if got := srv.consoleURL(); got != "https://agentmux.example.com" {
		t.Fatalf("configured = %q", got)
	}
}
