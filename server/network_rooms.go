package server

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/mailbox"
	"github.com/wangning19940904/AgentMux/network"
)

// Rooms of the Agent Network (docs/architecture/agent-rooms.md): this file
// makes this machine's rooms and serves them to signed-in people under
// /api/v1/network/rooms. No agent and no peer hub reaches these routes;
// agents take part through their router events.

// setupNetworkRooms makes this machine's rooms. It runs after the mailbox
// is made.
func (s *Server) setupNetworkRooms() {
	if s.mail == nil || s.st == nil {
		return
	}
	s.rooms = mailbox.NewRooms(s.mail, mailbox.RoomOptions{
		Store: s.st, Cards: func() network.CardBook { return s.NetworkCards() }, Contacts: s.st.ListNetworkContacts,
	})
}

// connectNetworkRooms lets rooms invite and reach agents of other hubs, and
// lets other hubs' room envelopes reach the rooms (agent-rooms.md §9.2).
func (s *Server) connectNetworkRooms(peering *network.Peering) {
	if s.rooms == nil || peering == nil {
		return
	}
	peering.SetRooms(s.rooms)
	s.rooms.SetPeers(peering)
}

// Rooms returns this machine's rooms, or nil without a store.
func (s *Server) Rooms() *mailbox.Rooms { return s.rooms }

func (s *Server) startNetworkRooms(ctx context.Context) {
	if s.rooms != nil {
		go s.rooms.Run(ctx)
	}
}

func (s *Server) registerNetworkRoomRoutes() {
	s.mux.HandleFunc("GET /api/v1/network/rooms", s.handleRooms)
	s.mux.HandleFunc("POST /api/v1/network/rooms", s.handleRoomCreate)
	s.mux.HandleFunc("GET /api/v1/network/rooms/{id}", s.handleRoom)
	s.mux.HandleFunc("PUT /api/v1/network/rooms/{id}", s.handleRoomUpdate)
	s.mux.HandleFunc("POST /api/v1/network/rooms/{id}/members", s.handleRoomMemberAdd)
	s.mux.HandleFunc("PUT /api/v1/network/rooms/{id}/members/{member}", s.handleRoomMemberUpdate)
	s.mux.HandleFunc("DELETE /api/v1/network/rooms/{id}/members/{member}", s.handleRoomMemberRemove)
	s.mux.HandleFunc("GET /api/v1/network/rooms/{id}/posts", s.handleRoomPosts)
	s.mux.HandleFunc("POST /api/v1/network/rooms/{id}/posts", s.handleRoomPost)
	s.mux.HandleFunc("POST /api/v1/network/rooms/{id}/stop", s.handleRoomStop)
	s.mux.HandleFunc("POST /api/v1/network/rooms/{id}/extend", s.handleRoomExtend)
	s.mux.HandleFunc("GET /api/v1/network/rooms/{id}/decisions", s.handleRoomDecisions)
	s.mux.HandleFunc("POST /api/v1/network/rooms/{id}/decisions", s.handleRoomDecisionAdd)
	s.mux.HandleFunc("GET /api/v1/network/rooms/{id}/turns", s.handleRoomTurns)
	// This hub's agents in rooms other hubs order.
	s.mux.HandleFunc("GET /api/v1/network/rooms/elsewhere", s.handleRoomsElsewhere)
	s.mux.HandleFunc("PUT /api/v1/network/rooms/elsewhere/{id}", s.handleRoomElsewhereGrant)
	s.mux.HandleFunc("POST /api/v1/network/rooms/elsewhere/{id}/accept", s.handleRoomElsewhereAnswer)
	s.mux.HandleFunc("POST /api/v1/network/rooms/elsewhere/{id}/decline", s.handleRoomElsewhereAnswer)
	s.mux.HandleFunc("POST /api/v1/network/rooms/elsewhere/{id}/leave", s.handleRoomElsewhereLeave)
}

// networkRoomsMemberRoute reports whether a member account may call one of
// these routes: all of them, because the rooms narrow every call to what
// the member may do in that room.
func networkRoomsMemberRoute(method, path string) bool {
	rest, found := strings.CutPrefix(path, "/api/v1/network/rooms")
	if !found {
		return false
	}
	if rest == "" {
		return method == http.MethodGet || method == http.MethodPost
	}
	parts := strings.Split(strings.TrimPrefix(rest, "/"), "/")
	if !strings.HasPrefix(rest, "/") || parts[0] == "" {
		return false
	}
	if parts[0] == "elsewhere" {
		switch {
		case len(parts) == 1:
			return method == http.MethodGet
		case len(parts) == 2 && parts[1] != "":
			return method == http.MethodPut
		case len(parts) == 3 && parts[1] != "":
			return method == http.MethodPost && (parts[2] == "accept" || parts[2] == "decline" || parts[2] == "leave")
		}
		return false
	}
	switch len(parts) {
	case 1:
		return method == http.MethodGet || method == http.MethodPut
	case 2:
		switch parts[1] {
		case "members", "stop", "extend":
			return method == http.MethodPost
		case "posts", "decisions":
			return method == http.MethodGet || method == http.MethodPost
		case "turns":
			return method == http.MethodGet
		}
	case 3:
		return parts[1] == "members" && parts[2] != "" && (method == http.MethodPut || method == http.MethodDelete)
	}
	return false
}

func (s *Server) requireRooms(w http.ResponseWriter) bool {
	if s.rooms == nil {
		serviceUnavailable(w, "rooms")
		return false
	}
	return true
}

func (s *Server) handleRooms(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireRooms(w) {
		return
	}
	rooms, err := s.rooms.List(r.Context(), mailViewer(r))
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rooms": rooms})
}

func (s *Server) handleRoomCreate(w http.ResponseWriter, r *http.Request) {
	if !s.requireRooms(w) {
		return
	}
	body, ok := decodeJSON[mailbox.RoomSettings](w, r)
	if !ok {
		return
	}
	view, err := s.rooms.Create(r.Context(), mailViewer(r), body)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleRoom(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireRooms(w) {
		return
	}
	view, err := s.rooms.Get(r.Context(), mailViewer(r), r.PathValue("id"))
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleRoomUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireRooms(w) {
		return
	}
	body, ok := decodeJSON[mailbox.RoomSettings](w, r)
	if !ok {
		return
	}
	view, err := s.rooms.Update(r.Context(), mailViewer(r), r.PathValue("id"), body)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleRoomMemberAdd(w http.ResponseWriter, r *http.Request) {
	if !s.requireRooms(w) {
		return
	}
	body, ok := decodeJSON[mailbox.MemberRequest](w, r)
	if !ok {
		return
	}
	member, err := s.rooms.AddMember(r.Context(), mailViewer(r), r.PathValue("id"), body)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, member)
}

func (s *Server) handleRoomMemberUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireRooms(w) {
		return
	}
	body, ok := decodeJSON[mailbox.MemberChange](w, r)
	if !ok {
		return
	}
	member, err := s.rooms.UpdateMember(r.Context(), mailViewer(r), r.PathValue("id"), r.PathValue("member"), body)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, member)
}

func (s *Server) handleRoomMemberRemove(w http.ResponseWriter, r *http.Request) {
	if !s.requireRooms(w) {
		return
	}
	if err := s.rooms.RemoveMember(r.Context(), mailViewer(r), r.PathValue("id"), r.PathValue("member")); err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRoomPosts(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireRooms(w) {
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	posts, err := s.rooms.Posts(r.Context(), mailViewer(r), r.PathValue("id"), after)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"posts": posts})
}

func (s *Server) handleRoomPost(w http.ResponseWriter, r *http.Request) {
	if !s.requireRooms(w) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMailBodyBytes)
	body, ok := decodeJSON[struct {
		Text string `json:"text"`
	}](w, r)
	if !ok {
		return
	}
	post, err := s.rooms.Post(r.Context(), mailViewer(r), r.PathValue("id"), body.Text)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, post)
}

func (s *Server) handleRoomStop(w http.ResponseWriter, r *http.Request) {
	if !s.requireRooms(w) {
		return
	}
	body, ok := decodeJSON[struct {
		RequestID string `json:"request_id"`
	}](w, r)
	if !ok {
		return
	}
	stopped, err := s.rooms.Stop(r.Context(), mailViewer(r), r.PathValue("id"), body.RequestID)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"stopped": stopped})
}

func (s *Server) handleRoomExtend(w http.ResponseWriter, r *http.Request) {
	if !s.requireRooms(w) {
		return
	}
	view, err := s.rooms.Extend(r.Context(), mailViewer(r), r.PathValue("id"))
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleRoomDecisions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireRooms(w) {
		return
	}
	decisions, err := s.rooms.Decisions(r.Context(), mailViewer(r), r.PathValue("id"))
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"decisions": decisions})
}

func (s *Server) handleRoomDecisionAdd(w http.ResponseWriter, r *http.Request) {
	if !s.requireRooms(w) {
		return
	}
	body, ok := decodeJSON[struct {
		Text string `json:"text"`
		Seq  int64  `json:"seq"`
	}](w, r)
	if !ok {
		return
	}
	decision, err := s.rooms.RecordDecision(r.Context(), mailViewer(r), r.PathValue("id"), body.Text, body.Seq)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, decision)
}

func (s *Server) handleRoomTurns(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireRooms(w) {
		return
	}
	turns, err := s.rooms.Turns(r.Context(), mailViewer(r), r.PathValue("id"))
	if err != nil {
		writeMailError(w, err)
		return
	}
	if turns == nil {
		turns = []core.RoomTurn{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"turns": turns})
}

func (s *Server) handleRoomsElsewhere(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireRooms(w) {
		return
	}
	rooms, err := s.rooms.Elsewhere(r.Context(), mailViewer(r))
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rooms": rooms})
}

func (s *Server) handleRoomElsewhereGrant(w http.ResponseWriter, r *http.Request) {
	if !s.requireRooms(w) {
		return
	}
	body, ok := decodeJSON[struct {
		Grant string `json:"grant"`
	}](w, r)
	if !ok {
		return
	}
	remote, err := s.rooms.SetElsewhereGrant(r.Context(), mailViewer(r), r.PathValue("id"), body.Grant)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, remote)
}

func (s *Server) handleRoomElsewhereAnswer(w http.ResponseWriter, r *http.Request) {
	if !s.requireRooms(w) {
		return
	}
	var body struct {
		Grant string `json:"grant"`
	}
	if r.ContentLength != 0 {
		if !decodeJSONInto(w, r, &body) {
			return
		}
	}
	accept := strings.HasSuffix(r.URL.Path, "/accept")
	remote, err := s.rooms.AnswerInvitation(r.Context(), mailViewer(r), r.PathValue("id"), accept, body.Grant)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, remote)
}

func (s *Server) handleRoomElsewhereLeave(w http.ResponseWriter, r *http.Request) {
	if !s.requireRooms(w) {
		return
	}
	remote, err := s.rooms.LeaveElsewhere(r.Context(), mailViewer(r), r.PathValue("id"))
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, remote)
}
