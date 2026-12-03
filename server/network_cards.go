package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/mailbox"
	"github.com/wangning19940904/AgentMux/network"
)

// Cards of the Agent Network (docs/architecture/agent-network.md §4): the
// card service, what the server tells it about the parties behind cards,
// and the routes a person manages cards with. Peering is in
// network_peers.go, the network listener in network_listener.go.

// setupNetwork creates the card and peering services when there is a store,
// and hands them to the mailbox and to the parts that read cards.
func (s *Server) setupNetwork() {
	if s.st == nil {
		return
	}
	self := func(ctx context.Context) (*network.Identity, core.HubDescriptor, error) {
		identity, _, err := s.NetworkIdentity(ctx)
		if err != nil {
			return nil, core.HubDescriptor{}, err
		}
		descriptor, err := s.NetworkDescriptor(ctx)
		return identity, descriptor, err
	}
	cards := network.NewCards(network.CardsOptions{Store: s.st, Self: self, Subjects: networkSubjects{server: s},
		A2AURL: func(ctx context.Context, handle string) string { return network.A2AURL(s.a2aBase(ctx).url, handle) }})
	peering := network.NewPeering(network.PeeringOptions{Store: s.st, Cards: cards, Self: self, Log: s.log})
	cards.SetChanged(peering.CardChanged)
	if s.mail != nil {
		peering.SetMail(s.mail)
		s.mail.SetPeers(peering)
	}
	gateway := s.newA2AGateway(cards)
	s.connectNetworkRooms(peering)
	s.net.mu.Lock()
	s.net.cardService, s.net.peering, s.net.a2a = cards, peering, gateway
	s.net.mu.Unlock()
	s.SetNetworkCards(cards)
	// The controls (network_policy.go): contact requests are limited by the
	// hub's configured limits, and the contact limits route finds network
	// contacts by their own ids.
	peering.SetLimits(s.NetworkHubLimits)
	s.SetNetworkContactPairs(s.networkContactPair)
	s.registerNetworkPeeringMux()
	gateway.Register(s.NetworkMux())
}

func (s *Server) networkServices() (*network.Cards, *network.Peering) {
	s.net.mu.Lock()
	defer s.net.mu.Unlock()
	return s.net.cardService, s.net.peering
}

// SetNetworkLimits sets where the hub's limits on other owners come from.
func (s *Server) SetNetworkLimits(limits func(context.Context) core.NetworkLimits) {
	if _, peering := s.networkServices(); peering != nil {
		peering.SetLimits(limits)
	}
}

// SetNetworkHubBlocked sets how the hub decides that another hub is blocked.
func (s *Server) SetNetworkHubBlocked(blocked func(ctx context.Context, hubID string) (bool, error)) {
	if _, peering := s.networkServices(); peering != nil {
		peering.SetBlocked(blocked)
	}
}

func (s *Server) requireNetwork(w http.ResponseWriter) (*network.Cards, *network.Peering, bool) {
	cards, peering := s.networkServices()
	if cards == nil || peering == nil || s.mail == nil {
		serviceUnavailable(w, "the Agent Network")
		return nil, nil, false
	}
	return cards, peering, true
}

func writeNetworkError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, network.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, mailbox.ErrForbidden):
		writeErr(w, http.StatusForbidden, "you cannot do this for a card you do not own")
	case network.IsProblem(err), mailbox.IsRefusal(err):
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}

// ownsNetwork reports whether the viewer answers for what an account owns:
// administrators answer for everything.
func ownsNetwork(viewer mailbox.Viewer, ownerAccountID string) bool {
	return viewer.Admin || (ownerAccountID != "" && ownerAccountID == viewer.Owner)
}

func (s *Server) registerNetworkCardRoutes() {
	s.mux.HandleFunc("GET /api/v1/network/cards", s.handleNetworkCards)
	s.mux.HandleFunc("POST /api/v1/network/cards", s.handleNetworkCardCreate)
	s.mux.HandleFunc("POST /api/v1/network/cards/import", s.handleNetworkCardImport)
	s.mux.HandleFunc("GET /api/v1/network/cards/{id}", s.handleNetworkCard)
	s.mux.HandleFunc("PUT /api/v1/network/cards/{id}", s.handleNetworkCardUpdate)
	s.mux.HandleFunc("DELETE /api/v1/network/cards/{id}", s.handleNetworkCardDelete)
	s.mux.HandleFunc("GET /api/v1/network/cards/{id}/share", s.handleNetworkCardShare)
	s.mux.HandleFunc("GET /api/v1/network/cards/{id}/a2a", s.handleNetworkCardA2A)
	s.mux.HandleFunc("POST /api/v1/network/cards/{id}/a2a/keys", s.handleNetworkA2AKeyIssue)
	s.mux.HandleFunc("DELETE /api/v1/network/cards/{id}/a2a/keys/{key}", s.handleNetworkA2AKeyRevoke)
	s.mux.HandleFunc("GET /api/v1/network/contact-suggestions", s.handleNetworkContactSuggestions)
	s.mux.HandleFunc("GET /api/v1/network/remote-cards", s.handleNetworkRemoteCards)
	s.mux.HandleFunc("DELETE /api/v1/network/remote-cards/{id}", s.handleNetworkRemoteCardDelete)
}

// networkCardView is a local card as the Console shows it. A card of
// another owner, listed because it is visible on the hub, leaves out the
// address behind it.
type networkCardView struct {
	core.Card
	Address string `json:"address"`
	Mine    bool   `json:"mine"`
	// A2A is the card's A2A address as its owner sees it (network_a2a.go).
	A2A *networkCardA2A `json:"a2a,omitempty"`
}

func (s *Server) cardView(ctx context.Context, viewer mailbox.Viewer, card core.Card) networkCardView {
	view := networkCardView{Card: card, Mine: ownsNetwork(viewer, card.OwnerAccountID)}
	if descriptor, err := s.NetworkDescriptor(ctx); err == nil {
		view.Address = card.Address(descriptor.HubID)
	}
	if !view.Mine {
		view.Subject, view.OwnerAccountID, view.Directories = "", "", nil
	} else {
		view.A2A = s.cardA2A(ctx, card)
	}
	return view
}

func (s *Server) handleNetworkCards(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cards, _, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	viewer := mailViewer(r)
	all, err := cards.ListLocalCards(r.Context())
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	out := []networkCardView{}
	for _, card := range all {
		listed := card.Visibility == core.CardVisibilityHub || card.Visibility == core.CardVisibilityDirectory
		if ownsNetwork(viewer, card.OwnerAccountID) || listed {
			// What the hub writes on a card follows its agent, such as the
			// A2A address once A2A is turned on.
			if refreshed, err := cards.Refresh(r.Context(), card); err == nil {
				card = refreshed
			}
			out = append(out, s.cardView(r.Context(), viewer, card))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleNetworkCardCreate(w http.ResponseWriter, r *http.Request) {
	cards, _, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	draft, ok := decodeJSON[network.CardDraft](w, r)
	if !ok {
		return
	}
	viewer := mailViewer(r)
	if subject := strings.TrimSpace(derefString(draft.Subject)); subject != "" {
		controlled, err := s.mail.Controlled(r.Context(), viewer)
		if err != nil {
			writeNetworkError(w, err)
			return
		}
		if !slices.Contains(controlled, subject) {
			writeErr(w, http.StatusForbidden, "you can publish a card only for yourself or an agent you own")
			return
		}
	}
	card, err := cards.Create(r.Context(), draft, viewer.Owner)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	s.networkCardsChanged()
	writeJSON(w, http.StatusOK, s.cardView(r.Context(), viewer, *card))
}

// ownedCard returns a local card the viewer owns, or writes why not.
func (s *Server) ownedCard(w http.ResponseWriter, r *http.Request, cards *network.Cards) (*core.Card, bool) {
	card, err := cards.LocalCard(r.Context(), r.PathValue("id"))
	if err != nil {
		writeNetworkError(w, err)
		return nil, false
	}
	if card == nil {
		writeNetworkError(w, network.ErrNotFound)
		return nil, false
	}
	if !ownsNetwork(mailViewer(r), card.OwnerAccountID) {
		writeNetworkError(w, mailbox.ErrForbidden)
		return nil, false
	}
	return card, true
}

func (s *Server) handleNetworkCard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cards, _, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	if card, ok := s.ownedCard(w, r, cards); ok {
		writeJSON(w, http.StatusOK, s.cardView(r.Context(), mailViewer(r), *card))
	}
}

func (s *Server) handleNetworkCardUpdate(w http.ResponseWriter, r *http.Request) {
	cards, _, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	card, ok := s.ownedCard(w, r, cards)
	if !ok {
		return
	}
	draft, ok := decodeJSON[network.CardDraft](w, r)
	if !ok {
		return
	}
	updated, err := cards.Update(r.Context(), card.ID, draft)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	s.networkCardsChanged()
	writeJSON(w, http.StatusOK, s.cardView(r.Context(), mailViewer(r), *updated))
}

func (s *Server) handleNetworkCardDelete(w http.ResponseWriter, r *http.Request) {
	cards, _, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	card, ok := s.ownedCard(w, r, cards)
	if !ok {
		return
	}
	if err := cards.Delete(r.Context(), card.ID); err != nil {
		writeNetworkError(w, err)
		return
	}
	s.networkCardsChanged()
	writeOK(w)
}

// handleNetworkCardShare returns a card as it is shared: the signed document
// and the link a person pastes.
func (s *Server) handleNetworkCardShare(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cards, _, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	card, ok := s.ownedCard(w, r, cards)
	if !ok {
		return
	}
	if card.Visibility == core.CardVisibilityPrivate {
		writeErr(w, http.StatusUnprocessableEntity, "this card is private; set its visibility to link or wider to share it")
		return
	}
	document, err := cards.Document(r.Context(), *card)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	link, err := network.CardLink(document)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"document": document, "link": link})
}

// networkCardImport is what a person needs to judge a card they were given.
type networkCardImport struct {
	Card        core.RemoteCard `json:"card"`
	Address     string          `json:"address"`
	HubID       string          `json:"hub_id"`
	HubName     string          `json:"hub_name,omitempty"`
	Fingerprint string          `json:"fingerprint"`
	// Pin is new, known, pinned or key_changed (network.Pin*).
	Pin      string `json:"pin"`
	Verified bool   `json:"verified"`
}

func (s *Server) handleNetworkCardImport(w http.ResponseWriter, r *http.Request) {
	cards, peering, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	body, ok := decodeJSON[struct {
		Card     string             `json:"card"`
		Document *core.CardDocument `json:"document"`
	}](w, r)
	if !ok {
		return
	}
	var document core.CardDocument
	switch {
	case body.Document != nil:
		document = *body.Document
	case strings.TrimSpace(body.Card) != "":
		parsed, err := network.ParseCard(body.Card)
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		document = parsed
	default:
		writeErr(w, http.StatusBadRequest, "paste a card link or its JSON")
		return
	}
	signKey, _, err := network.CheckDescriptor(document.Hub)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "the card does not verify: "+err.Error())
		return
	}
	viewer := mailViewer(r)
	saved, err := cards.SaveRemoteCard(r.Context(), document, core.RemoteCardFromLink, viewer.Owner)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	pin, err := peering.Inspect(r.Context(), document.Hub)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, networkCardImport{
		Card: *saved, Address: saved.Address(), HubID: saved.HubID, HubName: document.Hub.Name,
		Fingerprint: network.Fingerprint(signKey), Pin: pin, Verified: true,
	})
}

// remoteCardVisible reports whether a member may see a remote card: one
// they brought in, or one a contact of theirs is with.
func (s *Server) remoteCardVisible(ctx context.Context, viewer mailbox.Viewer, card core.RemoteCard, contacts []core.NetworkContact) bool {
	if viewer.Admin || (card.ImportedBy != "" && card.ImportedBy == viewer.Owner) {
		return true
	}
	for _, contact := range contacts {
		if contact.RemoteHubID == card.HubID && contact.RemoteHandle == card.Handle && ownsNetwork(viewer, contact.OwnerAccountID) {
			return true
		}
	}
	return false
}

func (s *Server) handleNetworkRemoteCards(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cards, peering, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	all, err := cards.ListRemoteCards(r.Context())
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	contacts, err := peering.Contacts(r.Context())
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	viewer := mailViewer(r)
	out := []core.RemoteCard{}
	for _, card := range all {
		if s.remoteCardVisible(r.Context(), viewer, card, contacts) {
			out = append(out, card)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleNetworkRemoteCardDelete(w http.ResponseWriter, r *http.Request) {
	cards, _, ok := s.requireNetwork(w)
	if !ok {
		return
	}
	card, err := cards.RemoteCard(r.Context(), r.PathValue("id"))
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	if card == nil {
		writeNetworkError(w, network.ErrNotFound)
		return
	}
	viewer := mailViewer(r)
	if !viewer.Admin && (card.ImportedBy == "" || card.ImportedBy != viewer.Owner) {
		writeNetworkError(w, mailbox.ErrForbidden)
		return
	}
	if err := cards.DeleteRemoteCard(r.Context(), card.ID); err != nil {
		writeNetworkError(w, err)
		return
	}
	writeOK(w)
}

// handleNetworkCardDocument serves a shared card on the network listener to
// anyone who holds its link. A private card is not found.
func (s *Server) handleNetworkCardDocument(w http.ResponseWriter, r *http.Request) {
	cards, _ := s.networkServices()
	if cards == nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	card, err := cards.LocalCardByHandle(r.Context(), r.PathValue("handle"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "the card could not be read")
		return
	}
	if card == nil || card.Visibility == core.CardVisibilityPrivate {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	document, err := cards.Document(r.Context(), *card)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "the card could not be signed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, document)
}

// networkSubjects tells the card service about the parties behind cards.
type networkSubjects struct{ server *Server }

func (n networkSubjects) Subject(ctx context.Context, address string) (*network.CardSubject, error) {
	parsed, ok := core.ParseMailAddress(address)
	if !ok || core.IsHubID(parsed.Machine) || parsed.Machine == core.MailHub || core.IsA2ACaller(address) {
		return nil, nil
	}
	parties, err := mailDirectory(n).Parties(ctx)
	if err != nil {
		return nil, err
	}
	for _, party := range parties {
		if party.Address != parsed.String() {
			continue
		}
		subject := &network.CardSubject{
			Address: party.Address, Kind: party.Kind, Name: party.Name, Description: party.Description,
			OwnerAccountID: party.Owner, OwnerName: party.OwnerName,
		}
		if subject.OwnerName == "" && subject.OwnerAccountID == "" {
			if _, record, err := n.server.NetworkIdentity(ctx); err == nil && record != nil {
				subject.OwnerName = record.Name
			}
		}
		if party.Kind == core.MailPartyAgent {
			subject.Capabilities, subject.Avatar = n.server.networkCapabilities(ctx, parsed)
			if agent := n.server.networkAgent(ctx, parsed); agent != nil {
				subject.A2A = agent.A2A
			}
			if parsed.Machine == "" && n.server.superAgents != nil {
				subject.Persona = n.server.superAgents.PersonaSummary(parsed.ID)
			}
		}
		return subject, nil
	}
	return nil, nil
}

// networkCapabilities derives what a card says an agent can do from the
// agent's configuration: the framework it routes with, the frameworks its
// workers run, the kinds of machine they run on, and its approval mode.
func (s *Server) networkCapabilities(ctx context.Context, address core.MailAddress) (core.CardCapabilities, string) {
	agent := s.networkAgent(ctx, address)
	if agent == nil {
		return core.CardCapabilities{}, ""
	}
	capabilities := core.CardCapabilities{Runtime: agent.RouterRuntime, ApprovalMode: agent.AutoWorkerApprovalMode}
	if address.Machine != "" {
		capabilities.Machines = []string{"linked"}
	} else {
		capabilities.Machines = []string{"local"}
	}
	if router := s.agentInstance(ctx, agent.RouterAgentID); router != nil {
		capabilities.Runtime = firstNonEmptyString(capabilities.Runtime, router.RuntimeID)
		capabilities.ApprovalMode = firstNonEmptyString(capabilities.ApprovalMode, router.DefaultApprovalMode)
	}
	tools := slices.Clone(agent.WorkerRuntimes)
	for _, worker := range agent.Workers {
		if instance := s.agentInstance(ctx, worker.AgentID); instance != nil && instance.RuntimeID != "" {
			tools = append(tools, instance.RuntimeID)
		}
		if worker.HostID != "" {
			capabilities.Machines = append(capabilities.Machines, "linked")
		}
	}
	for _, machine := range agent.WorkerMachines {
		switch {
		case machine.HostID == "":
			capabilities.Machines = append(capabilities.Machines, "local")
		case s.linkHub != nil && s.isLinkedDevice(ctx, machine.HostID):
			capabilities.Machines = append(capabilities.Machines, "linked")
		default:
			capabilities.Machines = append(capabilities.Machines, "ssh")
		}
	}
	capabilities.Tools = sortedUnique(tools)
	capabilities.Machines = sortedUnique(capabilities.Machines)
	return capabilities, agent.Avatar
}

// networkAgent finds an agent's configuration: this machine's own, or what
// a linked machine reported.
func (s *Server) networkAgent(ctx context.Context, address core.MailAddress) *core.SuperAgent {
	var agents []core.SuperAgent
	if address.Machine == "" {
		if s.superAgents == nil {
			return nil
		}
		stored, err := s.superAgents.Stored(ctx)
		if err != nil {
			return nil
		}
		agents = stored
	} else {
		payload, _, ok, err := s.st.DeviceReportedResponse(ctx, address.Machine, "/api/v1/super-agents")
		if err != nil || !ok || json.Unmarshal(payload, &agents) != nil {
			return nil
		}
	}
	for i := range agents {
		if agents[i].ID == address.ID {
			return &agents[i]
		}
	}
	return nil
}

func (s *Server) agentInstance(ctx context.Context, id string) *core.AgentInstance {
	if id == "" {
		return nil
	}
	instance, err := s.st.GetAgentInstance(ctx, id)
	if err != nil {
		return nil
	}
	return instance
}

func (s *Server) isLinkedDevice(ctx context.Context, id string) bool {
	device, err := s.st.GetDevice(ctx, id)
	return err == nil && device != nil
}

func sortedUnique(values []string) []string {
	out := []string{}
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) == 0 {
		return nil
	}
	return out
}
