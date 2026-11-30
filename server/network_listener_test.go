package server

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

func freeNetworkPort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	return addr
}

func getNetworkDescriptor(t *testing.T, addr string) int {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + addr + "/network/v1/hub")
	if err != nil {
		return 0
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// The Console turns the listener on and off without a restart, keeps the
// address for the next start, and leaves the name and addresses alone.
func TestNetworkListenFromConsole(t *testing.T) {
	srv, _ := newTestServer(t)
	hub := &networkHub{t: t, srv: srv}
	hub.must(http.MethodPut, "/api/v1/network/hub", map[string]any{"name": "north", "endpoints": []string{"http://north.example"}}, nil)

	addr := freeNetworkPort(t)
	var view networkHubView
	hub.must(http.MethodPut, "/api/v1/network/hub", map[string]any{"listen": addr}, &view)
	t.Cleanup(func() { _ = srv.switchNetworkListen(context.Background(), "") })
	if !view.Listening || view.ListenAddress != addr || view.StoredListen != addr || view.ListenError != "" {
		t.Fatalf("after turning on: %+v", view)
	}
	if view.Name != "north" || len(view.StoredEndpoints) != 1 {
		t.Fatalf("turning the listener on changed the profile: %+v", view)
	}
	if code := getNetworkDescriptor(t, addr); code != http.StatusOK {
		t.Fatalf("GET /network/v1/hub on the listener = %d", code)
	}

	// The same address again changes nothing.
	hub.must(http.MethodPut, "/api/v1/network/hub", map[string]any{"listen": addr}, &view)
	if !view.Listening || view.ListenAddress != addr {
		t.Fatalf("after setting the same address: %+v", view)
	}

	// A taken address is refused and the listener stays where it was.
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/network/hub", map[string]any{"listen": taken.Addr().String()}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("taken address = %d %s", rec.Code, rec.Body.String())
	}
	hub.must(http.MethodGet, "/api/v1/network/hub", nil, &view)
	if !view.Listening || view.ListenAddress != addr || view.StoredListen != addr {
		t.Fatalf("after a refused address: %+v", view)
	}

	for _, bad := range []string{"nonsense", "host:", ":0", "70000"} {
		if rec := doJSON(t, srv, http.MethodPut, "/api/v1/network/hub", map[string]any{"listen": bad}); rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("listen %q = %d %s", bad, rec.Code, rec.Body.String())
		}
	}

	hub.must(http.MethodPut, "/api/v1/network/hub", map[string]any{"listen": ""}, &view)
	if view.Listening || view.StoredListen != "" {
		t.Fatalf("after turning off: %+v", view)
	}
	if code := getNetworkDescriptor(t, addr); code != 0 {
		t.Fatalf("the listener still answers after turning off: %d", code)
	}
}

// The address the Console set opens again when the server starts.
func TestNetworkListenStoredOpensAtStart(t *testing.T) {
	srv, st := newTestServer(t)
	if _, _, err := srv.NetworkIdentity(context.Background()); err != nil {
		t.Fatal(err)
	}
	addr := freeNetworkPort(t)
	if err := st.SetNetworkListen(context.Background(), addr); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.startNetwork(ctx); err != nil {
		t.Fatal(err)
	}
	if code := getNetworkDescriptor(t, addr); code != http.StatusOK {
		t.Fatalf("GET /network/v1/hub on the stored address = %d", code)
	}
	cancel()
	srv.net.mu.Lock()
	stop := srv.net.listenStop
	srv.net.mu.Unlock()
	stop()
}

// [network] listen in config.toml wins, and the Console cannot change it.
func TestNetworkListenConfiguredRefusesConsole(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.cfg.Network.Listen = "127.0.0.1:1"
	rec := doJSON(t, srv, http.MethodPut, "/api/v1/network/hub", map[string]any{"listen": freeNetworkPort(t)})
	if rec.Code != http.StatusConflict {
		t.Fatalf("listen with config set = %d %s", rec.Code, rec.Body.String())
	}
	var view networkHubView
	(&networkHub{t: t, srv: srv}).must(http.MethodGet, "/api/v1/network/hub", nil, &view)
	if view.ConfiguredListen != "127.0.0.1:1" || view.StoredListen != "" {
		t.Fatalf("view = %+v", view)
	}
}
