package server

import (
	"context"
	"net/http"
	"strings"
	"sync"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/mailbox"
	"github.com/wangning19940904/AgentMux/network"
)

// The Agent Network's controls (design §6): the mailbox applies them, and
// this file turns them on and serves what a signed-in person changes about
// them under /api/v1/network/. No agent and no peer hub reaches these
// routes.

// ContactPairs finds the two addresses of a network contact by its id.
type ContactPairs func(ctx context.Context, id string) (local, remote string, ok bool, err error)

// networkPolicyState is the controls' share of the server. Its zero value
// is ready.
type networkPolicyState struct {
	mu       sync.Mutex
	policy   *mailbox.Policy
	contacts ContactPairs
}

// setupNetworkPolicy turns the controls on in this machine's mailbox.
func (s *Server) setupNetworkPolicy() {
	if s.mail == nil || s.st == nil {
		return
	}
	policy := mailbox.NewPolicy(mailbox.PolicyOptions{
		Store: s.st, Cards: func() network.CardBook { return s.NetworkCards() },
	})
	s.netPolicy.mu.Lock()
	s.netPolicy.policy = policy
	s.netPolicy.mu.Unlock()
	s.mail.SetPolicy(policy)
}

// NetworkHubLimits are the hub's effective limits: the defaults tightened by
// what its administrators set. The contact-request limits read them here.
func (s *Server) NetworkHubLimits(ctx context.Context) core.NetworkLimits {
	s.netPolicy.mu.Lock()
	policy := s.netPolicy.policy
	s.netPolicy.mu.Unlock()
	if policy == nil {
		return core.DefaultNetworkLimits()
	}
	return policy.HubLimits(ctx)
}

// SetNetworkContactPairs lets the contact limits route find network
// contacts by their own ids, besides the mailbox's contacts.
func (s *Server) SetNetworkContactPairs(find ContactPairs) {
	s.netPolicy.mu.Lock()
	s.netPolicy.contacts = find
	s.netPolicy.mu.Unlock()
}

func (s *Server) registerNetworkPolicyRoutes() {
	s.mux.HandleFunc("GET /api/v1/network/policy", s.handleNetworkPolicy)
	s.mux.HandleFunc("PUT /api/v1/network/policy", s.handleNetworkPolicySet)
	s.mux.HandleFunc("GET /api/v1/network/contacts/{id}/limits", s.handleNetworkContactLimits)
	s.mux.HandleFunc("PUT /api/v1/network/contacts/{id}/limits", s.handleNetworkContactLimitsSet)
	s.mux.HandleFunc("GET /api/v1/network/blocks", s.handleNetworkBlocks)
	s.mux.HandleFunc("POST /api/v1/network/blocks", s.handleNetworkBlockAdd)
	s.mux.HandleFunc("DELETE /api/v1/network/blocks", s.handleNetworkBlockRemove)
	s.mux.HandleFunc("DELETE /api/v1/network/blocks/{id}", s.handleNetworkBlockRemove)
	s.mux.HandleFunc("GET /api/v1/network/threads", s.handleNetworkThreads)
	s.mux.HandleFunc("POST /api/v1/network/threads/{id}/extend", s.handleNetworkThreadExtend)
}

// networkPolicyMemberRoute reports whether a member account may call one of
// these routes. The mailbox narrows each to what the member owns; the hub's
// own limits stay with administrators.
func networkPolicyMemberRoute(method, path string) bool {
	rest, found := strings.CutPrefix(path, "/api/v1/network/")
	if !found {
		return false
	}
	parts := strings.Split(rest, "/")
	switch {
	case rest == "blocks":
		return method == http.MethodGet || method == http.MethodPost || method == http.MethodDelete
	case len(parts) == 2 && parts[0] == "blocks" && parts[1] != "":
		return method == http.MethodDelete
	case rest == "threads":
		return method == http.MethodGet
	case len(parts) == 3 && parts[0] == "threads" && parts[1] != "" && parts[2] == "extend":
		return method == http.MethodPost
	case len(parts) == 3 && parts[0] == "contacts" && parts[1] != "" && parts[2] == "limits":
		return method == http.MethodGet || method == http.MethodPut
	}
	return false
}

func (s *Server) handleNetworkPolicy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireMailbox(w) {
		return
	}
	view, err := s.mail.HubPolicy(r.Context(), mailViewer(r))
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleNetworkPolicySet(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailbox(w) {
		return
	}
	body, ok := decodeJSON[struct {
		Limits core.NetworkLimits            `json:"limits"`
		Cards  map[string]core.NetworkLimits `json:"cards"`
	}](w, r)
	if !ok {
		return
	}
	view, err := s.mail.SetHubPolicy(r.Context(), mailViewer(r), body.Limits, body.Cards)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// contactSides finds a contact by id, as a mailbox contact or a network
// contact, and orders its addresses as the viewer's side and the other.
func (s *Server) contactSides(r *http.Request, viewer mailbox.Viewer, want string) (string, string, error) {
	id := strings.TrimSpace(r.PathValue("id"))
	contact, err := s.st.GetMailContactByID(r.Context(), id)
	if err != nil {
		return "", "", err
	}
	if contact != nil {
		return s.mail.ContactSides(r.Context(), viewer, contact.A, contact.B, want)
	}
	s.netPolicy.mu.Lock()
	find := s.netPolicy.contacts
	s.netPolicy.mu.Unlock()
	if find != nil {
		local, remote, found, err := find(r.Context(), id)
		if err != nil {
			return "", "", err
		}
		if found {
			return s.mail.ContactSides(r.Context(), viewer, local, remote, firstNonEmptyString(want, local))
		}
	}
	return "", "", mailbox.Refuse("there is no contact %q", id)
}

func (s *Server) handleNetworkContactLimits(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireMailbox(w) {
		return
	}
	viewer := mailViewer(r)
	local, remote, err := s.contactSides(r, viewer, r.URL.Query().Get("local"))
	if err != nil {
		writeMailError(w, err)
		return
	}
	view, err := s.mail.ContactPolicy(r.Context(), viewer, local, remote)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleNetworkContactLimitsSet(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailbox(w) {
		return
	}
	body, ok := decodeJSON[struct {
		Local  string             `json:"local"`
		Limits core.NetworkLimits `json:"limits"`
		Grant  string             `json:"grant"`
	}](w, r)
	if !ok {
		return
	}
	viewer := mailViewer(r)
	local, remote, err := s.contactSides(r, viewer, body.Local)
	if err != nil {
		writeMailError(w, err)
		return
	}
	view, err := s.mail.SetContactPolicy(r.Context(), viewer, local, remote, body.Limits, body.Grant)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleNetworkBlocks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireMailbox(w) {
		return
	}
	blocks, err := s.mail.Blocks(r.Context(), mailViewer(r))
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, blocks)
}

func (s *Server) handleNetworkBlockAdd(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailbox(w) {
		return
	}
	body, ok := decodeJSON[struct {
		Scope    string `json:"scope"`
		Value    string `json:"value"`
		Note     string `json:"note"`
		Everyone bool   `json:"everyone"`
	}](w, r)
	if !ok {
		return
	}
	block, err := s.mail.AddBlock(r.Context(), mailViewer(r), body.Scope, body.Value, body.Note, body.Everyone)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, block)
}

func (s *Server) handleNetworkBlockRemove(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailbox(w) {
		return
	}
	id := firstNonEmptyString(r.PathValue("id"), r.URL.Query().Get("id"))
	if strings.TrimSpace(id) == "" {
		writeErr(w, http.StatusBadRequest, "id is required")
		return
	}
	if err := s.mail.RemoveBlock(r.Context(), mailViewer(r), id); err != nil {
		writeMailError(w, err)
		return
	}
	writeOK(w)
}

func (s *Server) handleNetworkThreads(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireMailbox(w) {
		return
	}
	threads, err := s.mail.Threads(r.Context(), mailViewer(r))
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, threads)
}

func (s *Server) handleNetworkThreadExtend(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailbox(w) {
		return
	}
	thread, err := s.mail.ExtendThread(r.Context(), mailViewer(r), r.PathValue("id"))
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, thread)
}
