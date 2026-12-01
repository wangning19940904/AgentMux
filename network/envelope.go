package network

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
)

// Envelopes are what hubs post to each other's /network/v1/inbox (design
// §5.3). This file builds, seals, signs and sends them, keeps the ones that
// did not get through, and checks and acts on the ones that arrive.

// InboxPath is where a hub takes envelopes on its network listener.
const InboxPath = "/network/v1/inbox"

const maxReplyBytes = 64 << 10

type messageBody struct {
	Message core.MailMessage `json:"message"`
}

type cardUpdateBody struct {
	Card core.CardDocument `json:"card"`
}

// Send carries a message from one of this hub's parties to a peer hub. The
// sender is written as its card's address; a party without a card cannot
// write to other hubs. A Refusal from the other hub is final.
func (p *Peering) Send(ctx context.Context, hubID string, message core.MailMessage) error {
	peer, err := p.store.GetNetworkPeer(ctx, hubID)
	if err != nil {
		return err
	}
	if peer == nil || peer.Status != core.PeerAccepted || peer.PinnedAt == nil {
		return core.RefuseMail("%s is not a hub this one has a contact with", hubID)
	}
	if peer.NewSignKey != "" || peer.NewBoxKey != "" {
		return fmt.Errorf("%s presented new keys; its owner here must re-pin it", hubLabel(*peer))
	}
	card, err := p.cards.LocalCardBySubject(ctx, message.From)
	if err != nil {
		return err
	}
	if card == nil {
		return core.RefuseMail("%s has no card, so it cannot write to other hubs; publish one on the Network page",
			firstNonEmpty(message.FromName, message.From))
	}
	_, hub, err := p.self(ctx)
	if err != nil {
		return err
	}
	message.From, message.FromName = card.Address(hub.HubID), card.Name
	message.DeliveredAt, message.ReadAt, message.FailedAt, message.Attempts, message.Error = nil, nil, nil, 0, ""
	// The envelope id follows the message id, so a message sent again is
	// taken once.
	return p.deliver(ctx, *peer, "env_"+message.ID, core.EnvelopeMessage, mustJSON(messageBody{Message: message}))
}

// deliver builds, seals, signs and posts one envelope to a peer, trying its
// addresses in order.
func (p *Peering) deliver(ctx context.Context, peer core.Peer, id, kind string, body json.RawMessage) error {
	identity, _, err := p.self(ctx)
	if err != nil {
		return err
	}
	envelope := core.Envelope{V: core.EnvelopeVersion, ID: id, Type: kind, FromHub: identity.HubID, ToHub: peer.HubID,
		SentAt: p.now().UTC().Truncate(time.Second)}
	if kind == core.EnvelopeContactRequest {
		// The other hub may not know this one's keys yet: the body carries
		// them, open, and the signature proves them.
		envelope.Body = body
	} else {
		boxKey, err := decodeKey(peer.BoxKey, 32)
		if err != nil {
			return fmt.Errorf("the box key pinned for %s: %w", peer.HubID, err)
		}
		var recipient [32]byte
		copy(recipient[:], boxKey)
		if envelope.Sealed, err = Seal(&recipient, body); err != nil {
			return err
		}
	}
	signature, err := identity.SignEnvelope(envelope)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	err = p.post(ctx, peer, payload, signature)
	problem := ""
	if err != nil && !core.IsMailRefusal(err) {
		problem = err.Error()
	}
	if recordErr := p.store.RecordNetworkPeerContact(ctx, peer.HubID, problem, p.now().UTC()); recordErr != nil {
		p.log.Debug("network: record peer contact failed", "hub", peer.HubID, "err", recordErr)
	}
	return err
}

func (p *Peering) post(ctx context.Context, peer core.Peer, payload []byte, signature string) error {
	var last error
	for _, endpoint := range peer.Endpoints {
		target, err := inboxURL(endpoint)
		if err != nil {
			last = err
			continue
		}
		err = p.postOnce(ctx, target, payload, signature)
		if err == nil || core.IsMailRefusal(err) {
			return err
		}
		last = err
	}
	if last == nil {
		last = fmt.Errorf("%s lists no address to reach it at", hubLabel(peer))
	}
	return last
}

func (p *Peering) postOnce(ctx context.Context, target string, payload []byte, signature string) error {
	ctx, cancel := context.WithTimeout(ctx, endpointTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(core.EnvelopeSignatureHeader, signature)
	response, err := p.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, maxReplyBytes))
	var reply core.EnvelopeReply
	decoded := json.Unmarshal(raw, &reply) == nil
	switch {
	case response.StatusCode == http.StatusOK && decoded && reply.Status == core.EnvelopeAccepted:
		return nil
	case response.StatusCode == http.StatusUnprocessableEntity && decoded && reply.Status == core.EnvelopeRefused:
		return core.RefuseMail("%s", firstNonEmpty(reply.Reason, "the other hub refused it"))
	case decoded && reply.Reason != "":
		return fmt.Errorf("%s answered %d: %s", target, response.StatusCode, reply.Reason)
	}
	return fmt.Errorf("%s answered %d", target, response.StatusCode)
}

// inboxURL is the inbox of a hub endpoint. Plain http is allowed: the
// signature proves who sent an envelope and the seal keeps its body private.
func inboxURL(endpoint string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("%q is not an http or https address", endpoint)
	}
	return strings.TrimRight(parsed.String(), "/") + InboxPath, nil
}

// enqueue keeps an envelope for a peer until it is delivered and tries it
// at once.
func (p *Peering) enqueue(ctx context.Context, hubID, kind string, body any) error {
	item := core.NetworkOutboxItem{ID: "env_" + uuid.NewString(), HubID: hubID, Type: kind, Body: mustJSON(body), CreatedAt: p.now().UTC()}
	if err := p.store.InsertNetworkOutbox(ctx, item); err != nil {
		return err
	}
	p.flush(ctx, item)
	return nil
}

// flush tries one kept envelope.
func (p *Peering) flush(ctx context.Context, item core.NetworkOutboxItem) {
	peer, err := p.store.GetNetworkPeer(ctx, item.HubID)
	if err != nil {
		return
	}
	if peer == nil {
		_ = p.store.FinishNetworkOutbox(ctx, item.ID, "the hub is no longer known here", p.now().UTC())
		return
	}
	err = p.deliver(ctx, *peer, item.ID, item.Type, item.Body)
	switch {
	case err == nil:
		_ = p.store.FinishNetworkOutbox(ctx, item.ID, "", p.now().UTC())
	case core.IsMailRefusal(err):
		_ = p.store.FinishNetworkOutbox(ctx, item.ID, err.Error(), p.now().UTC())
		p.refused(ctx, item, err.Error())
	default:
		if ctx.Err() == nil {
			_ = p.store.RecordNetworkOutboxAttempt(ctx, item.ID, err.Error())
		}
	}
}

// refused records a request the other hub turned away, so the person who
// asked sees why.
func (p *Peering) refused(ctx context.Context, item core.NetworkOutboxItem, reason string) {
	if item.Type != core.EnvelopeContactRequest {
		p.log.Info("network: a peer refused an envelope", "hub", item.HubID, "type", item.Type, "reason", reason)
		return
	}
	var body contactRequestBody
	if json.Unmarshal(item.Body, &body) != nil {
		return
	}
	contact, err := p.store.GetNetworkContactByRequest(ctx, item.HubID, body.RequestID)
	if err != nil || contact == nil || contact.Status != core.NetworkContactPending {
		return
	}
	now := p.now().UTC()
	contact.Status, contact.DecidedAt, contact.Problem = core.NetworkContactDeclined, &now, reason
	_ = p.store.SaveNetworkContact(ctx, *contact)
}

// Wake tries the kept envelopes soon, for example after a peer was re-pinned.
func (p *Peering) Wake() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Run retries kept envelopes and forgets old envelope ids until ctx ends.
func (p *Peering) Run(ctx context.Context) {
	ticker := time.NewTicker(outboxRetry)
	defer ticker.Stop()
	for {
		p.Retry(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-p.wake:
		}
	}
}

// Retry tries every kept envelope once.
func (p *Peering) Retry(ctx context.Context) {
	if err := p.store.PruneNetworkIngress(ctx, p.now().Add(-ingressKeep)); err != nil && ctx.Err() == nil {
		p.log.Warn("network: prune taken envelopes failed", "err", err)
	}
	items, err := p.store.ListNetworkOutbox(ctx, outboxBatch)
	if err != nil {
		if ctx.Err() == nil {
			p.log.Warn("network: list kept envelopes failed", "err", err)
		}
		return
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		if p.now().Sub(item.CreatedAt) > outboxGiveUp {
			_ = p.store.FinishNetworkOutbox(ctx, item.ID, "the hub could not be reached for 7 days", p.now().UTC())
			continue
		}
		p.flush(ctx, item)
	}
}

// Receive checks an envelope that arrived at the inbox and acts on it. It
// returns the HTTP status to answer with and the reply: 200 when its effect
// is stored, 422 when it is refused for good, 503 when it should come again.
func (p *Peering) Receive(ctx context.Context, envelope core.Envelope, signature string) (int, core.EnvelopeReply) {
	refuse := func(format string, args ...any) (int, core.EnvelopeReply) {
		return http.StatusUnprocessableEntity, core.EnvelopeReply{Status: core.EnvelopeRefused, Reason: fmt.Sprintf(format, args...)}
	}
	later := func(err error) (int, core.EnvelopeReply) {
		p.log.Warn("network: an envelope could not be taken now", "from", envelope.FromHub, "type", envelope.Type, "err", err)
		return http.StatusServiceUnavailable, core.EnvelopeReply{Status: "retry", Reason: "this hub cannot take the envelope now; send it again later"}
	}
	identity, _, err := p.self(ctx)
	if err != nil {
		return later(err)
	}
	switch {
	case envelope.V != core.EnvelopeVersion:
		return refuse("envelope version %d is not supported", envelope.V)
	case strings.TrimSpace(envelope.ID) == "" || len(envelope.ID) > 128:
		return refuse("an envelope needs an id")
	case envelope.ToHub != identity.HubID:
		return refuse("this envelope is for another hub")
	case !core.IsHubID(envelope.FromHub) || envelope.FromHub == identity.HubID:
		return refuse("the envelope does not name the hub it came from")
	}
	if skew := p.now().Sub(envelope.SentAt); skew > core.EnvelopeClockSkew || skew < -core.EnvelopeClockSkew {
		return refuse("the envelope's sent_at is more than %s from this hub's clock", core.EnvelopeClockSkew)
	}
	if blocked, err := p.isBlocked(ctx, envelope.FromHub); err != nil {
		return later(err)
	} else if blocked {
		return refuse("this hub takes nothing from yours")
	}
	peer, err := p.store.GetNetworkPeer(ctx, envelope.FromHub)
	if err != nil {
		return later(err)
	}

	// Find the key the envelope must be signed with.
	var signKey ed25519.PublicKey
	var request *contactRequestBody
	if envelope.Type == core.EnvelopeContactRequest {
		raw := []byte(envelope.Body)
		if envelope.Sealed != "" {
			if raw, err = identity.Open(envelope.Sealed); err != nil {
				return refuse("%v", err)
			}
		}
		request = &contactRequestBody{}
		if err := json.Unmarshal(raw, request); err != nil {
			return refuse("the contact request is not readable")
		}
		if request.Hub.HubID != envelope.FromHub {
			return refuse("the contact request describes another hub than the one that sent it")
		}
		if signKey, _, err = CheckDescriptor(request.Hub); err != nil {
			return refuse("the asking hub's descriptor does not check: %v", err)
		}
		if peer != nil && peer.PinnedAt != nil && !sameKeys(*peer, request.Hub) {
			// Only the hub itself can say its keys changed.
			if VerifyEnvelope(signKey, envelope, signature) == nil {
				if err := p.markKeyChange(ctx, *peer, request.Hub); err != nil {
					return later(err)
				}
			}
			return refuse("your hub presents keys other than the ones pinned for it here; this hub's owner must re-pin it")
		}
	} else {
		if peer == nil {
			return refuse("this hub does not know yours; ask for a contact first")
		}
		if signKey, err = decodeKey(peer.SignKey, ed25519.PublicKeySize); err != nil {
			return later(err)
		}
	}
	if err := VerifyEnvelope(signKey, envelope, signature); err != nil {
		return refuse("%v", ErrBadSignature)
	}
	if peer != nil && (peer.NewSignKey != "" || peer.NewBoxKey != "") {
		return refuse("your hub presented new keys; this hub's owner must re-pin it before it takes anything from yours")
	}
	if envelope.Type != core.EnvelopeContactRequest {
		if len(envelope.Body) > 0 || envelope.Sealed == "" {
			return refuse("a %s envelope carries a sealed body", envelope.Type)
		}
		switch {
		case peer.Status == core.PeerBlocked:
			return refuse("this hub takes nothing from yours")
		case envelope.Type == core.EnvelopeContactAccept || envelope.Type == core.EnvelopeContactDecline || envelope.Type == core.EnvelopeContactEnd:
			// An answer to this hub's own request comes before the keys are
			// pinned: they are pinned by it.
		case peer.Status != core.PeerAccepted || peer.PinnedAt == nil:
			return refuse("your hub has no accepted contact with this one")
		}
	}

	// A copy of an envelope already taken gets the same answer and does
	// nothing more.
	prior, err := p.store.ClaimNetworkEnvelope(ctx, envelope.FromHub, envelope.ID, envelope.Type, p.now().UTC())
	if err != nil {
		return later(err)
	}
	if prior != nil {
		switch prior.Status {
		case core.EnvelopeAccepted:
			return http.StatusOK, *prior
		case core.EnvelopeRefused:
			return http.StatusUnprocessableEntity, *prior
		}
		return later(errors.New("the same envelope is being taken"))
	}
	err = p.act(ctx, identity, peer, envelope, request)
	reply := core.EnvelopeReply{Status: core.EnvelopeAccepted}
	status := http.StatusOK
	if err != nil {
		reason, final := refusalReason(err)
		if !final {
			_ = p.store.ReleaseNetworkEnvelope(ctx, envelope.FromHub, envelope.ID)
			return later(err)
		}
		reply, status = core.EnvelopeReply{Status: core.EnvelopeRefused, Reason: reason}, http.StatusUnprocessableEntity
	}
	if err := p.store.FinishNetworkEnvelope(ctx, envelope.FromHub, envelope.ID, reply); err != nil {
		p.log.Warn("network: record envelope answer failed", "from", envelope.FromHub, "err", err)
	}
	if peer != nil {
		_ = p.store.RecordNetworkPeerContact(ctx, peer.HubID, "", p.now().UTC())
	}
	return status, reply
}

func refusalReason(err error) (string, bool) {
	if IsProblem(err) || core.IsMailRefusal(err) {
		return err.Error(), true
	}
	return "", false
}

// act does what a checked envelope asks.
func (p *Peering) act(ctx context.Context, identity *Identity, peer *core.Peer, envelope core.Envelope, request *contactRequestBody) error {
	if envelope.Type == core.EnvelopeContactRequest {
		return p.takeRequest(ctx, envelope, *request)
	}
	raw, err := identity.Open(envelope.Sealed)
	if err != nil {
		return problem("%v", err)
	}
	switch envelope.Type {
	case core.EnvelopeContactAccept, core.EnvelopeContactDecline, core.EnvelopeContactEnd:
		var body contactReplyBody
		if err := json.Unmarshal(raw, &body); err != nil {
			return problem("the answer is not readable")
		}
		return p.takeAnswer(ctx, *peer, envelope.Type, body)
	case core.EnvelopeMessage:
		var body messageBody
		if err := json.Unmarshal(raw, &body); err != nil {
			return problem("the message is not readable")
		}
		return p.takeMessage(ctx, identity, envelope.FromHub, body.Message)
	case core.EnvelopeCardUpdate:
		var body cardUpdateBody
		if err := json.Unmarshal(raw, &body); err != nil {
			return problem("the card is not readable")
		}
		return p.takeCardUpdate(ctx, envelope.FromHub, body.Card)
	}
	if core.IsRoomEnvelope(envelope.Type) {
		return p.takeRoomEnvelope(ctx, envelope.FromHub, envelope.Type, raw)
	}
	return problem("this hub does not know envelopes of type %q", envelope.Type)
}

// takeRequest keeps a contact request for the owner of the card it asks
// for. A request over the hub's limits is dropped without a word.
func (p *Peering) takeRequest(ctx context.Context, envelope core.Envelope, body contactRequestBody) error {
	limits := p.currentLimits(ctx)
	since := p.now().Add(-requestWindow)
	if count, err := p.store.CountNetworkRequestsFromHub(ctx, envelope.FromHub, since); err != nil {
		return err
	} else if limits.RequestsPerHubPerDay > 0 && count >= limits.RequestsPerHubPerDay {
		p.log.Info("network: dropped a contact request over the hub's daily limit", "from", envelope.FromHub)
		return nil
	}
	local, err := p.cards.LocalCardByHandle(ctx, strings.TrimSpace(body.ToHandle))
	if err != nil {
		return err
	}
	if local == nil || local.Visibility == core.CardVisibilityPrivate || local.Subject == "" {
		return problem("there is no card %q on this hub", body.ToHandle)
	}
	if count, err := p.store.CountNetworkRequestsForCard(ctx, local.ID, since); err != nil {
		return err
	} else if limits.RequestsPerCardPerDay > 0 && count >= limits.RequestsPerCardPerDay {
		p.log.Info("network: dropped a contact request over the card's daily limit", "from", envelope.FromHub, "card", local.Handle)
		return nil
	}
	if body.Card.Hub.HubID != envelope.FromHub || !sameDescriptorKeys(body.Card.Hub, body.Hub) {
		return problem("the asking card belongs to another hub than the one that sent it")
	}
	if body.Card.Card.Kind == core.CardKindExternal {
		return problem("an external card cannot have contacts here")
	}
	if body.Card.Card.Kind == core.CardKindPerson && local.Kind == core.CardKindPerson {
		return problem("people do not write to people; a contact has an agent on at least one side")
	}
	if strings.TrimSpace(body.RequestID) == "" || len(body.RequestID) > 128 {
		return problem("a contact request needs an id")
	}
	remote, err := p.cards.SaveRemoteCard(ctx, body.Card, core.RemoteCardFromRequest, "")
	if err != nil {
		return err
	}
	peer, err := p.learn(ctx, body.Hub, core.PeerPendingIn, "request")
	if err != nil {
		return err
	}
	now := p.now().UTC()
	contact, err := p.store.FindNetworkContact(ctx, local.ID, envelope.FromHub, remote.Handle)
	if err != nil {
		return err
	}
	switch {
	case contact != nil && contact.Status == core.NetworkContactAccepted:
		// The other hub lost its side, or asks again: answer again.
		return p.enqueue(ctx, envelope.FromHub, core.EnvelopeContactAccept, contactReplyBody{RequestID: body.RequestID, Card: p.signedCard(ctx, *local)})
	case contact != nil && contact.Status == core.NetworkContactPending && contact.Direction == core.NetworkContactOut:
		// Both owners asked: that is a contact. Both hubs keep the smaller
		// request id, so later answers name the same contact on both.
		contact.RequestID = min(contact.RequestID, body.RequestID)
		if err := p.pin(ctx, *peer); err != nil {
			return err
		}
		if err := p.openContact(ctx, contact, local.Name); err != nil {
			return err
		}
		return p.enqueue(ctx, envelope.FromHub, core.EnvelopeContactAccept, contactReplyBody{RequestID: body.RequestID, Card: p.signedCard(ctx, *local)})
	}
	if contact == nil {
		contact = &core.NetworkContact{ID: "nct_" + uuid.NewString(), CreatedAt: now}
	}
	*contact = core.NetworkContact{
		ID: contact.ID, CreatedAt: contact.CreatedAt, RequestID: body.RequestID, Direction: core.NetworkContactIn,
		Status: core.NetworkContactPending, LocalCardID: local.ID, LocalHandle: local.Handle, LocalAddress: local.Subject,
		OwnerAccountID: local.OwnerAccountID, RemoteHubID: envelope.FromHub, RemoteHandle: remote.Handle, RemoteCardID: remote.ID,
		RemoteAddress: remote.Address(), Note: clip(strings.TrimSpace(body.Note), maxNoteRunes), RequestedAt: now,
	}
	return p.store.SaveNetworkContact(ctx, *contact)
}

func (p *Peering) signedCard(ctx context.Context, card core.Card) *core.CardDocument {
	document, err := p.cards.Document(ctx, card)
	if err != nil {
		return nil
	}
	return &document
}

func sameDescriptorKeys(a, b core.HubDescriptor) bool {
	return a.HubID == b.HubID && a.SignKey == b.SignKey && a.BoxKey == b.BoxKey
}

// takeAnswer acts on the other hub's answer to a contact.
func (p *Peering) takeAnswer(ctx context.Context, peer core.Peer, kind string, body contactReplyBody) error {
	contact, err := p.store.GetNetworkContactByRequest(ctx, peer.HubID, body.RequestID)
	if err != nil {
		return err
	}
	if contact == nil {
		return problem("this hub knows no contact %q with yours", body.RequestID)
	}
	switch kind {
	case core.EnvelopeContactEnd:
		if contact.Status == core.NetworkContactEnded || contact.Status == core.NetworkContactDeclined {
			return nil
		}
		return p.closeContact(ctx, contact, core.NetworkContactEnded)
	case core.EnvelopeContactDecline:
		if contact.Direction != core.NetworkContactOut || contact.Status != core.NetworkContactPending {
			return nil
		}
		return p.closeContact(ctx, contact, core.NetworkContactDeclined)
	}
	// contact.accept
	if contact.Direction != core.NetworkContactOut {
		return problem("this hub did not ask for contact %q", body.RequestID)
	}
	switch contact.Status {
	case core.NetworkContactAccepted:
		return nil
	case core.NetworkContactPending:
	default:
		return problem("this hub withdrew its request")
	}
	if body.Card != nil {
		if body.Card.Hub.HubID != peer.HubID || body.Card.Card.Handle != contact.RemoteHandle ||
			body.Card.Hub.SignKey != peer.SignKey || body.Card.Hub.BoxKey != peer.BoxKey {
			return problem("the accepting card is not the card that was asked")
		}
		if _, err := p.cards.SaveRemoteCard(ctx, *body.Card, core.RemoteCardFromLink, ""); err != nil {
			return err
		}
	}
	if err := p.pin(ctx, peer); err != nil {
		return err
	}
	name := contact.LocalHandle
	if local, err := p.cards.LocalCard(ctx, contact.LocalCardID); err == nil && local != nil {
		name = local.Name
	}
	return p.openContact(ctx, contact, name)
}

// takeMessage hands a message from a peer hub to the mailbox, its recipient
// rewritten from the card's handle to the party behind the card.
func (p *Peering) takeMessage(ctx context.Context, identity *Identity, fromHub string, message core.MailMessage) error {
	from, ok := core.ParseMailAddress(message.From)
	if !ok || from.Machine != fromHub {
		return problem("a hub sends messages only for its own parties")
	}
	to, ok := core.ParseMailAddress(message.To)
	if !ok || to.Machine != identity.HubID {
		return problem("the message is not for a party of this hub")
	}
	card, err := p.cards.LocalCardByHandle(ctx, to.ID)
	if err != nil {
		return err
	}
	if card == nil || card.Subject == "" || (card.Kind == core.CardKindPerson) != (to.Kind == core.MailPartyPerson) {
		return problem("there is no %s on this hub", message.To)
	}
	mail := p.mailbox()
	if mail == nil {
		return errors.New("the mailbox is not running")
	}
	message.To, message.ToName = card.Subject, card.Name
	return mail.AcceptFromPeer(ctx, fromHub, message)
}

// takeCardUpdate keeps a newer version of a card this hub already holds.
func (p *Peering) takeCardUpdate(ctx context.Context, fromHub string, document core.CardDocument) error {
	if document.Hub.HubID != fromHub {
		return problem("a hub updates only its own cards")
	}
	existing, err := p.cards.RemoteCardByAddress(ctx, fromHub, document.Card.Handle)
	if err != nil {
		return err
	}
	if existing == nil {
		return nil
	}
	_, err = p.cards.SaveRemoteCard(ctx, document, existing.Source, existing.ImportedBy)
	return err
}

// CardChanged sends a changed card to the hubs it has accepted contacts
// with. They are tried in the background.
func (p *Peering) CardChanged(ctx context.Context, card core.Card) {
	contacts, err := p.store.ListNetworkContacts(ctx)
	if err != nil {
		return
	}
	identity, hub, err := p.self(ctx)
	if err != nil {
		return
	}
	document, err := identity.SignCard(hub, card.PublicCard)
	if err != nil {
		return
	}
	sent := map[string]bool{}
	for _, contact := range contacts {
		if contact.LocalCardID != card.ID || contact.Status != core.NetworkContactAccepted || sent[contact.RemoteHubID] {
			continue
		}
		sent[contact.RemoteHubID] = true
		item := core.NetworkOutboxItem{ID: "env_" + uuid.NewString(), HubID: contact.RemoteHubID, Type: core.EnvelopeCardUpdate,
			Body: mustJSON(cardUpdateBody{Card: document}), CreatedAt: p.now().UTC()}
		if err := p.store.InsertNetworkOutbox(ctx, item); err != nil {
			p.log.Warn("network: keep a card update failed", "hub", contact.RemoteHubID, "err", err)
		}
	}
	if len(sent) > 0 {
		p.Wake()
	}
}
