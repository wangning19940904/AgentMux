package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/phonecall"
)

// Phone calls of the Meetings workspace. The handlers only decode and encode;
// phonecall.Service places and follows the calls. Every route is for
// administrators (not in memberRoutePolicy): a call rings a real phone.

func (s *Server) setupPhoneCalls() {
	if s.st == nil {
		return
	}
	home, _ := os.UserHomeDir()
	cfg := s.cfg.PhoneCalls
	s.phoneCalls = phonecall.New(phonecall.Options{
		Store: s.st,
		Log:   s.log,
		Providers: []phonecall.Provider{phonecall.NewCallpilot(phonecall.CallpilotOptions{
			Dir: cfg.CallpilotDir, SearchDirs: phonecall.DefaultCallpilotSearchDirs(home),
			Python: cfg.Python, StateDir: cfg.StateDir,
		})},
	})
}

func (s *Server) startPhoneCalls(ctx context.Context) {
	if s.phoneCalls == nil {
		return
	}
	if err := s.phoneCalls.Start(ctx); err != nil && s.log != nil {
		s.log.Warn("phone calls: open calls not resumed", "err", err)
	}
	go func() {
		<-ctx.Done()
		s.phoneCalls.Close()
	}()
}

func (s *Server) registerPhoneCallRoutes() {
	s.mux.HandleFunc("GET /api/v1/phone-calls", s.handlePhoneCallOverview)
	s.mux.HandleFunc("POST /api/v1/phone-calls", s.handlePhoneCallPlace)
	s.mux.HandleFunc("GET /api/v1/phone-calls/{id}", s.handlePhoneCallGet)
	s.mux.HandleFunc("POST /api/v1/phone-calls/{id}/hangup", s.handlePhoneCallHangup)
	s.mux.HandleFunc("POST /api/v1/phone-calls/login", s.handlePhoneCallLoginBegin)
	s.mux.HandleFunc("POST /api/v1/phone-calls/login/complete", s.handlePhoneCallLoginComplete)
}

func (s *Server) requirePhoneCalls(w http.ResponseWriter) bool {
	if s.phoneCalls == nil {
		writeErr(w, http.StatusServiceUnavailable, "phone calls need the database")
		return false
	}
	return true
}

func (s *Server) handlePhoneCallOverview(w http.ResponseWriter, r *http.Request) {
	if !s.requirePhoneCalls(w) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	overview, err := s.phoneCalls.Overview(r.Context(), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, overview)
}

func (s *Server) handlePhoneCallPlace(w http.ResponseWriter, r *http.Request) {
	if !s.requirePhoneCalls(w) {
		return
	}
	var req phonecall.PlaceRequest
	if !decodeJSONInto(w, r, &req) {
		return
	}
	if account := requestPrincipal(r).Account; account != nil {
		req.CreatedBy = account.Login
	}
	call, err := s.phoneCalls.Place(r.Context(), req)
	if err != nil {
		writePhoneCallError(w, err, call)
		return
	}
	writeJSON(w, http.StatusAccepted, call)
}

func (s *Server) handlePhoneCallGet(w http.ResponseWriter, r *http.Request) {
	if !s.requirePhoneCalls(w) {
		return
	}
	call, err := s.phoneCalls.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writePhoneCallError(w, err, core.PhoneCall{})
		return
	}
	writeJSON(w, http.StatusOK, call)
}

func (s *Server) handlePhoneCallHangup(w http.ResponseWriter, r *http.Request) {
	if !s.requirePhoneCalls(w) {
		return
	}
	call, err := s.phoneCalls.Hangup(r.Context(), r.PathValue("id"))
	if err != nil {
		writePhoneCallError(w, err, call)
		return
	}
	writeJSON(w, http.StatusOK, call)
}

type phoneCallLoginRequest struct {
	Provider string `json:"provider,omitempty"`
	LoginID  string `json:"login_id,omitempty"`
}

func (s *Server) handlePhoneCallLoginBegin(w http.ResponseWriter, r *http.Request) {
	if !s.requirePhoneCalls(w) {
		return
	}
	var req phoneCallLoginRequest
	if r.ContentLength != 0 && !decodeJSONInto(w, r, &req) {
		return
	}
	login, err := s.phoneCalls.BeginLogin(r.Context(), req.Provider)
	if err != nil {
		writePhoneCallError(w, err, core.PhoneCall{})
		return
	}
	writeJSON(w, http.StatusOK, login)
}

func (s *Server) handlePhoneCallLoginComplete(w http.ResponseWriter, r *http.Request) {
	if !s.requirePhoneCalls(w) {
		return
	}
	var req phoneCallLoginRequest
	if !decodeJSONInto(w, r, &req) {
		return
	}
	login, err := s.phoneCalls.CompleteLogin(r.Context(), req.Provider, req.LoginID)
	if err != nil {
		writePhoneCallError(w, err, core.PhoneCall{})
		return
	}
	writeJSON(w, http.StatusOK, login)
}

// writePhoneCallError maps service errors to statuses. A call that was saved
// before the failure is returned with it, so the console can show it.
func writePhoneCallError(w http.ResponseWriter, err error, call core.PhoneCall) {
	status := http.StatusBadGateway
	var verr *phonecall.ValidationError
	switch {
	case errors.As(err, &verr):
		status = http.StatusBadRequest
	case errors.Is(err, phonecall.ErrNotFound):
		status = http.StatusNotFound
	case phonecall.ErrorCode(err) == phonecall.CodeAuthRequired:
		status = http.StatusUnauthorized
	case phonecall.ErrorCode(err) == phonecall.CodeUnavailable:
		status = http.StatusServiceUnavailable
	case strings.HasPrefix(phonecall.ErrorCode(err), "INVALID_"):
		status = http.StatusBadRequest
	}
	body := map[string]any{"error": err.Error()}
	if code := phonecall.ErrorCode(err); code != "" {
		body["code"] = code
	}
	if call.ID != "" {
		body["call"] = call
	}
	writeJSON(w, status, body)
}
