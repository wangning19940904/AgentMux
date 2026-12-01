package server

import (
	"net/http"
	"slices"

	"github.com/wangning19940904/AgentMux/core"
)

// The "Needs you" list: everything waiting on the signed-in person, gathered
// from where each thing is kept (superagent/needs_you.go,
// mailbox/needs_you.go). An administrator sees the agents' plans, questions
// and decisions on this machine and the network items they may act on; a
// member sees the network items of what they own.
func (s *Server) registerNeedsYouRoutes() {
	s.mux.HandleFunc("GET /api/v1/needs-you", s.handleNeedsYou)
}

// needsYouResponse is the list, and what could not be read for it: one
// part failing leaves the rest of the list.
type needsYouResponse struct {
	Items    []core.NeedsYouItem `json:"items"`
	Problems []string            `json:"problems,omitempty"`
}

func (s *Server) handleNeedsYou(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	response := needsYouResponse{Items: []core.NeedsYouItem{}}
	viewer := mailViewer(r)
	if viewer.Admin && s.superAgents != nil {
		found, err := s.superAgents.NeedsYou(r.Context())
		if err != nil {
			s.log.Warn("needs you: read the agents' items", "err", err)
			response.Problems = append(response.Problems, "agents: "+err.Error())
		}
		response.Items = append(response.Items, found...)
	}
	if s.mail != nil {
		found, err := s.mail.NeedsYou(r.Context(), viewer)
		if err != nil {
			s.log.Warn("needs you: read the network's items", "err", err)
			response.Problems = append(response.Problems, "network: "+err.Error())
		}
		response.Items = append(response.Items, found...)
	}
	slices.SortStableFunc(response.Items, func(a, b core.NeedsYouItem) int { return a.Since.Compare(b.Since) })
	writeJSON(w, http.StatusOK, response)
}
