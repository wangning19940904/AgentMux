package network

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
)

// Peering joins this hub to other hubs (design §5): the contacts between
// cards, the keys pinned for each peer, and the envelopes they trade.

// PeerStore is the part of the store peering keeps its records in.
type PeerStore interface {
	UpsertNetworkPeer(context.Context, core.Peer) error
	RecordNetworkPeerContact(ctx context.Context, hubID, problem string, at time.Time) error
	GetNetworkPeer(context.Context, string) (*core.Peer, error)
	ListNetworkPeers(context.Context) ([]core.Peer, error)
	DeleteNetworkPeer(context.Context, string) error

	SaveNetworkContact(context.Context, core.NetworkContact) error
	GetNetworkContact(context.Context, string) (*core.NetworkContact, error)
	GetNetworkContactByRequest(ctx context.Context, hubID, requestID string) (*core.NetworkContact, error)
	FindNetworkContact(ctx context.Context, localCardID, hubID, handle string) (*core.NetworkContact, error)
	ListNetworkContacts(context.Context) ([]core.NetworkContact, error)
	CountNetworkRequestsFromHub(ctx context.Context, hubID string, since time.Time) (int, error)
	CountNetworkRequestsForCard(ctx context.Context, cardID string, since time.Time) (int, error)

	ClaimNetworkEnvelope(ctx context.Context, fromHub, id, kind string, at time.Time) (*core.EnvelopeReply, error)
	FinishNetworkEnvelope(ctx context.Context, fromHub, id string, reply core.EnvelopeReply) error
	ReleaseNetworkEnvelope(ctx context.Context, fromHub, id string) error
	PruneNetworkIngress(ctx context.Context, before time.Time) error

	InsertNetworkOutbox(context.Context, core.NetworkOutboxItem) error
	ListNetworkOutbox(context.Context, int) ([]core.NetworkOutboxItem, error)
	FinishNetworkOutbox(ctx context.Context, id, problem string, at time.Time) error
	RecordNetworkOutboxAttempt(ctx context.Context, id, problem string) error

	UpsertMailContact(context.Context, core.MailContact) error
	GetMailContact(ctx context.Context, a, b string) (*core.MailContact, error)
	DeleteMailContact(context.Context, string) error
}

// Mail takes the messages other hubs send to this hub's parties.
type Mail interface {
	// AcceptFromPeer takes a message from a peer hub, written the way this
	// hub sees addresses: the recipient is a local address, the sender
	// agent:<handle>@<hub id>.
	AcceptFromPeer(ctx context.Context, hubID string, message core.MailMessage) error
}

// PeeringOptions holds the peering service's collaborators.
type PeeringOptions struct {
	Store PeerStore
	Cards *Cards
	Self  Self
	Mail  Mail
	// Limits are the hub's limits on what other owners may cause; nil is
	// core.DefaultNetworkLimits.
	Limits func(context.Context) core.NetworkLimits
	// Blocked reports whether this hub refuses everything from another hub.
	Blocked func(ctx context.Context, hubID string) (bool, error)
	Client  *http.Client
	Log     *slog.Logger
	Now     func() time.Time
}

// Peering is this hub's side of its links to other hubs.
type Peering struct {
	store  PeerStore
	cards  *Cards
	self   Self
	client *http.Client
	log    *slog.Logger
	now    func() time.Time
	wake   chan struct{}

	mu      sync.Mutex
	mail    Mail
	limits  func(context.Context) core.NetworkLimits
	blocked func(ctx context.Context, hubID string) (bool, error)
	rooms   RoomEnvelopes // room_envelopes.go
}

const (
	maxNoteRunes     = 1000
	outboxRetry      = 20 * time.Second
	outboxGiveUp     = 7 * 24 * time.Hour
	outboxBatch      = 100
	ingressKeep      = time.Hour
	requestWindow    = 24 * time.Hour
	endpointTimeout  = 15 * time.Second
	knownPeerTimeout = 5 * time.Second
)

// NewPeering makes the peering service.
func NewPeering(options PeeringOptions) *Peering {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	log := options.Log
	if log == nil {
		log = slog.Default()
	}
	client := options.Client
	if client == nil {
		client = &http.Client{Timeout: endpointTimeout}
	}
	return &Peering{
		store: options.Store, cards: options.Cards, self: options.Self, client: client, log: log, now: now,
		wake: make(chan struct{}, 1), mail: options.Mail, limits: options.Limits, blocked: options.Blocked,
	}
}

// SetMail sets who takes the messages of other hubs.
func (p *Peering) SetMail(mail Mail) {
	p.mu.Lock()
	p.mail = mail
	p.mu.Unlock()
}

// SetLimits sets where the hub's limits come from.
func (p *Peering) SetLimits(limits func(context.Context) core.NetworkLimits) {
	p.mu.Lock()
	p.limits = limits
	p.mu.Unlock()
}

// SetBlocked sets how the hub decides that another hub is blocked.
func (p *Peering) SetBlocked(blocked func(ctx context.Context, hubID string) (bool, error)) {
	p.mu.Lock()
	p.blocked = blocked
	p.mu.Unlock()
}

func (p *Peering) currentLimits(ctx context.Context) core.NetworkLimits {
	p.mu.Lock()
	limits := p.limits
	p.mu.Unlock()
	defaults := core.DefaultNetworkLimits()
	if limits == nil {
		return defaults
	}
	return defaults.Tighten(limits(ctx))
}

func (p *Peering) isBlocked(ctx context.Context, hubID string) (bool, error) {
	p.mu.Lock()
	blocked := p.blocked
	p.mu.Unlock()
	if blocked == nil {
		return false, nil
	}
	return blocked(ctx, hubID)
}

func (p *Peering) mailbox() Mail {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.mail
}

// Pin states of a hub, as a person judging a card sees them.
const (
	PinNew        = "new"         // this hub has never seen it
	PinKnown      = "known"       // seen, but no contact pinned its keys yet
	PinPinned     = "pinned"      // its keys are pinned and match
	PinKeyChanged = "key_changed" // its keys are pinned and these differ
)

// Inspect says what this hub knows of the hub a descriptor describes. A
// pinned hub that now presents other keys is marked, so its owner sees it.
func (p *Peering) Inspect(ctx context.Context, descriptor core.HubDescriptor) (string, error) {
	if _, _, err := CheckDescriptor(descriptor); err != nil {
		return "", problem("the hub's descriptor does not check: %v", err)
	}
	peer, err := p.store.GetNetworkPeer(ctx, descriptor.HubID)
	if err != nil {
		return "", err
	}
	switch {
	case peer == nil:
		return PinNew, nil
	case peer.PinnedAt == nil:
		return PinKnown, nil
	case sameKeys(*peer, descriptor):
		p.refreshEndpoints(ctx, *peer, descriptor)
		return PinPinned, nil
	}
	if err := p.markKeyChange(ctx, *peer, descriptor); err != nil {
		return "", err
	}
	return PinKeyChanged, nil
}

func sameKeys(peer core.Peer, descriptor core.HubDescriptor) bool {
	return peer.SignKey == descriptor.SignKey && peer.BoxKey == descriptor.BoxKey
}

func (p *Peering) markKeyChange(ctx context.Context, peer core.Peer, descriptor core.HubDescriptor) error {
	if peer.NewSignKey == descriptor.SignKey && peer.NewBoxKey == descriptor.BoxKey {
		return nil
	}
	now := p.now().UTC()
	peer.NewSignKey, peer.NewBoxKey, peer.KeyChangedAt = descriptor.SignKey, descriptor.BoxKey, &now
	peer.LastError = "this hub presented keys other than the pinned ones"
	p.log.Warn("network: a peer hub presented new keys", "hub", peer.HubID)
	return p.store.UpsertNetworkPeer(ctx, peer)
}

// refreshEndpoints takes a pinned hub's newer name and addresses.
func (p *Peering) refreshEndpoints(ctx context.Context, peer core.Peer, descriptor core.HubDescriptor) {
	if len(descriptor.Endpoints) == 0 || (strings.Join(peer.Endpoints, " ") == strings.Join(descriptor.Endpoints, " ") && peer.Name == descriptor.Name) {
		return
	}
	peer.Endpoints, peer.Name = descriptor.Endpoints, descriptor.Name
	if err := p.store.UpsertNetworkPeer(ctx, peer); err != nil {
		p.log.Warn("network: update peer addresses failed", "hub", peer.HubID, "err", err)
	}
}

// learn keeps a hub's descriptor for a hub whose keys are not pinned yet.
func (p *Peering) learn(ctx context.Context, descriptor core.HubDescriptor, status, source string) (*core.Peer, error) {
	peer, err := p.store.GetNetworkPeer(ctx, descriptor.HubID)
	if err != nil {
		return nil, err
	}
	if peer != nil && peer.PinnedAt != nil {
		if !sameKeys(*peer, descriptor) {
			if err := p.markKeyChange(ctx, *peer, descriptor); err != nil {
				return nil, err
			}
			return nil, problem("%s presented keys other than the ones pinned for it; its owner's hub must be re-pinned first", hubLabel(*peer))
		}
		p.refreshEndpoints(ctx, *peer, descriptor)
		return peer, nil
	}
	if peer == nil {
		peer = &core.Peer{HubID: descriptor.HubID, Status: status, Source: source, CreatedAt: p.now().UTC()}
	} else if peer.Status == core.PeerPendingIn && status == core.PeerPendingOut {
		peer.Status = status
	}
	peer.Name, peer.Endpoints, peer.SignKey, peer.BoxKey = descriptor.Name, nonNil(descriptor.Endpoints), descriptor.SignKey, descriptor.BoxKey
	if err := p.store.UpsertNetworkPeer(ctx, *peer); err != nil {
		return nil, err
	}
	return peer, nil
}

// pin trusts a peer's current keys from now on.
func (p *Peering) pin(ctx context.Context, peer core.Peer) error {
	if peer.PinnedAt == nil {
		now := p.now().UTC()
		peer.PinnedAt = &now
	}
	if peer.Status != core.PeerBlocked {
		peer.Status = core.PeerAccepted
	}
	return p.store.UpsertNetworkPeer(ctx, peer)
}

// Peers lists every hub this one knows.
func (p *Peering) Peers(ctx context.Context) ([]core.Peer, error) {
	return p.store.ListNetworkPeers(ctx)
}

// Peer returns one hub this one knows.
func (p *Peering) Peer(ctx context.Context, hubID string) (*core.Peer, error) {
	return p.store.GetNetworkPeer(ctx, hubID)
}

// Repin accepts the keys a peer presented in place of the pinned ones. It is
// the owner's decision alone.
func (p *Peering) Repin(ctx context.Context, hubID string) (*core.Peer, error) {
	peer, err := p.store.GetNetworkPeer(ctx, hubID)
	if err != nil {
		return nil, err
	}
	if peer == nil {
		return nil, ErrNotFound
	}
	if peer.NewSignKey == "" && peer.NewBoxKey == "" {
		return nil, problem("%s has presented no new keys", hubLabel(*peer))
	}
	if _, _, err := CheckDescriptor(core.HubDescriptor{HubID: peer.HubID, SignKey: peer.NewSignKey, BoxKey: peer.NewBoxKey}); err != nil {
		return nil, problem("the new keys do not belong to %s: %v", peer.HubID, err)
	}
	now := p.now().UTC()
	peer.SignKey, peer.BoxKey, peer.PinnedAt = peer.NewSignKey, peer.NewBoxKey, &now
	peer.NewSignKey, peer.NewBoxKey, peer.KeyChangedAt, peer.LastError = "", "", nil, ""
	if err := p.store.UpsertNetworkPeer(ctx, *peer); err != nil {
		return nil, err
	}
	p.Wake()
	return peer, nil
}

// Forget ends every contact with a hub and forgets the hub, so it can reach
// this one again only by a new request.
func (p *Peering) Forget(ctx context.Context, hubID string) error {
	peer, err := p.store.GetNetworkPeer(ctx, hubID)
	if err != nil {
		return err
	}
	if peer == nil {
		return ErrNotFound
	}
	contacts, err := p.store.ListNetworkContacts(ctx)
	if err != nil {
		return err
	}
	for _, contact := range contacts {
		if contact.RemoteHubID == hubID && (contact.Status == core.NetworkContactAccepted || contact.Status == core.NetworkContactPending) {
			if _, err := p.End(ctx, contact.ID); err != nil && !IsProblem(err) {
				return err
			}
		}
	}
	return p.store.DeleteNetworkPeer(ctx, hubID)
}

// Known reports whether a hub is a peer this one may send mail to.
func (p *Peering) Known(hubID string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), knownPeerTimeout)
	defer cancel()
	peer, err := p.store.GetNetworkPeer(ctx, hubID)
	return err == nil && peer != nil && peer.Status == core.PeerAccepted && peer.PinnedAt != nil
}

// Contacts lists every contact with what the remote card says about itself.
func (p *Peering) Contacts(ctx context.Context) ([]core.NetworkContact, error) {
	contacts, err := p.store.ListNetworkContacts(ctx)
	if err != nil {
		return nil, err
	}
	for i := range contacts {
		p.describe(ctx, &contacts[i])
	}
	return contacts, nil
}

// Contact returns one contact.
func (p *Peering) Contact(ctx context.Context, id string) (*core.NetworkContact, error) {
	contact, err := p.store.GetNetworkContact(ctx, id)
	if err != nil || contact == nil {
		return nil, err
	}
	p.describe(ctx, contact)
	return contact, nil
}

func (p *Peering) describe(ctx context.Context, contact *core.NetworkContact) {
	if contact.Direction == core.NetworkContactOut && contact.Status == core.NetworkContactPending &&
		p.now().Sub(contact.RequestedAt) > core.NetworkContactRequestExpiry {
		contact.Status = core.NetworkContactExpired
		contact.Problem = fmt.Sprintf("no answer in %d days; the other side may not have seen it. Ask again from the card to send a new request.",
			int(core.NetworkContactRequestExpiry.Hours()/24))
	}
	if card, err := p.cards.RemoteCardByAddress(ctx, contact.RemoteHubID, contact.RemoteHandle); err == nil && card != nil {
		contact.RemoteCardID = card.ID
		contact.RemoteName, contact.RemoteOwnerName = card.Document.Card.Name, card.Document.Card.OwnerName
		contact.RemoteHubName = card.Document.Hub.Name
	}
	if contact.RemoteHubName == "" {
		if peer, err := p.store.GetNetworkPeer(ctx, contact.RemoteHubID); err == nil && peer != nil {
			contact.RemoteHubName = peer.Name
		}
	}
}

// RemoteParties are the parties of other hubs this hub's parties have an
// accepted contact with, for the mail directory. Their owner is
// hub:<hub id>/<owner ref>, which no local party shares.
func (p *Peering) RemoteParties(ctx context.Context) ([]core.MailParty, error) {
	contacts, err := p.store.ListNetworkContacts(ctx)
	if err != nil {
		return nil, err
	}
	out, seen := []core.MailParty{}, map[string]bool{}
	for _, contact := range contacts {
		if contact.Status != core.NetworkContactAccepted || seen[contact.RemoteAddress] {
			continue
		}
		seen[contact.RemoteAddress] = true
		party := core.MailParty{Address: contact.RemoteAddress, Kind: core.MailPartyAgent, Name: contact.RemoteHandle,
			Owner: "hub:" + contact.RemoteHubID + "/", Online: true}
		if address, ok := core.ParseMailAddress(contact.RemoteAddress); ok {
			party.Kind = address.Kind
		}
		if card, err := p.cards.RemoteCardByAddress(ctx, contact.RemoteHubID, contact.RemoteHandle); err == nil && card != nil {
			public := card.Document.Card
			party.Name, party.Description, party.OwnerName = firstNonEmpty(public.Name, public.Handle), public.Description, public.OwnerName
			party.Owner += public.OwnerRef
			party.Machine = firstNonEmpty(card.Document.Hub.Name, contact.RemoteHubID)
		}
		if party.Machine == "" {
			party.Machine = contact.RemoteHubID
		}
		out = append(out, party)
	}
	return out, nil
}

// Contact request bodies.
type contactRequestBody struct {
	RequestID string             `json:"request_id"`
	Hub       core.HubDescriptor `json:"hub"`
	// Card is the asking card, signed by the asking hub.
	Card     core.CardDocument `json:"card"`
	ToHandle string            `json:"to_handle"`
	Note     string            `json:"note,omitempty"`
}

type contactReplyBody struct {
	RequestID string             `json:"request_id"`
	Card      *core.CardDocument `json:"card,omitempty"`
}

// RequestContact asks the hub of a remote card for a contact between it and
// one of this hub's cards. The request waits for the other owner.
func (p *Peering) RequestContact(ctx context.Context, local core.Card, remote core.RemoteCard, note, requestedBy string) (*core.NetworkContact, error) {
	if local.Kind == core.CardKindExternal || local.Subject == "" {
		return nil, problem("an external card cannot have contacts on other hubs")
	}
	if remote.Document.Card.Kind == core.CardKindExternal {
		return nil, problem("%s is not run by AgentMux; reach it by the methods on its card", remote.Document.Card.Name)
	}
	if local.Kind == core.CardKindPerson && remote.Document.Card.Kind == core.CardKindPerson {
		return nil, problem("people do not write to people; a contact has an agent on at least one side")
	}
	note = clip(strings.TrimSpace(note), maxNoteRunes)
	if blocked, err := p.isBlocked(ctx, remote.HubID); err != nil {
		return nil, err
	} else if blocked {
		return nil, problem("%s is blocked on this hub", remote.HubID)
	}
	peer, err := p.learn(ctx, remote.Document.Hub, core.PeerPendingOut, "card")
	if err != nil {
		return nil, err
	}
	if len(peer.Endpoints) == 0 {
		return nil, problem("the card's hub lists no address to reach it at")
	}
	document, err := p.cards.Document(ctx, local)
	if err != nil {
		return nil, err
	}
	now := p.now().UTC()
	contact, err := p.store.FindNetworkContact(ctx, local.ID, remote.HubID, remote.Handle)
	if err != nil {
		return nil, err
	}
	if contact != nil && contact.Status == core.NetworkContactAccepted {
		return contact, nil
	}
	if contact == nil {
		contact = &core.NetworkContact{ID: "nct_" + uuid.NewString(), CreatedAt: now}
	}
	*contact = core.NetworkContact{
		ID: contact.ID, CreatedAt: contact.CreatedAt, RequestID: "ncr_" + uuid.NewString(), Direction: core.NetworkContactOut,
		Status: core.NetworkContactPending, LocalCardID: local.ID, LocalHandle: local.Handle, LocalAddress: local.Subject,
		OwnerAccountID: local.OwnerAccountID, RemoteHubID: remote.HubID, RemoteHandle: remote.Handle, RemoteCardID: remote.ID,
		RemoteAddress: remote.Address(), Note: note, RequestedBy: requestedBy, RequestedAt: now,
	}
	_, hub, err := p.self(ctx)
	if err != nil {
		return nil, err
	}
	body := contactRequestBody{RequestID: contact.RequestID, Hub: hub, Card: document, ToHandle: remote.Handle, Note: note}
	if err := p.store.SaveNetworkContact(ctx, *contact); err != nil {
		return nil, err
	}
	if err := p.enqueue(ctx, remote.HubID, core.EnvelopeContactRequest, body); err != nil {
		return nil, err
	}
	return contact, nil
}

// Accept accepts a contact another hub asked for: this hub pins the other
// hub's keys, lets mail through, and tells the other hub.
func (p *Peering) Accept(ctx context.Context, id string) (*core.NetworkContact, error) {
	contact, err := p.pendingIncoming(ctx, id)
	if err != nil {
		return nil, err
	}
	if contact.Status == core.NetworkContactAccepted {
		return contact, nil
	}
	peer, err := p.store.GetNetworkPeer(ctx, contact.RemoteHubID)
	if err != nil {
		return nil, err
	}
	if peer == nil {
		return nil, problem("the hub that asked is no longer known here")
	}
	if peer.NewSignKey != "" || peer.NewBoxKey != "" {
		return nil, problem("%s presented new keys; re-pin it before accepting", hubLabel(*peer))
	}
	local, err := p.cards.LocalCard(ctx, contact.LocalCardID)
	if err != nil {
		return nil, err
	}
	if local == nil {
		return nil, problem("the card this request is for was deleted")
	}
	document, err := p.cards.Document(ctx, *local)
	if err != nil {
		return nil, err
	}
	if err := p.pin(ctx, *peer); err != nil {
		return nil, err
	}
	if err := p.openContact(ctx, contact, local.Name); err != nil {
		return nil, err
	}
	if err := p.enqueue(ctx, contact.RemoteHubID, core.EnvelopeContactAccept, contactReplyBody{RequestID: contact.RequestID, Card: &document}); err != nil {
		return nil, err
	}
	return contact, nil
}

// Decline turns down a contact another hub asked for and tells that hub.
func (p *Peering) Decline(ctx context.Context, id string) (*core.NetworkContact, error) {
	contact, err := p.pendingIncoming(ctx, id)
	if err != nil {
		return nil, err
	}
	if contact.Status != core.NetworkContactPending {
		return nil, problem("this request was already answered")
	}
	if err := p.closeContact(ctx, contact, core.NetworkContactDeclined); err != nil {
		return nil, err
	}
	if err := p.enqueue(ctx, contact.RemoteHubID, core.EnvelopeContactDecline, contactReplyBody{RequestID: contact.RequestID}); err != nil {
		return nil, err
	}
	return contact, nil
}

// End ends a contact, or withdraws a request this hub made, and tells the
// other hub. Mail between the two stops at once on this side.
func (p *Peering) End(ctx context.Context, id string) (*core.NetworkContact, error) {
	contact, err := p.store.GetNetworkContact(ctx, id)
	if err != nil {
		return nil, err
	}
	if contact == nil {
		return nil, ErrNotFound
	}
	switch contact.Status {
	case core.NetworkContactDeclined, core.NetworkContactEnded:
		return contact, nil
	case core.NetworkContactPending:
		if contact.Direction == core.NetworkContactIn {
			return p.Decline(ctx, id)
		}
	}
	if err := p.closeContact(ctx, contact, core.NetworkContactEnded); err != nil {
		return nil, err
	}
	if err := p.enqueue(ctx, contact.RemoteHubID, core.EnvelopeContactEnd, contactReplyBody{RequestID: contact.RequestID}); err != nil {
		return nil, err
	}
	return contact, nil
}

func (p *Peering) pendingIncoming(ctx context.Context, id string) (*core.NetworkContact, error) {
	contact, err := p.store.GetNetworkContact(ctx, id)
	if err != nil {
		return nil, err
	}
	if contact == nil {
		return nil, ErrNotFound
	}
	if contact.Direction != core.NetworkContactIn {
		return nil, problem("only the hub that was asked can answer a request")
	}
	if contact.Status != core.NetworkContactPending && contact.Status != core.NetworkContactAccepted {
		return nil, problem("this request was already answered")
	}
	return contact, nil
}

// openContact marks a contact accepted and lets mail through: a mail
// contact between the local subject and the remote address.
func (p *Peering) openContact(ctx context.Context, contact *core.NetworkContact, localName string) error {
	now := p.now().UTC()
	a, aName, b, bName := contact.LocalAddress, localName, contact.RemoteAddress, contact.RemoteHandle
	if card, err := p.cards.RemoteCardByAddress(ctx, contact.RemoteHubID, contact.RemoteHandle); err == nil && card != nil {
		bName = firstNonEmpty(card.Document.Card.Name, bName)
	}
	if b < a {
		a, aName, b, bName = b, bName, a, aName
	}
	mail := core.MailContact{ID: "mct_" + uuid.NewString(), A: a, AName: aName, B: b, BName: bName,
		Status: core.MailContactAccepted, RequestedBy: contact.RequestedBy, CreatedAt: now, AcceptedAt: &now}
	if existing, err := p.store.GetMailContact(ctx, a, b); err != nil {
		return err
	} else if existing != nil {
		mail.ID, mail.CreatedAt = existing.ID, existing.CreatedAt
	}
	if err := p.store.UpsertMailContact(ctx, mail); err != nil {
		return err
	}
	contact.Status, contact.DecidedAt, contact.MailContactID = core.NetworkContactAccepted, &now, mail.ID
	return p.store.SaveNetworkContact(ctx, *contact)
}

// closeContact stops mail between the two sides and records why.
func (p *Peering) closeContact(ctx context.Context, contact *core.NetworkContact, status string) error {
	if existing, err := p.store.GetMailContact(ctx, contact.LocalAddress, contact.RemoteAddress); err != nil {
		return err
	} else if existing != nil && !p.otherContactJoins(ctx, *contact) {
		if err := p.store.DeleteMailContact(ctx, existing.ID); err != nil {
			return err
		}
	}
	now := p.now().UTC()
	contact.Status, contact.DecidedAt, contact.MailContactID = status, &now, ""
	return p.store.SaveNetworkContact(ctx, *contact)
}

// otherContactJoins reports whether another accepted contact joins the same
// two addresses, so ending this one must not stop their mail.
func (p *Peering) otherContactJoins(ctx context.Context, contact core.NetworkContact) bool {
	contacts, err := p.store.ListNetworkContacts(ctx)
	if err != nil {
		return true
	}
	for _, other := range contacts {
		if other.ID != contact.ID && other.Status == core.NetworkContactAccepted &&
			other.LocalAddress == contact.LocalAddress && other.RemoteAddress == contact.RemoteAddress {
			return true
		}
	}
	return false
}

func hubLabel(peer core.Peer) string {
	if peer.Name != "" {
		return peer.Name + " (" + peer.HubID + ")"
	}
	return peer.HubID
}

func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func mustJSON(value any) json.RawMessage {
	raw, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage("null")
	}
	return raw
}
