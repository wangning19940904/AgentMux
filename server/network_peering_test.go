package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/network"
	"github.com/wangning19940904/AgentMux/store"
)

// networkHub is one hub of a two-hub test: its own server and SQLite store,
// its agents, and a network listener on a port of its own.
type networkHub struct {
	t       *testing.T
	srv     *Server
	st      *store.Store
	records *mailRecords
	addr    string
	stop    func()
	id      string
}

func newNetworkHub(t *testing.T, name string) *networkHub {
	t.Helper()
	srv, st := newTestServer(t)
	hub := &networkHub{t: t, srv: srv, st: st, records: withAgents(t, srv, st)}
	srv.cfg.Network.Listen = "127.0.0.1:0"
	hub.start()
	hub.addr = srv.net.listenAddress
	srv.cfg.Network.Listen = hub.addr
	var view networkHubView
	hub.must(http.MethodPut, "/api/v1/network/hub", map[string]any{"name": name, "endpoints": []string{"http://" + hub.addr}}, &view)
	if !view.Listening || len(view.Endpoints) != 1 || view.Fingerprint == "" {
		t.Fatalf("hub view = %+v", view)
	}
	hub.id = view.HubID
	t.Cleanup(func() { hub.stop() })
	return hub
}

func (h *networkHub) start() {
	h.t.Helper()
	stop, err := h.srv.startNetworkListener(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	h.stop = stop
}

// must calls a management route as the administrator and decodes the answer.
func (h *networkHub) must(method, path string, body, out any) {
	h.t.Helper()
	rec := doJSON(h.t, h.srv, method, path, body)
	if rec.Code != http.StatusOK {
		h.t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			h.t.Fatal(err)
		}
	}
}

func (h *networkHub) code(method, path string, body any) int {
	h.t.Helper()
	return doJSON(h.t, h.srv, method, path, body).Code
}

func (h *networkHub) card(handle, subject, visibility string) networkCardView {
	h.t.Helper()
	var card networkCardView
	h.must(http.MethodPost, "/api/v1/network/cards", map[string]any{
		"handle": handle, "kind": core.CardKindAgent, "subject": subject, "visibility": visibility,
		"skills": []map[string]any{{"name": "Code review", "tags": []string{"go"}}},
	}, &card)
	return card
}

func (h *networkHub) share(cardID string) (core.CardDocument, string) {
	h.t.Helper()
	var shared struct {
		Document core.CardDocument `json:"document"`
		Link     string            `json:"link"`
	}
	h.must(http.MethodGet, "/api/v1/network/cards/"+cardID+"/share", nil, &shared)
	return shared.Document, shared.Link
}

func (h *networkHub) peer(hubID string) core.Peer {
	h.t.Helper()
	var peers []core.Peer
	h.must(http.MethodGet, "/api/v1/network/peers", nil, &peers)
	for _, peer := range peers {
		if peer.HubID == hubID {
			return peer
		}
	}
	h.t.Fatalf("no peer %s in %+v", hubID, peers)
	return core.Peer{}
}

// post sends raw bytes to a hub's network listener.
func (h *networkHub) post(path string, payload []byte, signature string) (int, core.EnvelopeReply) {
	h.t.Helper()
	request, _ := http.NewRequest(http.MethodPost, "http://"+h.addr+path, bytes.NewReader(payload))
	request.Header.Set(core.EnvelopeSignatureHeader, signature)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		h.t.Fatal(err)
	}
	defer response.Body.Close()
	var reply core.EnvelopeReply
	_ = json.NewDecoder(response.Body).Decode(&reply)
	return response.StatusCode, reply
}

func (h *networkHub) identity() *network.Identity {
	h.t.Helper()
	identity, _, err := h.srv.NetworkIdentity(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	return identity
}

// sealedEnvelope builds an envelope from one hub to another, as the sending
// hub would, signed by signer.
func sealedEnvelope(t *testing.T, from, to *networkHub, signer *network.Identity, kind string, body any) ([]byte, string) {
	t.Helper()
	return sealedEnvelopeWithID(t, from, to, signer, "env_"+uuid.NewString(), kind, body)
}

func sealedEnvelopeWithID(t *testing.T, from, to *networkHub, signer *network.Identity, id, kind string, body any) ([]byte, string) {
	t.Helper()
	descriptor, err := to.srv.NetworkDescriptor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, boxKey, err := network.CheckDescriptor(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(body)
	envelope := core.Envelope{V: core.EnvelopeVersion, ID: id, Type: kind, FromHub: from.id, ToHub: to.id,
		SentAt: time.Now().UTC().Truncate(time.Second)}
	if kind == core.EnvelopeContactRequest {
		envelope.Body = raw
	} else if envelope.Sealed, err = network.Seal(boxKey, raw); err != nil {
		t.Fatal(err)
	}
	signature, err := signer.SignEnvelope(envelope)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(envelope)
	return payload, signature
}

func mailEvents(records *mailRecords, agentID string) []string {
	var texts []string
	for _, event := range records.events(agentID) {
		texts = append(texts, event.Text)
	}
	return texts
}

func TestTwoHubsExchangeCardsMakeAContactAndCarryMailBothWays(t *testing.T) {
	ctx := context.Background()
	a, b := newNetworkHub(t, "Hub A"), newNetworkHub(t, "Hub B")
	a.records.addAgent(t, "rev1", "Reviewer")
	b.records.addAgent(t, "ask1", "Asker")
	b.records.addAgent(t, "str1", "Stranger")

	// 1. Discover: A exports a card, B imports it and sees who signed it.
	reviewer := a.card("reviewer", "agent:rev1", core.CardVisibilityLink)
	if reviewer.Version != 1 || reviewer.InboundMode != core.InboundContactsOnly || len(reviewer.Accepts) != 1 ||
		reviewer.Contacts[0].Kind != core.ContactAgentMux || reviewer.Contacts[0].Value != "agent:reviewer@"+a.id ||
		strings.Contains(reviewer.OwnerRef, "admin") || reviewer.OwnerRef == "" {
		t.Fatalf("reviewer card = %+v", reviewer)
	}
	if code := a.code(http.MethodPost, "/api/v1/network/cards", map[string]any{"handle": "reviewer", "subject": "agent:rev1"}); code != http.StatusUnprocessableEntity {
		t.Fatalf("a second card with the same handle = %d", code)
	}
	if code := a.code(http.MethodPost, "/api/v1/network/cards", map[string]any{"handle": "Bad Handle", "subject": "agent:rev1"}); code != http.StatusUnprocessableEntity {
		t.Fatalf("a bad handle = %d", code)
	}
	asker := b.card("asker", "agent:ask1", core.CardVisibilityLink)
	b.card("stranger", "agent:str1", core.CardVisibilityLink)

	document, link := a.share(reviewer.ID)
	served, err := http.Get("http://" + a.addr + "/network/v1/cards/reviewer")
	if err != nil {
		t.Fatal(err)
	}
	var fetched core.CardDocument
	_ = json.NewDecoder(served.Body).Decode(&fetched)
	served.Body.Close()
	if served.StatusCode != http.StatusOK || network.VerifyCard(fetched) != nil || fetched.Card.Handle != "reviewer" {
		t.Fatalf("served card = %d %+v", served.StatusCode, fetched)
	}
	if fetched.Card.Capabilities.Runtime != "claudecode" {
		t.Fatalf("capabilities = %+v", fetched.Card.Capabilities)
	}
	descriptorResponse, err := http.Get("http://" + a.addr + "/network/v1/hub")
	if err != nil {
		t.Fatal(err)
	}
	var signedHub struct {
		Descriptor core.HubDescriptor `json:"descriptor"`
		Signature  string             `json:"signature"`
	}
	_ = json.NewDecoder(descriptorResponse.Body).Decode(&signedHub)
	descriptorResponse.Body.Close()
	if signKey, _, err := network.CheckDescriptor(signedHub.Descriptor); err != nil || network.Verify(signKey, signedHub.Descriptor, signedHub.Signature) != nil {
		t.Fatalf("hub descriptor = %+v, %v", signedHub, err)
	}
	if notFound, _ := http.Get("http://" + a.addr + "/api/v1/network/cards"); notFound.StatusCode != http.StatusNotFound {
		t.Fatalf("the management API on the network listener = %d", notFound.StatusCode)
	}

	tampered := document
	tampered.Card.Name = "Reviewes"
	tamperedJSON, _ := json.Marshal(tampered)
	if code := b.code(http.MethodPost, "/api/v1/network/cards/import", map[string]string{"card": string(tamperedJSON)}); code != http.StatusUnprocessableEntity {
		t.Fatalf("a card with one byte changed = %d", code)
	}
	var imported networkCardImport
	b.must(http.MethodPost, "/api/v1/network/cards/import", map[string]string{"card": link}, &imported)
	if imported.HubID != a.id || imported.Pin != network.PinNew || !imported.Verified ||
		imported.Fingerprint != network.Fingerprint(a.identity().SignPublic) || imported.Address != "agent:reviewer@"+a.id {
		t.Fatalf("import = %+v", imported)
	}

	// 2. Connect: B asks, A's owner sees the request and accepts it, and both
	// hubs pin each other.
	var requested core.NetworkContact
	b.must(http.MethodPost, "/api/v1/network/contacts", map[string]string{
		"local_card": asker.ID, "remote_card": imported.Card.ID, "note": "May my asker consult your reviewer?",
	}, &requested)
	if requested.Status != core.NetworkContactPending || requested.Direction != core.NetworkContactOut || requested.Problem != "" {
		t.Fatalf("requested = %+v", requested)
	}
	var waiting []core.NetworkContact
	a.must(http.MethodGet, "/api/v1/network/requests", nil, &waiting)
	if len(waiting) != 1 || waiting[0].Direction != core.NetworkContactIn || waiting[0].Note != "May my asker consult your reviewer?" ||
		waiting[0].RemoteAddress != "agent:asker@"+b.id || waiting[0].LocalAddress != "agent:rev1" {
		t.Fatalf("requests on A = %+v", waiting)
	}
	if len(a.records.events("rev1")) != 0 {
		t.Fatal("a contact request reached an agent")
	}
	var accepted core.NetworkContact
	a.must(http.MethodPost, "/api/v1/network/requests/"+waiting[0].ID+"/accept", nil, &accepted)
	if accepted.Status != core.NetworkContactAccepted {
		t.Fatalf("accepted = %+v", accepted)
	}
	for _, check := range []struct {
		hub   *networkHub
		other string
	}{{a, b.id}, {b, a.id}} {
		peer := check.hub.peer(check.other)
		if peer.Status != core.PeerAccepted || peer.PinnedAt == nil {
			t.Fatalf("peer on %s = %+v", check.hub.id, peer)
		}
		var contacts []core.NetworkContact
		check.hub.must(http.MethodGet, "/api/v1/network/contacts", nil, &contacts)
		if len(contacts) != 1 || contacts[0].Status != core.NetworkContactAccepted {
			t.Fatalf("contacts on %s = %+v", check.hub.id, contacts)
		}
	}
	if local, remote, ok, err := a.srv.networkContactPair(ctx, accepted.ID); err != nil || !ok || local != "agent:rev1" || remote != "agent:asker@"+b.id {
		t.Fatalf("contact pair = %q %q %v %v", local, remote, ok, err)
	}
	if _, _, ok, _ := a.srv.networkContactPair(ctx, "mct_unknown"); ok {
		t.Fatal("a mail contact id resolved as a network contact")
	}
	var reimported networkCardImport
	b.must(http.MethodPost, "/api/v1/network/cards/import", map[string]string{"card": link}, &reimported)
	if reimported.Pin != network.PinPinned {
		t.Fatalf("pin after the contact = %q", reimported.Pin)
	}

	// 3. Exchange: B's agent asks A's agent, which answers.
	reachable, err := b.srv.Mailbox().Reachable(ctx, "agent:ask1")
	if err != nil || !hasParty(reachable, "agent:reviewer@"+a.id) || hasParty(reachable, "agent:stranger@"+b.id) {
		t.Fatalf("asker reaches %+v, %v", reachable, err)
	}
	question, err := b.srv.Mailbox().Send(ctx, "agent:ask1", "agent:reviewer@"+a.id, "Can you review my change?")
	if err != nil || question.DeliveredAt == nil {
		t.Fatalf("question = %+v, %v", question, err)
	}
	if got := mailEvents(a.records, "rev1"); len(got) != 1 || !strings.Contains(got[0], "Can you review my change?") {
		t.Fatalf("reviewer was handed %v", got)
	}
	arrived, err := a.st.GetMailMessage(ctx, question.ID)
	if err != nil || arrived == nil || arrived.From != "agent:asker@"+b.id || arrived.To != "agent:rev1" || arrived.FromName != "Asker" {
		t.Fatalf("on A the question is %+v, %v", arrived, err)
	}
	answer, err := a.srv.Mailbox().Send(ctx, "agent:rev1", "agent:asker@"+b.id, "Looks good to me.")
	if err != nil || answer.DeliveredAt == nil {
		t.Fatalf("answer = %+v, %v", answer, err)
	}
	if got := mailEvents(b.records, "ask1"); len(got) != 1 || !strings.Contains(got[0], "Looks good to me.") {
		t.Fatalf("asker was handed %v", got)
	}

	// Thread and kind travel unchanged.
	threaded := core.MailMessage{ID: "mail_" + uuid.NewString(), From: "agent:ask1", FromName: "Asker", To: "agent:reviewer@" + a.id,
		Text: "And this one?", CreatedAt: time.Now().UTC(), Thread: "thr_review", Kind: core.MailKindAsk}
	if _, err := b.st.InsertMailMessage(ctx, threaded); err != nil {
		t.Fatal(err)
	}
	b.srv.Mailbox().Retry(ctx)
	if got, _ := a.st.GetMailMessage(ctx, threaded.ID); got == nil || got.Thread != "thr_review" || got.Kind != core.MailKindAsk {
		t.Fatalf("threaded message on A = %+v", got)
	}

	// 4. Offline: A stops listening, B sends, A comes back: it arrives once.
	a.stop()
	offline, err := b.srv.Mailbox().Send(ctx, "agent:ask1", "agent:reviewer@"+a.id, "Are you there?")
	if err != nil || offline.DeliveredAt != nil || offline.Attempts != 1 {
		t.Fatalf("while A is down = %+v, %v", offline, err)
	}
	a.start()
	b.srv.Mailbox().Retry(ctx)
	b.srv.Mailbox().Retry(ctx)
	if got, _ := b.st.GetMailMessage(ctx, offline.ID); got == nil || got.DeliveredAt == nil {
		t.Fatalf("after A is back = %+v", got)
	}
	count := 0
	for _, text := range mailEvents(a.records, "rev1") {
		if strings.Contains(text, "Are you there?") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("the offline message arrived %d times", count)
	}

	// 5. Refuse: a party without a contact is refused by B itself, and by A
	// when B's check is skipped.
	if _, err := b.srv.Mailbox().Send(ctx, "agent:str1", "agent:reviewer@"+a.id, "hello"); err == nil {
		t.Fatal("a non-contact wrote across hubs")
	}
	_, peering := b.srv.networkServices()
	direct := core.MailMessage{ID: "mail_" + uuid.NewString(), From: "agent:str1", To: "agent:reviewer@" + a.id, Text: "hello", CreatedAt: time.Now().UTC()}
	if err := peering.Send(ctx, a.id, direct); err == nil || !strings.Contains(err.Error(), "not contacts") {
		t.Fatalf("A taking a non-contact's message = %v", err)
	}
	if got, _ := a.st.GetMailMessage(ctx, direct.ID); got != nil {
		t.Fatalf("A kept a refused message: %+v", got)
	}

	// A replayed envelope gets the same answer and does nothing more.
	before := len(a.records.events("rev1"))
	replayed := core.MailMessage{ID: "mail_" + uuid.NewString(), From: "agent:asker@" + b.id, To: "agent:reviewer@" + a.id,
		Text: "Once only", CreatedAt: time.Now().UTC()}
	payload, signature := sealedEnvelope(t, b, a, b.identity(), core.EnvelopeMessage, map[string]any{"message": replayed})
	for i := 0; i < 2; i++ {
		if code, reply := a.post(network.InboxPath, payload, signature); code != http.StatusOK || reply.Status != core.EnvelopeAccepted {
			t.Fatalf("delivery %d = %d %+v", i, code, reply)
		}
	}
	// The same envelope id with another message inside is not taken either:
	// the id is what makes it a replay.
	var sent core.Envelope
	_ = json.Unmarshal(payload, &sent)
	again := replayed
	again.ID, again.Text = "mail_"+uuid.NewString(), "Twice?"
	payload, signature = sealedEnvelopeWithID(t, b, a, b.identity(), sent.ID, core.EnvelopeMessage, map[string]any{"message": again})
	if code, reply := a.post(network.InboxPath, payload, signature); code != http.StatusOK || reply.Status != core.EnvelopeAccepted {
		t.Fatalf("a replayed id = %d %+v", code, reply)
	}
	if after := len(a.records.events("rev1")); after != before+1 {
		t.Fatalf("a replayed envelope was taken %d times", after-before)
	}
	if got, _ := a.st.GetMailMessage(context.Background(), again.ID); got != nil {
		t.Fatalf("A kept the replayed envelope's message: %+v", got)
	}

	// An envelope signed with another key is refused.
	impostor, err := network.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	forged := replayed
	forged.ID, forged.Text = "mail_"+uuid.NewString(), "I am B, honestly"
	payload, signature = sealedEnvelope(t, b, a, impostor, core.EnvelopeMessage, map[string]any{"message": forged})
	if code, reply := a.post(network.InboxPath, payload, signature); code != http.StatusUnprocessableEntity || !strings.Contains(reply.Reason, "signature") {
		t.Fatalf("a forged envelope = %d %+v", code, reply)
	}

	// A hub that comes back with a new key is refused until it is re-pinned.
	descriptor, _ := a.srv.NetworkDescriptor(ctx)
	newBox, _ := network.GenerateIdentity()
	descriptor.BoxKey = base64.StdEncoding.EncodeToString(newBox.BoxPublic[:])
	cardDocument, _ := a.share(reviewer.ID)
	payload, signature = sealedEnvelope(t, a, b, a.identity(), core.EnvelopeContactRequest, map[string]any{
		"request_id": "ncr_" + uuid.NewString(), "hub": descriptor, "card": cardDocument, "to_handle": "asker",
	})
	if code, reply := b.post(network.InboxPath, payload, signature); code != http.StatusUnprocessableEntity || !strings.Contains(reply.Reason, "keys") {
		t.Fatalf("new keys = %d %+v", code, reply)
	}
	if peer := b.peer(a.id); peer.KeyChangedAt == nil || peer.NewBoxKey != descriptor.BoxKey {
		t.Fatalf("peer after new keys = %+v", peer)
	}
	if _, err := a.srv.Mailbox().Send(ctx, "agent:rev1", "agent:asker@"+b.id, "Still there?"); err == nil || !strings.Contains(err.Error(), "re-pin") {
		t.Fatalf("mail from a hub with new keys = %v", err)
	}
	var repinned core.Peer
	b.must(http.MethodPost, "/api/v1/network/peers/"+a.id+"/repin", nil, &repinned)
	if repinned.BoxKey != descriptor.BoxKey || repinned.KeyChangedAt != nil {
		t.Fatalf("repinned = %+v", repinned)
	}
	if _, err := a.srv.Mailbox().Send(ctx, "agent:rev1", "agent:asker@"+b.id, "Back again."); err != nil {
		t.Fatalf("mail after re-pin = %v", err)
	}
	if got := mailEvents(b.records, "ask1"); len(got) != 2 || !strings.Contains(got[1], "Back again.") {
		t.Fatalf("asker was handed %v", got)
	}
}

func TestContactRequestsOverTheHubLimitAreDropped(t *testing.T) {
	a, b := newNetworkHub(t, "Hub A"), newNetworkHub(t, "Hub B")
	a.records.addAgent(t, "rev1", "Reviewer")
	b.records.addAgent(t, "ask1", "Asker")
	b.records.addAgent(t, "ask2", "Second asker")
	a.srv.SetNetworkLimits(func(context.Context) core.NetworkLimits { return core.NetworkLimits{RequestsPerHubPerDay: 1} })
	reviewer := a.card("reviewer", "agent:rev1", core.CardVisibilityLink)
	_, link := a.share(reviewer.ID)
	var imported networkCardImport
	b.must(http.MethodPost, "/api/v1/network/cards/import", map[string]string{"card": link}, &imported)
	for _, handle := range []string{"asker", "asker-two"} {
		subject := map[string]string{"asker": "agent:ask1", "asker-two": "agent:ask2"}[handle]
		local := b.card(handle, subject, core.CardVisibilityLink)
		var contact core.NetworkContact
		b.must(http.MethodPost, "/api/v1/network/contacts", map[string]string{"local_card": local.ID, "remote_card": imported.Card.ID}, &contact)
		if contact.Status != core.NetworkContactPending {
			t.Fatalf("%s's request = %+v", handle, contact)
		}
	}
	var waiting []core.NetworkContact
	a.must(http.MethodGet, "/api/v1/network/requests", nil, &waiting)
	if len(waiting) != 1 || waiting[0].RemoteHandle != "asker" {
		t.Fatalf("requests on A = %+v", waiting)
	}
}

func TestAPrivateCardIsNotServedAndCannotBeAskedFor(t *testing.T) {
	a, b := newNetworkHub(t, "Hub A"), newNetworkHub(t, "Hub B")
	a.records.addAgent(t, "rev1", "Reviewer")
	b.records.addAgent(t, "ask1", "Asker")
	reviewer := a.card("reviewer", "agent:rev1", core.CardVisibilityPrivate)
	response, err := http.Get("http://" + a.addr + "/network/v1/cards/reviewer")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("a private card = %d", response.StatusCode)
	}
	if code := a.code(http.MethodGet, "/api/v1/network/cards/"+reviewer.ID+"/share", nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("sharing a private card = %d", code)
	}
	// Its owner opens it to holders of the link, which B imports; the owner
	// then makes it private again, and B's request is refused.
	a.must(http.MethodPut, "/api/v1/network/cards/"+reviewer.ID, map[string]any{"visibility": core.CardVisibilityLink}, nil)
	_, link := a.share(reviewer.ID)
	var imported networkCardImport
	b.must(http.MethodPost, "/api/v1/network/cards/import", map[string]string{"card": link}, &imported)
	var updated networkCardView
	a.must(http.MethodPut, "/api/v1/network/cards/"+reviewer.ID, map[string]any{"visibility": core.CardVisibilityPrivate}, &updated)
	if updated.Version < 3 {
		t.Fatalf("version after two changes = %d", updated.Version)
	}
	asker := b.card("asker", "agent:ask1", core.CardVisibilityLink)
	var contact core.NetworkContact
	b.must(http.MethodPost, "/api/v1/network/contacts", map[string]string{"local_card": asker.ID, "remote_card": imported.Card.ID}, &contact)
	if contact.Status != core.NetworkContactDeclined || !strings.Contains(contact.Problem, "no card") {
		t.Fatalf("asking for a private card = %+v", contact)
	}
}

func TestMembersReachOnlyTheirOwnNetworkRoutes(t *testing.T) {
	for _, route := range []struct {
		method, path string
		allowed      bool
	}{
		{http.MethodGet, "/api/v1/network/hub", true},
		{http.MethodPut, "/api/v1/network/hub", false},
		{http.MethodGet, "/api/v1/network/cards", true},
		{http.MethodPost, "/api/v1/network/cards/import", true},
		{http.MethodPut, "/api/v1/network/cards/card_1", true},
		{http.MethodGet, "/api/v1/network/cards/card_1/share", true},
		{http.MethodPost, "/api/v1/network/requests/nct_1/accept", true},
		{http.MethodDelete, "/api/v1/network/contacts/nct_1", true},
		{http.MethodPost, "/api/v1/network/peers/hx1/repin", false},
		{http.MethodDelete, "/api/v1/network/peers/hx1", false},
		{http.MethodGet, "/api/v1/network/cards//share", false},
	} {
		if got := memberRouteAllowed(route.method, route.path); got != route.allowed {
			t.Errorf("a member may %s %s: %v, want %v", route.method, route.path, got, route.allowed)
		}
	}
}

func hasParty(parties []core.MailParty, address string) bool {
	for _, party := range parties {
		if party.Address == address {
			return true
		}
	}
	return false
}

// Seen in the network test of 2026-11-28: a request the other hub dropped
// over its limit stayed "pending" on the asking hub for ever. After
// NetworkContactRequestExpiry it is shown as expired, with what to do.
func TestAnUnansweredContactRequestExpiresOnTheAskingHub(t *testing.T) {
	a, b := newNetworkHub(t, "Hub A"), newNetworkHub(t, "Hub B")
	a.records.addAgent(t, "rev1", "Reviewer")
	b.records.addAgent(t, "ask1", "Asker")
	reviewer := a.card("reviewer", "agent:rev1", core.CardVisibilityLink)
	_, link := a.share(reviewer.ID)
	var imported networkCardImport
	b.must(http.MethodPost, "/api/v1/network/cards/import", map[string]string{"card": link}, &imported)
	local := b.card("asker", "agent:ask1", core.CardVisibilityLink)
	var contact core.NetworkContact
	b.must(http.MethodPost, "/api/v1/network/contacts", map[string]string{"local_card": local.ID, "remote_card": imported.Card.ID}, &contact)

	stored, err := b.st.GetNetworkContact(context.Background(), contact.ID)
	if err != nil || stored == nil {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
	stored.RequestedAt = time.Now().Add(-core.NetworkContactRequestExpiry - time.Hour)
	if err := b.st.SaveNetworkContact(context.Background(), *stored); err != nil {
		t.Fatal(err)
	}
	var requests []core.NetworkContact
	b.must(http.MethodGet, "/api/v1/network/requests", nil, &requests)
	if len(requests) != 1 || requests[0].Status != core.NetworkContactExpired || !strings.Contains(requests[0].Problem, "Ask again") {
		t.Fatalf("requests on B = %+v", requests)
	}
	// Only the view changes: the stored request still waits, so a late
	// acceptance still makes the contact.
	if again, _ := b.st.GetNetworkContact(context.Background(), contact.ID); again.Status != core.NetworkContactPending {
		t.Fatalf("stored status = %q", again.Status)
	}
}
