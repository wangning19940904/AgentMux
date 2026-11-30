package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/wangning19940904/AgentMux/superagent"
)

func (s *Server) registerSlackDirectoryRoutes() {
	s.mux.HandleFunc("GET /api/v1/super-agents/slack/chats", s.handleSlackDirectory(func(r *http.Request, channelID string) (any, error) {
		return s.slackDirectory.Chats(r.Context(), channelID)
	}))
	s.mux.HandleFunc("GET /api/v1/super-agents/slack/members", s.handleSlackDirectory(func(r *http.Request, channelID string) (any, error) {
		return s.slackDirectory.Members(r.Context(), channelID, splitQueryList(r.URL.Query().Get("chat_ids")))
	}))
	// POST keeps email addresses out of URLs and access logs.
	s.mux.HandleFunc("POST /api/v1/super-agents/slack/users", s.handleSlackDirectory(func(r *http.Request, channelID string) (any, error) {
		var body struct {
			UserIDs []string `json:"user_ids"`
			Emails  []string `json:"emails"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			return nil, errBadDirectoryRequest
		}
		return s.slackDirectory.Users(r.Context(), channelID, body.UserIDs, body.Emails)
	}))
	s.mux.HandleFunc("GET /api/v1/super-agents/slack/scopes", s.handleSlackDirectory(func(r *http.Request, channelID string) (any, error) {
		return s.slackDirectory.ScopeStatus(r.Context(), channelID)
	}))
}

func (s *Server) handleSlackDirectory(lookup func(*http.Request, string) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.slackDirectory == nil || s.st == nil {
			writeErr(w, http.StatusServiceUnavailable, "slack directory unavailable")
			return
		}
		channelID := strings.TrimSpace(r.URL.Query().Get("channel_id"))
		if channelID == "" {
			writeErr(w, http.StatusBadRequest, "channel_id is required")
			return
		}
		channel, err := s.st.GetChannel(r.Context(), channelID)
		switch {
		case err != nil:
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		case channel == nil:
			writeErr(w, http.StatusNotFound, "channel not found")
			return
		case channel.Type != "slack":
			writeErr(w, http.StatusBadRequest, "channel is not a Slack channel")
			return
		}
		result, err := lookup(r, channelID)
		var scopeErr *superagent.SlackScopeError
		switch {
		case errors.Is(err, errBadDirectoryRequest):
			writeErr(w, http.StatusBadRequest, err.Error())
		case errors.As(err, &scopeErr):
			scopes := []string{}
			if scopeErr.Needed != "" {
				scopes = []string{scopeErr.Needed}
			}
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": scopeErr.Error(), "scopes": scopes})
		case err != nil:
			writeErr(w, http.StatusBadGateway, err.Error())
		default:
			writeJSON(w, http.StatusOK, result)
		}
	}
}
