package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/config"
	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/network"
	"github.com/wangning19940904/AgentMux/store"
)

// testDirectory is a server run as a directory, reachable over HTTP the way
// hubs reach it.
type testDirectory struct {
	server *Server
	store  *store.Store
	url    string
}

func newTestDirectory(t *testing.T) *testDirectory {
	t.Helper()
	return newTestDirectoryWith(t, func(*config.Config) {})
}

func newTestDirectoryWith(t *testing.T, configure func(*config.Config)) *testDirectory {
	t.Helper()
	st, err := store.OpenLegacySQLite(filepath.Join(t.TempDir(), "directory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cfg := config.Default()
	cfg.Remote.HostsFile = filepath.Join(t.TempDir(), "missing-remotes.json")
	cfg.Network.Directory = true
	configure(cfg)
	s := New(Dependencies{Config: cfg, Store: st})
	// GET /network/v1/hub is package A's; this stands in for it on the
	// test's own mux.
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+network.HubPath, func(w http.ResponseWriter, r *http.Request) {
		descriptor, err := s.NetworkDescriptor(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, descriptor)
	})
	mux.Handle("/network/v1/", s.NetworkMux())
	web := httptest.NewServer(mux)
	t.Cleanup(web.Close)
	return &testDirectory{server: s, store: st, url: web.URL}
}

// invite issues an invite through the operator's route and returns its code.
func (d *testDirectory) invite(t *testing.T) string {
	t.Helper()
	rec := doJSON(t, d.server, http.MethodPost, "/api/v1/network/directory/invites", map[string]any{"note": "test"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("invite: %d %s", rec.Code, rec.Body.String())
	}
	var reply struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	return reply.Code
}

// testHub is a hub with a fake card service.
type testHub struct {
	server   *Server
	store    *store.Store
	identity *network.Identity
	book     *fakeCardBook
}

func newTestHub(t *testing.T, name string) *testHub {
	t.Helper()
	s, st := newTestServer(t)
	identity, _, err := s.NetworkIdentity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetNetworkProfile(context.Background(), name, nil); err != nil {
		t.Fatal(err)
	}
	book := &fakeCardBook{server: s}
	s.SetNetworkCards(book)
	return &testHub{server: s, store: st, identity: identity, book: book}
}

// join joins a directory and returns the joined directory's id.
func (h *testHub) join(t *testing.T, directory *testDirectory, invite string) string {
	t.Helper()
	rec := doJSON(t, h.server, http.MethodPost, "/api/v1/network/directories", map[string]string{"url": directory.url, "invite": invite})
	if rec.Code != http.StatusCreated {
		t.Fatalf("join: %d %s", rec.Code, rec.Body.String())
	}
	var reply struct {
		Directory struct {
			ID string `json:"id"`
		} `json:"directory"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	return reply.Directory.ID
}

func (h *testHub) sync(t *testing.T, directoryID string) network.DirectorySyncResult {
	t.Helper()
	rec := doJSON(t, h.server, http.MethodPost, "/api/v1/network/directories/"+directoryID+"/sync", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync: %d %s", rec.Code, rec.Body.String())
	}
	var result network.DirectorySyncResult
	_ = json.Unmarshal(rec.Body.Bytes(), &result)
	return result
}

func (h *testHub) search(t *testing.T, query string) network.DirectorySearchResults {
	t.Helper()
	rec := doJSON(t, h.server, http.MethodGet, "/api/v1/network/directory/search?"+query, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("search: %d %s", rec.Code, rec.Body.String())
	}
	var results network.DirectorySearchResults
	if err := json.Unmarshal(rec.Body.Bytes(), &results); err != nil {
		t.Fatal(err)
	}
	return results
}

// signCard makes this hub's signed document of a card.
func (h *testHub) signCard(t *testing.T, card core.PublicCard) core.CardDocument {
	t.Helper()
	descriptor, err := h.server.NetworkDescriptor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	document, err := h.identity.SignCard(descriptor, card)
	if err != nil {
		t.Fatal(err)
	}
	return document
}

// fakeCardBook stands in for package A's card service.
type fakeCardBook struct {
	server *Server
	mu     sync.Mutex
	cards  []core.Card
	saved  []savedRemoteCard
}

type savedRemoteCard struct {
	document           core.CardDocument
	source, importedBy string
}

func (b *fakeCardBook) set(cards ...core.Card) {
	b.mu.Lock()
	b.cards = cards
	b.mu.Unlock()
}

func (b *fakeCardBook) LocalCard(_ context.Context, id string) (*core.Card, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, card := range b.cards {
		if card.ID == id {
			return &card, nil
		}
	}
	return nil, nil
}

func (b *fakeCardBook) LocalCardByHandle(context.Context, string) (*core.Card, error) {
	return nil, nil
}
func (b *fakeCardBook) LocalCardBySubject(context.Context, string) (*core.Card, error) {
	return nil, nil
}

func (b *fakeCardBook) ListLocalCards(context.Context) ([]core.Card, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]core.Card(nil), b.cards...), nil
}

func (b *fakeCardBook) Document(ctx context.Context, card core.Card) (core.CardDocument, error) {
	identity, _, err := b.server.NetworkIdentity(ctx)
	if err != nil {
		return core.CardDocument{}, err
	}
	descriptor, err := b.server.NetworkDescriptor(ctx)
	if err != nil {
		return core.CardDocument{}, err
	}
	return identity.SignCard(descriptor, card.PublicCard)
}

func (b *fakeCardBook) RemoteCard(context.Context, string) (*core.RemoteCard, error) { return nil, nil }
func (b *fakeCardBook) RemoteCardByAddress(context.Context, string, string) (*core.RemoteCard, error) {
	return nil, nil
}

func (b *fakeCardBook) SaveRemoteCard(_ context.Context, document core.CardDocument, source, importedBy string) (*core.RemoteCard, error) {
	if err := network.VerifyCard(document); err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.saved = append(b.saved, savedRemoteCard{document: document, source: source, importedBy: importedBy})
	b.mu.Unlock()
	return &core.RemoteCard{ID: "rc_1", HubID: document.Hub.HubID, Handle: document.Card.Handle, Document: document, Source: source,
		ImportedBy: importedBy}, nil
}

func directoryCard(id, handle, name string, version int, skills ...core.CardSkill) core.Card {
	return core.Card{
		ID: id, Visibility: core.CardVisibilityDirectory,
		PublicCard: core.PublicCard{Handle: handle, Kind: core.CardKindAgent, Name: name, Skills: skills,
			InboundMode: core.InboundContactsOnly, Version: version},
	}
}

// sendSigned posts a body signed by a hub straight to the directory.
func sendSigned(t *testing.T, base, method, path string, body []byte, signature string) (int, network.DirectoryReply) {
	t.Helper()
	request, _ := http.NewRequest(method, base+path, bytes.NewReader(body))
	request.Header.Set(core.EnvelopeSignatureHeader, signature)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var reply network.DirectoryReply
	_ = json.NewDecoder(response.Body).Decode(&reply)
	return response.StatusCode, reply
}

func signedBody(t *testing.T, identity *network.Identity, method, path string, payload any) ([]byte, string) {
	t.Helper()
	request, signature, err := identity.NewSignedRequest(method, path, payload, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(request)
	return body, signature
}

func publishDocument(t *testing.T, hub *testHub, base string, document any, handle string) (int, network.DirectoryReply) {
	t.Helper()
	raw, _ := json.Marshal(document)
	path := network.DirectoryCardsPath + "/" + handle
	body, signature := signedBody(t, hub.identity, http.MethodPut, path, network.DirectoryPublish{Document: raw})
	return sendSigned(t, base, http.MethodPut, path, body, signature)
}

func TestJoiningADirectoryNeedsAnInviteThatIsGoodAndUnused(t *testing.T) {
	directory := newTestDirectory(t)
	alice, bob := newTestHub(t, "Alice"), newTestHub(t, "Bob")
	code := directory.invite(t)

	id := alice.join(t, directory, code)
	if id == "" {
		t.Fatal("the join returned no directory id")
	}
	rec := doJSON(t, bob.server, http.MethodPost, "/api/v1/network/directories", map[string]string{"url": directory.url, "invite": code})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "invite") {
		t.Fatalf("a used invite: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, bob.server, http.MethodPost, "/api/v1/network/directories", map[string]string{"url": directory.url, "invite": "amxinv-wrong"})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a wrong invite: %d %s", rec.Code, rec.Body.String())
	}
	bob.join(t, directory, directory.invite(t))

	// The hub pinned the directory's key.
	directoryIdentity, _, _ := directory.server.NetworkIdentity(context.Background())
	rec = doJSON(t, alice.server, http.MethodGet, "/api/v1/network/directories", nil)
	var listed struct {
		Directories []struct {
			HubID       string `json:"hub_id"`
			Fingerprint string `json:"fingerprint"`
		} `json:"directories"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listed)
	if len(listed.Directories) != 1 || listed.Directories[0].HubID != directoryIdentity.HubID ||
		listed.Directories[0].Fingerprint != network.Fingerprint(directoryIdentity.SignPublic) {
		t.Fatalf("joined directories: %s", rec.Body.String())
	}
	// The operator sees both hubs and both invites spent; no code is kept.
	rec = doJSON(t, directory.server, http.MethodGet, "/api/v1/network/directory/hubs", nil)
	if strings.Count(rec.Body.String(), `"hub_id"`) != 2 {
		t.Fatalf("hubs: %s", rec.Body.String())
	}
	rec = doJSON(t, directory.server, http.MethodGet, "/api/v1/network/directory/invites", nil)
	if strings.Count(rec.Body.String(), `"used_by"`) != 2 || strings.Contains(rec.Body.String(), code) {
		t.Fatalf("invites: %s", rec.Body.String())
	}
}

func TestAJoinedHubThatPresentsOtherKeysIsRefused(t *testing.T) {
	directory := newTestDirectory(t)
	alice := newTestHub(t, "Alice")
	alice.join(t, directory, directory.invite(t))

	descriptor, _ := alice.server.NetworkDescriptor(context.Background())
	other, _ := network.GenerateIdentity()
	descriptor.BoxKey = other.Descriptor("", nil, time.Now()).BoxKey
	body, signature := signedBody(t, alice.identity, http.MethodPost, network.DirectoryHubsPath,
		network.DirectoryJoin{Descriptor: descriptor, Invite: directory.invite(t)})
	if status, reply := sendSigned(t, directory.url, http.MethodPost, network.DirectoryHubsPath, body, signature); status != http.StatusForbidden {
		t.Fatalf("a join with another box key: %d %+v", status, reply)
	}

	// A request in alice's name signed by another key.
	request, _, _ := alice.identity.NewSignedRequest(http.MethodPost, network.DirectoryReportsPath,
		network.DirectoryReportBody{HubID: alice.identity.HubID, Reason: "spam"}, time.Now())
	forged, _ := other.Sign(request)
	raw, _ := json.Marshal(request)
	if status, _ := sendSigned(t, directory.url, http.MethodPost, network.DirectoryReportsPath, raw, "ed25519="+forged); status != http.StatusUnauthorized {
		t.Fatalf("a request signed by another key: %d", status)
	}
}

func TestADirectoryTakesOnlyACurrentCardItsOwnHubSigned(t *testing.T) {
	directory := newTestDirectory(t)
	alice, bob := newTestHub(t, "Alice"), newTestHub(t, "Bob")
	alice.join(t, directory, directory.invite(t))
	bob.join(t, directory, directory.invite(t))

	card := core.PublicCard{Handle: "reviewer", Kind: core.CardKindAgent, Name: "Reviewer", InboundMode: core.InboundContactsOnly, Version: 3}
	document := alice.signCard(t, card)
	if status, reply := publishDocument(t, alice, directory.url, document, "reviewer"); status != http.StatusOK {
		t.Fatalf("a valid card: %d %+v", status, reply)
	}

	// One byte changed after signing.
	raw, _ := json.Marshal(document)
	tampered := bytes.Replace(raw, []byte(`"Reviewer"`), []byte(`"Reviewes"`), 1)
	if status, reply := publishDocument(t, alice, directory.url, json.RawMessage(tampered), "reviewer"); status != http.StatusUnprocessableEntity {
		t.Fatalf("a card with one byte changed: %d %+v", status, reply)
	}

	// Bob publishing alice's card, validly signed by alice.
	if status, reply := publishDocument(t, bob, directory.url, document, "reviewer"); status != http.StatusForbidden {
		t.Fatalf("another hub's card: %d %+v", status, reply)
	}

	older := card
	older.Version = 2
	if status, reply := publishDocument(t, alice, directory.url, alice.signCard(t, older), "reviewer"); status != http.StatusConflict {
		t.Fatalf("an older version: %d %+v", status, reply)
	}
	same := card
	same.Description = "now with a description"
	if status, reply := publishDocument(t, alice, directory.url, alice.signCard(t, same), "reviewer"); status != http.StatusOK {
		t.Fatalf("the same version again: %d %+v", status, reply)
	}
	// The directory keeps the document exactly as signed.
	stored, err := directory.store.GetDirectoryCard(context.Background(), alice.identity.HubID, "reviewer")
	if err != nil || stored == nil {
		t.Fatalf("stored card: %v %v", stored, err)
	}
	var kept core.CardDocument
	_ = json.Unmarshal(stored.Document, &kept)
	if err := network.VerifyCard(kept); err != nil || kept.Card.Description != "now with a description" {
		t.Fatalf("the kept document: %v %+v", err, kept.Card)
	}

	// A hub that never joined cannot publish.
	carol := newTestHub(t, "Carol")
	if status, _ := publishDocument(t, carol, directory.url, carol.signCard(t, card), "reviewer"); status != http.StatusUnauthorized {
		t.Fatalf("a hub that did not join: %d", status)
	}
}

func TestASignedRequestCannotBeSentTwiceOrLate(t *testing.T) {
	directory := newTestDirectory(t)
	alice := newTestHub(t, "Alice")
	alice.join(t, directory, directory.invite(t))

	body, signature := signedBody(t, alice.identity, http.MethodPost, network.DirectoryReportsPath,
		network.DirectoryReportBody{HubID: alice.identity.HubID, Handle: "someone", Reason: "spam"})
	if status, reply := sendSigned(t, directory.url, http.MethodPost, network.DirectoryReportsPath, body, signature); status != http.StatusOK {
		t.Fatalf("the first report: %d %+v", status, reply)
	}
	if status, reply := sendSigned(t, directory.url, http.MethodPost, network.DirectoryReportsPath, body, signature); status != http.StatusUnauthorized ||
		!strings.Contains(reply.Reason, "already") {
		t.Fatalf("the same report replayed: %d %+v", status, reply)
	}

	late, _, _ := alice.identity.NewSignedRequest(http.MethodPost, network.DirectoryReportsPath,
		network.DirectoryReportBody{HubID: alice.identity.HubID, Reason: "spam"}, time.Now().Add(-core.EnvelopeClockSkew-time.Minute))
	lateSignature, _ := alice.identity.Sign(late)
	raw, _ := json.Marshal(late)
	if status, _ := sendSigned(t, directory.url, http.MethodPost, network.DirectoryReportsPath, raw, "ed25519="+lateSignature); status != http.StatusUnauthorized {
		t.Fatalf("a request from too long ago: %d", status)
	}

	rec := doJSON(t, directory.server, http.MethodGet, "/api/v1/network/directory/reports", nil)
	if strings.Count(rec.Body.String(), `"reason"`) != 1 {
		t.Fatalf("reports kept: %s", rec.Body.String())
	}
}

func TestSearchFindsASkillWordAcrossTwoHubs(t *testing.T) {
	directory := newTestDirectory(t)
	alice, bob := newTestHub(t, "Alice"), newTestHub(t, "Bob")
	aliceDir := alice.join(t, directory, directory.invite(t))
	bobDir := bob.join(t, directory, directory.invite(t))

	alice.book.set(
		directoryCard("card_a1", "reviewer", "Go Reviewer", 1, core.CardSkill{ID: "review", Name: "Code review", Tags: []string{"golang"}}),
		directoryCard("card_a2", "writer", "Doc Writer", 1, core.CardSkill{ID: "docs", Name: "Documentation"}),
	)
	bob.book.set(directoryCard("card_b1", "checker", "Checker", 1, core.CardSkill{ID: "audit", Name: "Security REVIEW"}))
	alice.sync(t, aliceDir)
	bob.sync(t, bobDir)

	results := bob.search(t, "skill=review")
	if len(results.Results) != 2 || results.Dropped != 0 {
		t.Fatalf("skill=review: %+v", results)
	}
	hubs := map[string]string{}
	for _, result := range results.Results {
		hubs[result.HubID] = result.Handle
		if result.DirectoryID != bobDir || result.Fingerprint == "" {
			t.Fatalf("a result without its directory or key: %+v", result)
		}
	}
	if hubs[alice.identity.HubID] != "reviewer" || hubs[bob.identity.HubID] != "checker" {
		t.Fatalf("results by hub: %v", hubs)
	}
	if got := bob.search(t, "q=golang"); len(got.Results) != 1 || got.Results[0].Handle != "reviewer" {
		t.Fatalf("q=golang: %+v", got)
	}
	if got := bob.search(t, "q=doc+writer"); len(got.Results) != 1 || got.Results[0].Handle != "writer" {
		t.Fatalf("q=doc writer: %+v", got)
	}
	// Paged: one at a time, every card once.
	first := bob.search(t, "limit=1")
	next := first.Next[bobDir]
	if len(first.Results) != 1 || next == "" {
		t.Fatalf("first page: %+v", first)
	}
	second := bob.search(t, "limit=1&directory="+bobDir+"&after="+url.QueryEscape(next))
	if len(second.Results) != 1 || second.Results[0].Handle == first.Results[0].Handle {
		t.Fatalf("second page: %+v", second)
	}
}

func TestABannedHubLeavesSearchAndCannotPublish(t *testing.T) {
	directory := newTestDirectory(t)
	alice, bob := newTestHub(t, "Alice"), newTestHub(t, "Bob")
	aliceDir := alice.join(t, directory, directory.invite(t))
	bobDir := bob.join(t, directory, directory.invite(t))
	alice.book.set(directoryCard("card_a1", "reviewer", "Reviewer", 1, core.CardSkill{ID: "review", Name: "Review"}))
	alice.sync(t, aliceDir)
	if got := bob.search(t, "skill=review"); len(got.Results) != 1 {
		t.Fatalf("before the ban: %+v", got)
	}

	rec := doJSON(t, directory.server, http.MethodPost, "/api/v1/network/directory/hubs/"+alice.identity.HubID+"/ban", map[string]string{"reason": "spam"})
	if rec.Code != http.StatusOK {
		t.Fatalf("ban: %d %s", rec.Code, rec.Body.String())
	}
	if got := bob.search(t, "skill=review"); len(got.Results) != 0 {
		t.Fatalf("a banned hub's card is still listed: %+v", got)
	}
	alice.book.set(directoryCard("card_a1", "reviewer", "Reviewer", 2, core.CardSkill{ID: "review", Name: "Review"}))
	if result := alice.sync(t, aliceDir); len(result.Published) != 0 || len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "banned") {
		t.Fatalf("a banned hub published: %+v", result)
	}
	if got := alice.search(t, "directory="+aliceDir); len(got.Errors) != 1 {
		t.Fatalf("a banned hub searched: %+v", got)
	}

	rec = doJSON(t, directory.server, http.MethodDelete, "/api/v1/network/directory/hubs/"+alice.identity.HubID+"/ban", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("unban: %d %s", rec.Code, rec.Body.String())
	}
	if got := bob.search(t, "skill=review&directory="+bobDir); len(got.Results) != 1 {
		t.Fatalf("after the ban was lifted: %+v", got)
	}
}

func TestSyncPublishesUpdatesAndWithdrawsCards(t *testing.T) {
	directory := newTestDirectory(t)
	alice := newTestHub(t, "Alice")
	ctx := context.Background()
	hubID := alice.identity.HubID

	alice.book.set(
		directoryCard("card_1", "reviewer", "Reviewer", 1),
		directoryCard("card_2", "helper", "Helper", 1),
	)
	// Joining publishes at once.
	id := alice.join(t, directory, directory.invite(t))
	for _, handle := range []string{"reviewer", "helper"} {
		if card, _ := directory.store.GetDirectoryCard(ctx, hubID, handle); card == nil || card.Version != 1 {
			t.Fatalf("%s after join: %+v", handle, card)
		}
	}
	if result := alice.sync(t, id); len(result.Published) != 0 || result.Unchanged != 2 {
		t.Fatalf("a sync with nothing changed: %+v", result)
	}

	// A new version is published again; a card that is no longer
	// directory-visible, one that names another directory, and one that is
	// gone are withdrawn or never sent.
	reviewer := directoryCard("card_1", "reviewer", "Reviewer v2", 2)
	helper := directoryCard("card_2", "helper", "Helper", 1)
	helper.Visibility = core.CardVisibilityHub
	elsewhere := directoryCard("card_3", "elsewhere", "Elsewhere", 1)
	elsewhere.Directories = []string{"dir_other"}
	named := directoryCard("card_4", "named", "Named", 1)
	named.Directories = []string{id}
	alice.book.set(reviewer, helper, elsewhere, named)
	result := alice.sync(t, id)
	if strings.Join(result.Published, ",") != "reviewer,named" && strings.Join(result.Published, ",") != "named,reviewer" {
		t.Fatalf("published: %+v", result)
	}
	if strings.Join(result.Withdrawn, ",") != "helper" {
		t.Fatalf("withdrawn: %+v", result)
	}
	if card, _ := directory.store.GetDirectoryCard(ctx, hubID, "reviewer"); card == nil || card.Version != 2 {
		t.Fatalf("reviewer after update: %+v", card)
	}
	for _, handle := range []string{"helper", "elsewhere"} {
		if card, _ := directory.store.GetDirectoryCard(ctx, hubID, handle); card != nil {
			t.Fatalf("%s is listed: %+v", handle, card)
		}
	}

	// A card that is deleted is withdrawn, and the timer's Sync does the
	// same as the route.
	alice.book.set(named)
	if err := alice.server.netDirectories.client.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if card, _ := directory.store.GetDirectoryCard(ctx, hubID, "reviewer"); card != nil {
		t.Fatalf("a deleted card is listed: %+v", card)
	}

	// Leaving withdraws what is left.
	rec := doJSON(t, alice.server, http.MethodDelete, "/api/v1/network/directories/"+id, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("leave: %d %s", rec.Code, rec.Body.String())
	}
	if card, _ := directory.store.GetDirectoryCard(ctx, hubID, "named"); card != nil {
		t.Fatalf("a card is listed after leaving: %+v", card)
	}
}

func TestSyncWithoutACardServicePublishesNothing(t *testing.T) {
	directory := newTestDirectory(t)
	alice := newTestHub(t, "Alice")
	alice.server.SetNetworkCards(nil)
	id := alice.join(t, directory, directory.invite(t))
	if result := alice.sync(t, id); len(result.Published) != 0 || len(result.Errors) != 0 {
		t.Fatalf("sync without cards: %+v", result)
	}
}

func TestTheClientDropsASearchResultWhoseSignatureFails(t *testing.T) {
	directory := newTestDirectory(t)
	alice, bob := newTestHub(t, "Alice"), newTestHub(t, "Bob")
	aliceDir := alice.join(t, directory, directory.invite(t))
	bobDir := bob.join(t, directory, directory.invite(t))
	alice.book.set(
		directoryCard("card_1", "reviewer", "Reviewer", 1, core.CardSkill{ID: "review", Name: "Review"}),
		directoryCard("card_2", "auditor", "Auditor", 1, core.CardSkill{ID: "review", Name: "Review"}),
	)
	alice.sync(t, aliceDir)

	// The directory's copy of one card is changed behind its hub's back.
	ctx := context.Background()
	stored, _ := directory.store.GetDirectoryCard(ctx, alice.identity.HubID, "reviewer")
	stored.Document = bytes.Replace(stored.Document, []byte(`"Reviewer"`), []byte(`"Reviewed"`), 1)
	stored.SearchText, stored.SkillText = "reviewed", "review"
	if err := directory.store.PutDirectoryCard(ctx, *stored); err != nil {
		t.Fatal(err)
	}

	results := bob.search(t, "skill=review&directory="+bobDir)
	if results.Dropped != 1 || len(results.Results) != 1 || results.Results[0].Handle != "auditor" {
		t.Fatalf("results with one bad card: %+v", results)
	}
	rec := doJSON(t, bob.server, http.MethodPost, "/api/v1/network/directory/import",
		map[string]string{"directory": bobDir, "hub_id": alice.identity.HubID, "handle": "reviewer"})
	if rec.Code == http.StatusCreated || len(bob.book.saved) != 0 {
		t.Fatalf("a card that does not verify was imported: %d %s", rec.Code, rec.Body.String())
	}
}

func TestImportKeepsAVerifiedCardFromTheDirectory(t *testing.T) {
	directory := newTestDirectory(t)
	alice, bob := newTestHub(t, "Alice"), newTestHub(t, "Bob")
	aliceDir := alice.join(t, directory, directory.invite(t))
	bobDir := bob.join(t, directory, directory.invite(t))
	alice.book.set(directoryCard("card_1", "reviewer", "Reviewer", 1))
	alice.sync(t, aliceDir)

	rec := doJSON(t, bob.server, http.MethodPost, "/api/v1/network/directory/import",
		map[string]string{"directory": bobDir, "hub_id": alice.identity.HubID, "handle": "reviewer"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
	if len(bob.book.saved) != 1 {
		t.Fatalf("saved: %+v", bob.book.saved)
	}
	saved := bob.book.saved[0]
	if saved.source != core.RemoteCardFromDirectory+":"+bobDir || saved.importedBy != "" ||
		saved.document.Hub.HubID != alice.identity.HubID || saved.document.Card.Handle != "reviewer" {
		t.Fatalf("saved card: %+v", saved)
	}
	rec = doJSON(t, bob.server, http.MethodPost, "/api/v1/network/directory/import",
		map[string]string{"directory": bobDir, "hub_id": alice.identity.HubID, "handle": "nobody"})
	if rec.Code == http.StatusCreated {
		t.Fatalf("a card the directory does not list was imported: %s", rec.Body.String())
	}
}

func TestSearchWithoutJoiningNeedsTheOperatorsLeave(t *testing.T) {
	directory := newTestDirectory(t)
	ask := func() int {
		response, err := http.Get(directory.url + network.DirectoryCardsPath + "?q=anything")
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response.StatusCode
	}
	if status := ask(); status != http.StatusUnauthorized {
		t.Fatalf("an unsigned search by default: %d", status)
	}
	rec := doJSON(t, directory.server, http.MethodPut, "/api/v1/network/directory/settings", map[string]bool{"open_search": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body.String())
	}
	if status := ask(); status != http.StatusOK {
		t.Fatalf("an unsigned search when open: %d", status)
	}
}

func TestTheOperatorRemovesACard(t *testing.T) {
	directory := newTestDirectory(t)
	alice := newTestHub(t, "Alice")
	alice.book.set(directoryCard("card_1", "reviewer", "Reviewer", 1))
	alice.join(t, directory, directory.invite(t))

	path := "/api/v1/network/directory/cards/" + alice.identity.HubID + "/reviewer"
	if rec := doJSON(t, directory.server, http.MethodDelete, path, nil); rec.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", rec.Code, rec.Body.String())
	}
	if card, _ := directory.store.GetDirectoryCard(context.Background(), alice.identity.HubID, "reviewer"); card != nil {
		t.Fatalf("the card is still listed: %+v", card)
	}
	if rec := doJSON(t, directory.server, http.MethodDelete, path, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("removing it again: %d", rec.Code)
	}
}

func TestOperatorRoutesNeedADirectoryAndAnAdministrator(t *testing.T) {
	hub, _ := newTestServer(t)
	if rec := doJSON(t, hub, http.MethodGet, "/api/v1/network/directory/hubs", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("on a server that is no directory: %d", rec.Code)
	}
	for _, route := range []string{"/api/v1/network/directory/invites", "/api/v1/network/directory/hubs"} {
		if memberRouteAllowed(http.MethodGet, route) || memberRouteAllowed(http.MethodPost, route) {
			t.Fatalf("a member may reach %s", route)
		}
	}
	if memberRouteAllowed(http.MethodPost, "/api/v1/network/directories") || !memberRouteAllowed(http.MethodGet, "/api/v1/network/directory/search") {
		t.Fatal("the member policy for directories is wrong")
	}
	// The directory's routes are on the network listener only.
	request := httptest.NewRequest(http.MethodGet, network.DirectoryCardsPath, nil)
	if _, pattern := hub.mux.Handler(request); pattern != "" && strings.HasPrefix(pattern, "GET /network") {
		t.Fatalf("a network route is on the management mux: %s", pattern)
	}
}

// Seen in the network test of 2026-11-28: a card edit reached the directory
// only at the next periodic sync. A change now asks for a sync at once.
func TestACardChangeReachesTheDirectoryWithoutWaitingForTheTimer(t *testing.T) {
	directory := newTestDirectory(t)
	alice := newTestHub(t, "Alice")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hubID := alice.identity.HubID

	alice.book.set(directoryCard("card_1", "reviewer", "Reviewer", 1))
	alice.join(t, directory, directory.invite(t))
	client := alice.server.netDirectories.client
	go client.Run(ctx, time.Hour, time.Hour)

	alice.book.set(directoryCard("card_1", "reviewer", "Reviewer v2", 2))
	client.CardsChanged()
	client.CardsChanged() // a burst asks once
	deadline := time.Now().Add(15 * time.Second)
	for {
		card, _ := directory.store.GetDirectoryCard(ctx, hubID, "reviewer")
		if card != nil && card.Version == 2 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the directory still has %+v", card)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
