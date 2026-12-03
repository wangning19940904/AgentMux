package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/mailbox"
	"github.com/wangning19940904/AgentMux/network"
)

// Peering of the Agent Network (docs/architecture/agent-network.md §5): the
// routes a person manages this hub's place on the network with, and the
// routes other hubs reach on the network listener.

const maxEnvelopeBytes = 1 << 20

func (s *Server) registerNetworkPeeringRoutes() {
	s.mux.HandleFunc("GET /api/v1/network/hub", s.handleNetworkHub)
	s.mux.HandleFunc("PUT /api/v1/network/hub", s.handleNetworkHubUpdate)
	s.mux.HandleFunc("GET /api/v1/network/peers", s.handleNetworkPeers)
	s.mux.HandleFunc("POST /api/v1/network/peers/{hub_id}/repin", s.handleNetworkPeerRepin)
	s.mux.HandleFunc("DELETE /api/v1/network/peers/{hub_id}", s.handleNetworkPeerForget)
	s.mux.HandleFunc("GET /api/v1/network/contacts", s.handleNetworkContacts)
	s.mux.HandleFunc("POST /api/v1/network/contacts", s.handleNetworkContactRequest)
	s.mux.HandleFunc("DELETE /api/v1/network/contacts/{id}", s.handleNetworkContactEnd)
	s.mux.HandleFunc("GET /api/v1/network/requests", s.handleNetworkRequests)
	s.mux.HandleFunc("POST /api/v1/network/requests/{id}/accept", s.handleNetworkRequestAnswer)
	s.mux.HandleFunc("POST /api/v1/network/requests/{id}/decline", s.handleNetworkRequestAnswer)
	s.registerNetworkCardRoutes()
}

// registerNetworkPeeringMux puts the routes other hubs call on the network
// listener's mux. Each authenticates by signature, or serves only what a
// card's link already made public.
func (s *Server) registerNetworkPeeringMux() {
	mux := s.NetworkMux()
	mux.HandleFunc("GET /network/v1/hub", s.handleNetworkHubDescriptor)
	mux.HandleFunc("GET /network/v1/cards/{handle}", s.handleNetworkCardDocument)
	mux.HandleFunc("POST "+network.InboxPath, s.handleNetworkInbox)
}

// networkPeeringMemberRoute lists the network routes a member account may
// call. Their handlers narrow every call to what the member owns; the hub's
// own settings and the pinning of peers stay with the administrators.
func networkPeeringMemberRoute(method, path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/v1/network/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	for _, part := range parts {
		if part == "" {
			return false
		}
	}
	is := func(methods ...string) bool {
		for _, allowed := range methods {
			if method == allowed {
				return true
			}
		}
		return false
	}
	switch {
	case len(parts) == 1 && (parts[0] == "hub" || parts[0] == "peers" || parts[0] == "requests" || parts[0] == "remote-cards"):
		return is(http.MethodGet)
	case len(parts) == 1 && (parts[0] == "cards" || parts[0] == "contacts"):
		return is(http.MethodGet, http.MethodPost)
	case len(parts) == 2 && parts[0] == "cards" && parts[1] == "import":
		return is(http.MethodPost)
	case len(parts) == 2 && parts[0] == "cards":
		return is(http.MethodGet, http.MethodPut, http.MethodDelete)
	case len(parts) == 3 && parts[0] == "cards" && (parts[2] == "share" || parts[2] == "a2a"):
		return is(http.MethodGet)
	case len(parts) == 4 && parts[0] == "cards" && parts[2] == "a2a" && parts[3] == "keys":
		return is(http.MethodPost)
	case len(parts) == 5 && parts[0] == "cards" && parts[2] == "a2a" && parts[3] == "keys":
		return is(http.MethodDelete)
	case len(parts) == 1 && parts[0] == "contact-suggestions":
		return is(http.MethodGet)
	case len(parts) == 2 && (parts[0] == "remote-cards" || parts[0] == "contacts"):
		return is(http.MethodDelete)
	case len(parts) == 3 && parts[0] == "requests" && (parts[2] == "accept" || parts[2] == "decline"):
		return is(http.MethodPost)
	}
	return false
}

// networkHubView is this hub as the Console shows it.
type networkHubView struct {
	HubID       string   `json:"hub_id"`
	Name        string   `json:"name,omitempty"`
	Endpoints   []string `json:"endpoints"`
	Fingerprint string   `json:"fingerprint"`
	// StoredEndpoints are what the Console set; ConfiguredEndpoints, from
	// config.toml, win over them.
	StoredEndpoints     []string `json:"stored_endpoints"`
	ConfiguredEndpoints []string `json:"configured_endpoints"`
	Listening           bool     `json:"listening"`
	ListenAddress       string   `json:"listen_address,omitempty"`
	// StoredListen is the listener address the Console set; ConfiguredListen,
	// [network] listen in config.toml, wins over it and the Console cannot
	// change it. ListenError says why StoredListen could not be opened.
	StoredListen     string `json:"stored_listen"`
	ConfiguredListen string `json:"configured_listen"`
	ListenError      string `json:"listen_error,omitempty"`
	Directory        bool   `json:"directory"`
}

func (s *Server) networkHub(ctx context.Context) (networkHubView, error) {
	identity, record, err := s.NetworkIdentity(ctx)
	if err != nil {
		return networkHubView{}, err
	}
	descriptor, err := s.NetworkDescriptor(ctx)
	if err != nil {
		return networkHubView{}, err
	}
	s.net.mu.Lock()
	listenAddress, listenError := s.net.listenAddress, s.net.listenError
	s.net.mu.Unlock()
	return networkHubView{
		HubID: identity.HubID, Name: record.Name, Endpoints: descriptor.Endpoints, Fingerprint: network.Fingerprint(identity.SignPublic),
		StoredEndpoints: nonNilList(record.Endpoints), ConfiguredEndpoints: nonNilList(s.cfg.Network.Endpoints),
		Listening: listenAddress != "", ListenAddress: listenAddress,
		StoredListen: record.Listen, ConfiguredListen: strings.TrimSpace(s.cfg.Network.Listen), ListenError: listenError,
		Directory: s.cfg.Network.Directory,
	}, nil
}

// normalizeNetworkListen checks a listener address from the Console: host:port,
// :port, or a bare port, which listens on every interface. Empty turns the
// listener off.
func normalizeNetworkListen(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if _, err := strconv.Atoi(value); err == nil {
		value = ":" + value
	}
	_, port, err := net.SplitHostPort(value)
	if err != nil {
		return "", fmt.Errorf("%s is not host:port or a port", value)
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return "", fmt.Errorf("%s is not a port from 1 to 65535", port)
	}
	return value, nil
}

func derefStrings(values *[]string) []string {
	if values == nil {
		return nil
	}
	return *values
}

func nonNilList(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func (s *Server) handleNetworkHub(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	hub, err := s.networkHub(r.Context())
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, hub)
}

func (s *Server) handleNetworkHubUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	// Each field is changed only when the body has it: the Hubs tab saves the
	// profile and turns the listener on or off separately.
	body, ok := decodeJSON[struct {
		Name      *string   `json:"name"`
		Endpoints *[]string `json:"endpoints"`
		Listen    *string   `json:"listen"`
	}](w, r)
	if !ok {
		return
	}
	var listen string
	if body.Listen != nil {
		var err error
		if listen, err = normalizeNetworkListen(*body.Listen); err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	}
	var endpoints []string
	if body.Endpoints != nil {
		endpoints = []string{}
	}
	for _, endpoint := range derefStrings(body.Endpoints) {
		endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
		if endpoint == "" {
			continue
		}
		parsed, err := url.Parse(endpoint)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			writeErr(w, http.StatusUnprocessableEntity, endpoint+" is not an http or https address")
			return
		}
		endpoints = append(endpoints, endpoint)
	}
	_, record, err := s.NetworkIdentity(r.Context())
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	if body.Listen != nil {
		if err := s.switchNetworkListen(r.Context(), listen); err != nil {
			switch {
			case errors.Is(err, errNetworkListenConfigured):
				writeErr(w, http.StatusConflict, err.Error())
			case errors.Is(err, errNetworkNeedsStore):
				writeNetworkError(w, err)
			default:
				writeErr(w, http.StatusUnprocessableEntity, "the network listener could not be opened at "+listen+": "+err.Error())
			}
			return
		}
	}
	if body.Name != nil || body.Endpoints != nil {
		name := record.Name
		if body.Name != nil {
			name = strings.TrimSpace(*body.Name)
		}
		if body.Endpoints == nil {
			endpoints = record.Endpoints
		}
		if err := s.st.SetNetworkProfile(r.Context(), name, endpoints); err != nil {
			writeNetworkError(w, err)
			return
		}
	}
	hub, err := s.networkHub(r.Context())
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, hub)
}

// handleNetworkPeers lists the hubs this one knows. A member sees the hubs
// their own contacts are with.
func (s *Server) handleNetworkPeers(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	_, peering, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	peers, err := peering.Peers(r.Context())
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	viewer := mailViewer(r)
	if viewer.Admin {
		writeJSON(w, http.StatusOK, peers)
		return
	}
	contacts, err := peering.Contacts(r.Context())
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	mine := map[string]bool{}
	for _, contact := range contacts {
		if ownsNetwork(viewer, contact.OwnerAccountID) {
			mine[contact.RemoteHubID] = true
		}
	}
	out := []core.Peer{}
	for _, peer := range peers {
		if mine[peer.HubID] {
			out = append(out, peer)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleNetworkPeerRepin(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	_, peering, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	peer, err := peering.Repin(r.Context(), r.PathValue("hub_id"))
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	s.mail.Wake()
	writeJSON(w, http.StatusOK, peer)
}

func (s *Server) handleNetworkPeerForget(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	_, peering, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	if err := peering.Forget(r.Context(), r.PathValue("hub_id")); err != nil {
		writeNetworkError(w, err)
		return
	}
	writeOK(w)
}

// viewerContacts lists the contacts of the viewer's cards that pass keep.
func (s *Server) viewerContacts(w http.ResponseWriter, r *http.Request, keep func(core.NetworkContact) bool) {
	w.Header().Set("Cache-Control", "no-store")
	_, peering, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	contacts, err := peering.Contacts(r.Context())
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	viewer := mailViewer(r)
	out := []core.NetworkContact{}
	for _, contact := range contacts {
		if ownsNetwork(viewer, contact.OwnerAccountID) && keep(contact) {
			out = append(out, contact)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleNetworkContacts(w http.ResponseWriter, r *http.Request) {
	s.viewerContacts(w, r, func(contact core.NetworkContact) bool { return contact.Status == core.NetworkContactAccepted })
}

// handleNetworkRequests lists requests waiting for an answer, both ways, and
// this hub's requests the other hub turned down or never answered.
func (s *Server) handleNetworkRequests(w http.ResponseWriter, r *http.Request) {
	s.viewerContacts(w, r, func(contact core.NetworkContact) bool {
		return contact.Status == core.NetworkContactPending ||
			((contact.Status == core.NetworkContactDeclined || contact.Status == core.NetworkContactExpired) && contact.Direction == core.NetworkContactOut)
	})
}

func (s *Server) handleNetworkContactRequest(w http.ResponseWriter, r *http.Request) {
	cards, peering, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	body, ok := decodeJSON[struct {
		LocalCard  string `json:"local_card"`
		RemoteCard string `json:"remote_card"`
		Note       string `json:"note"`
	}](w, r)
	if !ok {
		return
	}
	viewer := mailViewer(r)
	local, err := cards.LocalCard(r.Context(), strings.TrimSpace(body.LocalCard))
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	if local == nil {
		writeErr(w, http.StatusUnprocessableEntity, "choose one of your cards to ask with")
		return
	}
	if !ownsNetwork(viewer, local.OwnerAccountID) {
		writeNetworkError(w, mailbox.ErrForbidden)
		return
	}
	remote, err := cards.RemoteCard(r.Context(), strings.TrimSpace(body.RemoteCard))
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	if remote == nil {
		writeErr(w, http.StatusUnprocessableEntity, "import the other card first")
		return
	}
	contact, err := peering.RequestContact(r.Context(), *local, *remote, body.Note, viewer.Address)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	if current, err := peering.Contact(r.Context(), contact.ID); err == nil && current != nil {
		contact = current
	}
	writeJSON(w, http.StatusOK, contact)
}

// ownedContact returns a contact of one of the viewer's cards, or writes why
// not.
func (s *Server) ownedContact(w http.ResponseWriter, r *http.Request, peering *network.Peering) (*core.NetworkContact, bool) {
	contact, err := peering.Contact(r.Context(), r.PathValue("id"))
	if err != nil {
		writeNetworkError(w, err)
		return nil, false
	}
	if contact == nil {
		writeNetworkError(w, network.ErrNotFound)
		return nil, false
	}
	if !ownsNetwork(mailViewer(r), contact.OwnerAccountID) {
		writeNetworkError(w, mailbox.ErrForbidden)
		return nil, false
	}
	return contact, true
}

func (s *Server) handleNetworkContactEnd(w http.ResponseWriter, r *http.Request) {
	_, peering, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	contact, ok := s.ownedContact(w, r, peering)
	if !ok {
		return
	}
	ended, err := peering.End(r.Context(), contact.ID)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ended)
}

func (s *Server) handleNetworkRequestAnswer(w http.ResponseWriter, r *http.Request) {
	_, peering, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	contact, ok := s.ownedContact(w, r, peering)
	if !ok {
		return
	}
	answer := peering.Decline
	if strings.HasSuffix(r.URL.Path, "/accept") {
		answer = peering.Accept
	}
	answered, err := answer(r.Context(), contact.ID)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	s.mail.Wake()
	writeJSON(w, http.StatusOK, answered)
}

// networkContactPair resolves a network contact id (nct_…) to the two
// addresses its mail contact joins: the local subject and the remote
// address. ok is false for an id that is not a network contact. The
// controls resolve contact limits by it (Server.SetNetworkContactPairs).
func (s *Server) networkContactPair(ctx context.Context, id string) (local, remote string, ok bool, err error) {
	_, peering := s.networkServices()
	if peering == nil {
		return "", "", false, nil
	}
	contact, err := peering.Contact(ctx, strings.TrimSpace(id))
	if err != nil || contact == nil {
		return "", "", false, err
	}
	return contact.LocalAddress, contact.RemoteAddress, true, nil
}

// withNetworkParties adds the parties of other hubs that this hub's parties
// have accepted contacts with to the mail directory.
func (s *Server) withNetworkParties(ctx context.Context, parties []core.MailParty) ([]core.MailParty, error) {
	if gateway := s.a2aGateway(); gateway != nil {
		callers, err := gateway.Parties(ctx)
		if err != nil {
			return nil, err
		}
		parties = append(parties, callers...)
	}
	_, peering := s.networkServices()
	if peering == nil {
		return parties, nil
	}
	remote, err := peering.RemoteParties(ctx)
	if err != nil {
		return nil, err
	}
	return append(parties, remote...), nil
}

// handleNetworkHubDescriptor serves this hub's descriptor, signed by it.
func (s *Server) handleNetworkHubDescriptor(w http.ResponseWriter, r *http.Request) {
	identity, _, err := s.NetworkIdentity(r.Context())
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "this hub is not on the network")
		return
	}
	descriptor, err := s.NetworkDescriptor(r.Context())
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "this hub is not on the network")
		return
	}
	signature, err := identity.Sign(descriptor)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "the descriptor could not be signed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"descriptor": descriptor, "signature": signature})
}

// handleNetworkInbox takes one envelope from another hub.
func (s *Server) handleNetworkInbox(w http.ResponseWriter, r *http.Request) {
	_, peering := s.networkServices()
	if peering == nil {
		writeJSON(w, http.StatusServiceUnavailable, core.EnvelopeReply{Status: "retry", Reason: "this hub is not on the network"})
		return
	}
	var envelope core.Envelope
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEnvelopeBytes)).Decode(&envelope); err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, core.EnvelopeReply{Status: core.EnvelopeRefused, Reason: "this is not an envelope"})
		return
	}
	status, reply := peering.Receive(r.Context(), envelope, r.Header.Get(core.EnvelopeSignatureHeader))
	writeJSON(w, status, reply)
}
