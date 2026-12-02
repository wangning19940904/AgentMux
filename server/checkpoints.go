package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/wangning19940904/AgentMux/checkpoint"
)

// Per-turn checkpoints of a conversation's working tree (checkpoint/,
// docs/architecture/turn-checkpoints.md): the list, what one checkpoint
// changed, and putting the files back. A conversation is named by
// conversation_id, or by ticket_id for a Ticket's worker. Beta routes for
// administrators, beside the Ticket diff.

// SetCheckpoints attaches the checkpoint service.
func (s *Server) SetCheckpoints(service *checkpoint.Service) { s.checkpoints = service }

func (s *Server) registerCheckpointRoutes() {
	s.mux.HandleFunc("GET /api/v1/checkpoints", s.handleCheckpointList)
	s.mux.HandleFunc("GET /api/v1/checkpoints/diff", s.handleCheckpointDiff)
	s.mux.HandleFunc("POST /api/v1/checkpoints/restore", s.handleCheckpointRestore)
}

func checkpointTarget(r *http.Request) checkpoint.Target {
	query := r.URL.Query()
	return checkpoint.Target{
		ConversationID: strings.TrimSpace(query.Get("conversation_id")),
		TicketID:       strings.TrimSpace(query.Get("ticket_id")),
	}
}

func (s *Server) requireCheckpoints(w http.ResponseWriter) bool {
	if s.checkpoints == nil {
		serviceUnavailable(w, "checkpoints")
		return false
	}
	return true
}

func (s *Server) handleCheckpointList(w http.ResponseWriter, r *http.Request) {
	if !s.requireCheckpoints(w) {
		return
	}
	listing, err := s.checkpoints.List(r.Context(), checkpointTarget(r))
	if err != nil && !errors.Is(err, checkpoint.ErrNotRepository) {
		writeCheckpointError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, listing)
}

func (s *Server) handleCheckpointDiff(w http.ResponseWriter, r *http.Request) {
	if !s.requireCheckpoints(w) {
		return
	}
	number := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("number")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "number must be a checkpoint number")
			return
		}
		number = n
	}
	diff, err := s.checkpoints.Diff(r.Context(), checkpointTarget(r), number)
	if err != nil {
		writeCheckpointError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, diff)
}

func (s *Server) handleCheckpointRestore(w http.ResponseWriter, r *http.Request) {
	if !s.requireCheckpoints(w) {
		return
	}
	request, ok := decodeJSON[checkpoint.RestoreRequest](w, r)
	if !ok {
		return
	}
	result, err := s.checkpoints.Restore(r.Context(), request)
	if err != nil {
		writeCheckpointError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func writeCheckpointError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, checkpoint.ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, checkpoint.ErrFilesOnly):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, checkpoint.ErrNotWorktree), errors.Is(err, checkpoint.ErrTurnRunning),
		errors.Is(err, checkpoint.ErrSharedWorktree), errors.Is(err, checkpoint.ErrOtherWorktree),
		errors.Is(err, checkpoint.ErrUnsavedFiles), errors.Is(err, checkpoint.ErrRemoteWorker),
		errors.Is(err, checkpoint.ErrNotRepository), errors.Is(err, checkpoint.ErrWorkDirGone):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}
