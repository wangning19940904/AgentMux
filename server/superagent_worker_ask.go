package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	linkpkg "github.com/wangning19940904/AgentMux/link"
	"github.com/wangning19940904/AgentMux/superagent"
)

// A Ticket's worker asks its brain a question mid-turn and reads the answer
// through its own machine's API (superagent/worker_ask.go). Like dispatch,
// the routes take no account credential: the Ticket's token in the body is
// the credential. A machine that does not hold the Ticket passes the call up
// its hub link.

func (s *Server) registerWorkerAskRoutes() {
	s.mux.HandleFunc("POST "+superagent.WorkerAskStartPath, s.handleWorkerAsk(superagent.WorkerAskCallStart, true))
	s.mux.HandleFunc("POST "+superagent.WorkerAskReadPath, s.handleWorkerAsk(superagent.WorkerAskCallRead, true))
}

// registerWorkerAskUplink takes asks for the hub's own agents from workers on
// linked machines. They are answered here and never passed on.
func (s *Server) registerWorkerAskUplink(mux *http.ServeMux) {
	uplink := func(call string) http.HandlerFunc {
		handle := s.handleWorkerAsk(call, false)
		return func(w http.ResponseWriter, r *http.Request) {
			if linkpkg.DeviceID(r.Context()) == "" {
				writeErr(w, http.StatusUnauthorized, "ask calls come up a device link")
				return
			}
			handle(w, r)
		}
	}
	mux.HandleFunc("POST "+superagent.WorkerAskUplinkStartPath, uplink(superagent.WorkerAskCallStart))
	mux.HandleFunc("POST "+superagent.WorkerAskUplinkReadPath, uplink(superagent.WorkerAskCallRead))
}

func (s *Server) handleWorkerAsk(call string, forward bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.requireSuperAgents(w) {
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxDispatchBodyBytes))
		if err != nil {
			writeErr(w, http.StatusRequestEntityTooLarge, "the call is too large")
			return
		}
		var request superagent.WorkerAskRequest
		if err := json.Unmarshal(body, &request); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		result, err := s.superAgents.WorkerAsk(r.Context(), call, request)
		var elsewhere superagent.DispatchElsewhere
		var refused superagent.DispatchError
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, result)
		case errors.As(err, &elsewhere) && forward:
			status, data, forwardErr := s.superAgents.ForwardWorkerAsk(r.Context(), call, elsewhere.Home, body)
			if forwardErr != nil {
				writeErr(w, http.StatusBadGateway, forwardErr.Error())
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(data)
		case errors.As(err, &elsewhere):
			writeErr(w, http.StatusNotFound, "the token names no Ticket here")
		case errors.As(err, &refused):
			writeErr(w, refused.Status, refused.Message)
		default:
			writeErr(w, http.StatusInternalServerError, err.Error())
		}
	}
}
