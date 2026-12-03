package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/config"
	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/network"
	"github.com/wangning19940904/AgentMux/store"
)

// The relay (design §5.5): a hub that cannot listen holds a connection to a
// directory, and other hubs reach it through the directory.

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAHubBehindNATIsReachedThroughTheDirectorysRelay(t *testing.T) {
	ctx := context.Background()
	directory := newTestDirectoryWith(t, func(cfg *config.Config) { cfg.Network.Relay = true })

	// A cannot be reached: no listener and no address of its own.
	a, b := newNetworkHub(t, "Hub A"), newNetworkHub(t, "Hub B")
	a.stop()
	a.must(http.MethodPut, "/api/v1/network/hub", map[string]any{"endpoints": []string{}}, nil)
	a.records.addAgent(t, "rev1", "Reviewer")
	b.records.addAgent(t, "ask1", "Asker")

	rec := doJSON(t, a.srv, http.MethodPost, "/api/v1/network/directories", map[string]string{"url": directory.url, "invite": directory.invite(t)})
	if rec.Code != http.StatusCreated {
		t.Fatalf("join: %d %s", rec.Code, rec.Body.String())
	}
	var joined struct {
		Directory struct {
			ID string `json:"id"`
		} `json:"directory"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &joined)
	var view joinedDirectoryView
	a.must(http.MethodPut, "/api/v1/network/directories/"+joined.Directory.ID+"/relay", map[string]bool{"enabled": true}, &view)
	wantEndpoint := directory.url + network.RelayPrefix + a.id
	if view.Relay == nil || view.Relay.Endpoint != wantEndpoint {
		t.Fatalf("relay view = %+v", view.Relay)
	}
	descriptor, err := a.srv.NetworkDescriptor(ctx)
	if err != nil || len(descriptor.Endpoints) != 1 || descriptor.Endpoints[0] != wantEndpoint {
		t.Fatalf("A's endpoints = %v, %v", descriptor.Endpoints, err)
	}

	// Nobody is connected yet: a sender hears 503 and keeps the envelope.
	response, err := http.Post(wantEndpoint+network.InboxPath, "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("an unconnected hub = %d", response.StatusCode)
	}

	relayCtx, stopRelay := context.WithCancel(ctx)
	t.Cleanup(stopRelay)
	client := a.srv.netDirectories.relayClient
	go client.Run(relayCtx)
	waitFor(t, "A's relay connection", func() bool { return client.Status().Connected })
	if connected := directory.server.netDirectories.relay.Connected(); len(connected) != 1 || connected[0].HubID != a.id {
		t.Fatalf("relayed hubs = %+v", connected)
	}

	// B finds A's card, asks for contact; the request reaches A through the
	// relay, and A's acceptance reaches B directly.
	reviewer := a.card("reviewer", "agent:rev1", core.CardVisibilityLink)
	asker := b.card("asker", "agent:ask1", core.CardVisibilityLink)
	_, link := a.share(reviewer.ID)
	var imported networkCardImport
	b.must(http.MethodPost, "/api/v1/network/cards/import", map[string]string{"card": link}, &imported)
	var requested core.NetworkContact
	b.must(http.MethodPost, "/api/v1/network/contacts", map[string]string{"local_card": asker.ID, "remote_card": imported.Card.ID}, &requested)
	var waiting []core.NetworkContact
	a.must(http.MethodGet, "/api/v1/network/requests", nil, &waiting)
	if len(waiting) != 1 || waiting[0].RemoteAddress != "agent:asker@"+b.id {
		t.Fatalf("requests on A = %+v", waiting)
	}
	a.must(http.MethodPost, "/api/v1/network/requests/"+waiting[0].ID+"/accept", nil, nil)
	var contacts []core.NetworkContact
	b.must(http.MethodGet, "/api/v1/network/contacts", nil, &contacts)
	if len(contacts) != 1 || contacts[0].Status != core.NetworkContactAccepted {
		t.Fatalf("contacts on B = %+v", contacts)
	}

	// Mail both ways.
	question, err := b.srv.Mailbox().Send(ctx, "agent:ask1", "agent:reviewer@"+a.id, "Can you review my change?")
	if err != nil || question.DeliveredAt == nil {
		t.Fatalf("question = %+v, %v", question, err)
	}
	if got := mailEvents(a.records, "rev1"); len(got) != 1 || !strings.Contains(got[0], "Can you review my change?") {
		t.Fatalf("reviewer was handed %v", got)
	}
	answer, err := a.srv.Mailbox().Send(ctx, "agent:rev1", "agent:asker@"+b.id, "Looks good to me.")
	if err != nil || answer.DeliveredAt == nil {
		t.Fatalf("answer = %+v, %v", answer, err)
	}

	// A drops its connection: B keeps the message and delivers it once A is
	// back.
	stopRelay()
	waitFor(t, "the relay to notice A left", func() bool { return len(directory.server.netDirectories.relay.Connected()) == 0 })
	offline, err := b.srv.Mailbox().Send(ctx, "agent:ask1", "agent:reviewer@"+a.id, "Are you there?")
	if err != nil || offline.DeliveredAt != nil {
		t.Fatalf("offline message = %+v, %v", offline, err)
	}
	relayCtx, stopRelay = context.WithCancel(ctx)
	t.Cleanup(stopRelay)
	go client.Run(relayCtx)
	waitFor(t, "A to reconnect", func() bool { return client.Status().Connected })
	b.srv.Mailbox().Retry(ctx)
	if got, _ := b.st.GetMailMessage(ctx, offline.ID); got == nil || got.DeliveredAt == nil {
		t.Fatalf("after A is back = %+v", got)
	}
	if got := mailEvents(a.records, "rev1"); len(got) != 2 {
		t.Fatalf("reviewer was handed %v", got)
	}

	// A ban closes the connection, and the relay refuses to take it again.
	if rec := doJSON(t, directory.server, http.MethodPost, "/api/v1/network/directory/hubs/"+a.id+"/ban", map[string]string{"reason": "test"}); rec.Code != http.StatusOK {
		t.Fatalf("ban: %d %s", rec.Code, rec.Body.String())
	}
	waitFor(t, "the ban to close A's connection", func() bool { return !client.Status().Connected })
	waitFor(t, "A's refused reconnect", func() bool { return strings.Contains(client.Status().LastError, "banned") })
}

func TestTheRelayTakesConnectionsOnlyFromJoinedHubs(t *testing.T) {
	directory := newTestDirectoryWith(t, func(cfg *config.Config) { cfg.Network.Relay = true })
	response, err := http.Get(directory.url + network.RelayConnectPath)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("an unsigned connect = %d", response.StatusCode)
	}

	// A hub that never joined is refused, with a reason it can show.
	stranger := newTestHub(t, "Stranger")
	if err := stranger.store.SaveJoinedDirectory(context.Background(), joinedDirectoryFor(t, directory)); err != nil {
		t.Fatal(err)
	}
	client := stranger.server.netDirectories.relayClient
	if err := client.Use(context.Background(), "dir_test"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go client.Run(ctx)
	waitFor(t, "the refusal", func() bool { return strings.Contains(client.Status().LastError, "has not joined") })

	// A directory without network.relay serves no relay.
	plain := newTestDirectory(t)
	response, err = http.Get(plain.url + network.RelayConnectPath)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("connect on a directory without a relay = %d", response.StatusCode)
	}
}

// joinedDirectoryFor is a joined-directory record for a directory the hub
// never actually joined.
func joinedDirectoryFor(t *testing.T, directory *testDirectory) store.JoinedDirectory {
	t.Helper()
	descriptor, err := directory.server.NetworkDescriptor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return store.JoinedDirectory{ID: "dir_test", URL: directory.url, HubID: descriptor.HubID, Name: descriptor.Name,
		Endpoints: []string{directory.url}, SignKey: descriptor.SignKey, BoxKey: descriptor.BoxKey, JoinedAt: time.Now().UTC()}
}
