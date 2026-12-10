package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/hubfront"
	"github.com/wangning19940904/AgentMux/hubha"
	linkpkg "github.com/wangning19940904/AgentMux/link"
	"github.com/wangning19940904/AgentMux/store"
)

// frontPair is a server with a public hub listener and a machine linked to
// it as a node, as agentmux.firebringer.cc and bytedance-macmini are.
type frontPair struct {
	server, machine liveServer
	public          *httptest.Server
	machineID       string
	current         *atomic.Pointer[Server]
}

func newFrontPair(t *testing.T, ctx context.Context) frontPair {
	t.Helper()
	timing := hubfront.Config{LeaseTTL: time.Second, RenewInterval: 200 * time.Millisecond,
		ReturnAfter: time.Second, CatchUpTimeout: 10 * time.Second}
	frontDoorTimingForTest = &timing
	t.Cleanup(func() { frontDoorTimingForTest = nil })

	server := newBackupTestServer(t, ctx)
	// The server's public hub listener, as the tunnel reaches it. It follows
	// whichever server instance runs, so a test can restart the server.
	server.hubLocal = server.hubListenerHandler()
	current := &atomic.Pointer[Server]{}
	current.Store(server.Server)
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := current.Load()
		s.frontWrap(s.hubLocal).ServeHTTP(w, r)
	}))
	t.Cleanup(public.Close)
	server.cfg.Hub.Addr = strings.TrimPrefix(public.URL, "http://")
	server.cfg.Server.ConsoleURL = public.URL
	t.Cleanup(server.stopFront)
	// Hub data the machine must copy before it may serve.
	if _, err := server.st.CreateAccount(ctx, store.NewAccount{Login: "wang", Role: "admin", Password: "correct horse battery"}); err != nil {
		t.Fatal(err)
	}

	machine := newBackupTestServer(t, ctx)
	t.Cleanup(machine.stopFrontMember)
	code, err := server.st.CreateDevicePairingCode(ctx, "macmini")
	if err != nil {
		t.Fatal(err)
	}
	state, err := linkpkg.Pair(ctx, linkpkg.JoinToken{HubURL: public.URL, Code: code.Code}, core.DeviceInfo{Name: "macmini"})
	if err != nil {
		t.Fatal(err)
	}
	path, err := machine.node.statePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := linkpkg.SaveState(path, state); err != nil {
		t.Fatal(err)
	}
	machine.node.start(state)
	waitUntil(t, "the machine's link", func() bool {
		_, ok := server.linkHub.Connection(state.DeviceID)
		return ok
	})
	return frontPair{server: server, machine: machine, public: public, machineID: state.DeviceID, current: current}
}

// restartServer stops the server as a process exit would and starts it
// again on the same database and state, behind the same public address.
func (p *frontPair) restartServer(t *testing.T, ctx context.Context) {
	t.Helper()
	old := p.server
	old.stopFront()
	old.uninstallHA()
	old.linkHub.Close()
	fresh := restartBackupTestServer(t, ctx, old.st, old.cfg.Remote.HostsFile, old.cfg.Hub.StateDir, nil)
	fresh.cfg.Hub.Addr, fresh.cfg.Server.ConsoleURL = old.cfg.Hub.Addr, old.cfg.Server.ConsoleURL
	fresh.hubLocal = fresh.hubListenerHandler()
	t.Cleanup(fresh.stopFront)
	p.current.Store(fresh.Server)
	p.server = fresh
}

func waitUntil(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func hubRole(t *testing.T, st *store.Store) store.HubRole {
	t.Helper()
	state, err := st.HubReplication(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return state.Role
}

// pairThroughFront pairs a new device at the public address, wherever the
// front door passes it.
func pairThroughFront(t *testing.T, public, code string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"code": code, "info": core.DeviceInfo{Name: "phone"}})
	response, err := http.Post(public+linkpkg.PairPath, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("pair through the front door: %d", response.StatusCode)
	}
}

// The whole front door: the machine becomes the primary with the server's
// data, public requests reach it, the server copies it, takes over when it
// drops off, hands the role back when it returns, and stopping leaves the
// server alone again with everything written on either side.
func TestMachineAsPrimaryBehindTheServer(t *testing.T) {
	if os.Getenv("AGENTMUX_TEST_DATABASE_URL") == "" {
		t.Skip("AGENTMUX_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pair := newFrontPair(t, ctx)
	server, machine := pair.server, pair.machine

	// Like bytedance-macmini, the machine was the primary of another hub,
	// at a higher epoch than this pair will start from.
	if err := machine.st.SetHubRole(ctx, store.HubRolePrimary, 6); err != nil {
		t.Fatal(err)
	}
	var view frontView
	if code := server.call(t, http.MethodGet, frontAPIPath, "", nil, &view); code != http.StatusOK || !view.Available || view.Configured {
		t.Fatalf("before = %d %+v", code, view)
	}
	if code := server.call(t, http.MethodPost, frontAPIPath+"/primary", "", map[string]string{"device_id": pair.machineID}, &view); code != http.StatusAccepted {
		t.Fatalf("make the machine primary = %d %+v", code, view)
	}
	waitUntil(t, "the machine to become the primary", func() bool {
		return server.front.Load() != nil && server.front.Load().door.Forwarding() == frontMachine
	})
	if role := hubRole(t, machine.st); role != store.HubRolePrimary {
		t.Fatalf("machine role = %s", role)
	}
	// The server follows with the copy it had: it could take over at once.
	if state, err := server.st.HubReplication(ctx); err != nil || state.Role != store.HubRoleStandby || state.AppliedSeq == 0 {
		t.Fatalf("server after the switch = %+v, %v", state, err)
	}
	// The machine holds the server's data.
	if account, _ := machine.st.GetAccountByLogin(ctx, "wang"); account == nil {
		t.Fatal("the machine has no copy of the server's accounts")
	}
	// The server's own record is no machine of the list, on either side.
	peer := server.front.Load().cfg.PeerDeviceID
	for _, side := range []liveServer{server, machine} {
		devices, err := side.devices.Devices(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, device := range devices {
			if device.ID == peer {
				t.Fatalf("the server's own record is listed as a machine: %+v", device)
			}
		}
	}
	// Join commands and phone links it hands out name the server's address.
	if address, err := machine.hubJoinAddress("", nil); err != nil || address.url != pair.public.URL {
		t.Fatalf("machine's join address = %+v, %v", address, err)
	}
	// It has the server's sign-in and mail settings in use.
	if machine.frontSettingsInUse() == nil || machine.publicConsoleURL() != pair.public.URL {
		t.Fatalf("machine settings = %+v, console %q", machine.frontSettingsInUse(), machine.publicConsoleURL())
	}

	// A device pairing at the public address is served by the machine and
	// copied back to the server.
	code, err := machine.st.CreateDevicePairingCode(ctx, "phone")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.st.CreateDevicePairingCode(ctx, "on the standby"); err == nil {
		t.Fatal("the standby server wrote hub data")
	}
	pairThroughFront(t, pair.public.URL, code.Code)
	waitUntil(t, "the server's copy of the new device", func() bool {
		devices, _ := server.st.ListDevices(ctx)
		for _, device := range devices {
			if device.Name == "phone" {
				return true
			}
		}
		return false
	})

	// The machine drops off the front door: the server takes over.
	m := machine.frontMember.Load()
	cfg := m.cfg
	machine.stopFrontMember()
	waitUntil(t, "the failover to the server", func() bool { return server.front.Load().door.Forwarding() == frontServerName })
	if role := hubRole(t, server.st); role != store.HubRolePrimary {
		t.Fatalf("server role after failover = %s", role)
	}
	written, err := server.st.CreateDevicePairingCode(ctx, "written during the failover")
	if err != nil {
		t.Fatal(err)
	}

	// It comes back: it copies what the server wrote, then is the primary again.
	if err := machine.startFrontMember(cfg); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the return to the machine", func() bool { return server.front.Load().door.Forwarding() == frontMachine })
	if role := hubRole(t, machine.st); role != store.HubRolePrimary {
		t.Fatalf("machine role after return = %s", role)
	}
	pairThroughFront(t, pair.public.URL, written.Code)

	// Back to the server alone.
	var stopped struct {
		Front   frontView `json:"front"`
		Warning string    `json:"warning"`
	}
	if code := server.call(t, http.MethodDelete, frontAPIPath, "", nil, &stopped); code != http.StatusOK || stopped.Front.Configured {
		t.Fatalf("stop = %d %+v", code, stopped)
	}
	if stopped.Warning != "" {
		t.Fatalf("stop warning: %s", stopped.Warning)
	}
	if server.front.Load() != nil {
		t.Fatal("the front door is still up")
	}
	waitUntil(t, "the machine to leave and drop its copy", func() bool {
		return machine.frontMember.Load() == nil && hubRole(t, machine.st) == store.HubRoleNone
	})
	if role := hubRole(t, server.st); role != store.HubRoleNone {
		t.Fatalf("server role after stop = %s", role)
	}
	// The server kept everything written on either side.
	devices, _ := server.st.ListDevices(ctx)
	names := map[string]int{}
	for _, device := range devices {
		names[device.Name]++
	}
	// A device paired at the machine, and one paired with a code the server
	// made while it had taken over, then used after the machine returned.
	if names["phone"] != 1 || names["written during the failover"] != 1 {
		t.Fatalf("devices on the server after stop = %v", names)
	}
	if _, err := server.st.CreateDevicePairingCode(ctx, "after"); err != nil {
		t.Fatal(err)
	}
}

// A machine only takes part when its own hub asks.
func TestFrontMemberSetupComesOnlyFromTheHub(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	machine := newBackupTestServer(t, ctx)
	member := frontMemberConfig{HubURL: "https://hub.example.test", Credential: "c", LeaseSecret: "s", PeerDeviceID: "d"}
	if code := machine.call(t, http.MethodPost, frontMemberPath, "", member, nil); code != http.StatusForbidden {
		t.Fatalf("setup without the hub link header = %d", code)
	}
}

// The front door never passes on the machine's own connection paths, and
// answers its own API whichever hub is the primary.
func TestFrontWrapKeepsPrivatePathsLocal(t *testing.T) {
	s := &Server{}
	local := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("local")) })
	door, err := hubfront.New(hubfront.Config{},
		&hubfront.Backend{Name: frontServerName, Lease: nil, Serve: local},
		&hubfront.Backend{Name: frontMachine, Serve: local})
	if err == nil || door != nil {
		t.Fatal("a backend without Lease was accepted")
	}
	f := &hubFront{links: linkpkg.NewHub(frontRegistry{}, nil)}
	door, err = hubfront.New(hubfront.Config{},
		&hubfront.Backend{Name: frontServerName, Lease: (&staticLease{}).lease, Serve: local},
		&hubfront.Backend{Name: frontMachine, Lease: (&staticLease{}).lease, Serve: local})
	if err != nil {
		t.Fatal(err)
	}
	f.door = door
	s.front.Store(f)
	handler := s.frontWrap(local)
	for path, want := range map[string]int{
		"/hub/v1/lease":          http.StatusNotFound,
		"/uplink/v1/hub/changes": http.StatusNotFound,
		"/front/v1/other":        http.StatusNotFound,
		frontAPIPath:             http.StatusOK,
		"/api/v1/status":         http.StatusServiceUnavailable, // no primary yet
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != want {
			t.Errorf("%s = %d, want %d", path, w.Code, want)
		}
	}
}

type staticLease struct{}

func (*staticLease) lease(context.Context, hubha.LeaseRequest) (hubha.LeaseResponse, error) {
	return hubha.LeaseResponse{}, nil
}

// A server restarted while it fronts a machine picks the pair up again with
// one lease controller: after the pair stops, nothing fences it later.
func TestFrontDoorSurvivesAServerRestartAndStopsCleanly(t *testing.T) {
	if os.Getenv("AGENTMUX_TEST_DATABASE_URL") == "" {
		t.Skip("AGENTMUX_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pair := newFrontPair(t, ctx)
	if code := pair.server.call(t, http.MethodPost, frontAPIPath+"/primary", "", map[string]string{"device_id": pair.machineID}, nil); code != http.StatusAccepted {
		t.Fatalf("make the machine primary = %d", code)
	}
	waitUntil(t, "the machine to become the primary", func() bool {
		return pair.server.front.Load() != nil && pair.server.front.Load().door.Forwarding() == frontMachine
	})
	pair.restartServer(t, ctx)
	waitUntil(t, "the restarted server to forward to the machine", func() bool {
		f := pair.server.front.Load()
		return f != nil && f.door.Forwarding() == frontMachine
	})
	if code := pair.server.call(t, http.MethodDelete, frontAPIPath, "", nil, nil); code != http.StatusOK {
		t.Fatalf("stop = %d", code)
	}
	// Longer than a lease: a controller left running would fence the server.
	time.Sleep(3 * frontDoorTimingForTest.LeaseTTL)
	if role := hubRole(t, pair.server.st); role != store.HubRoleNone {
		t.Fatalf("server role after stop = %s", role)
	}
	if _, err := pair.server.st.CreateDevicePairingCode(ctx, "after stop"); err != nil {
		t.Fatal(err)
	}
	// The machine dropped its copy and is a plain node again.
	waitUntil(t, "the machine to leave and drop its copy", func() bool {
		devices, _ := pair.machine.st.ListDevices(ctx)
		return pair.machine.frontMember.Load() == nil && len(devices) == 0
	})
}
