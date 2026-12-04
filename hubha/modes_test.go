package hubha

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/link"
	"github.com/wangning19940904/AgentMux/store"
)

// A lead hub and a machine that follows it without a relay: the follower
// serves on its own while the lead is out of reach, and follows it again,
// reloading its copy, once it answers.
func TestFollowerTakesOverWhileTheLeadIsAwayAndRejoins(t *testing.T) {
	previous := probeInterval
	probeInterval = 100 * time.Millisecond
	defer func() { probeInterval = previous }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leadStore, followStore := openStore(t), openStore(t)

	leadCtl := &Controller{Store: leadStore, Mode: ModeLead}
	if err := leadCtl.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if replication, _ := leadStore.HubReplication(ctx); replication.Role != store.HubRolePrimary || replication.Epoch != 1 {
		t.Fatalf("lead replication = %+v", replication)
	}
	if leadCtl.Accepting() != nil {
		t.Fatal("the lead refuses devices without a relay")
	}
	if _, status := lease(t, leadCtl, LeaseRequest{Epoch: 2, Active: false}); status != http.StatusConflict {
		t.Fatalf("the lead took a relay's word: %d", status)
	}

	certDir := t.TempDir()
	cert, fingerprint, err := link.LoadOrCreateCertificate(certDir)
	if err != nil {
		t.Fatal(err)
	}
	hub := link.NewHub(leadStore, nil)
	hub.SetGate(leadCtl.Accepting)
	hub.SetUplink(NewFeedHandler(leadStore, func() (Identity, error) { return Identity{}, nil }, NewTracker(), nil))
	mux := http.NewServeMux()
	hub.Register(mux)
	var down atomic.Bool
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "away", http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	server.StartTLS()
	defer server.Close()
	defer hub.Close()

	code, err := leadStore.CreateDevicePairingCode(ctx, "mac")
	if err != nil {
		t.Fatal(err)
	}
	state, err := link.Pair(ctx, link.JoinToken{HubURL: server.URL, Code: code.Code, Fingerprint: fingerprint}, core.DeviceInfo{Name: "mac"})
	if err != nil {
		t.Fatal(err)
	}
	if err := leadStore.SetDeviceHubRole(ctx, state.DeviceID, "standby"); err != nil {
		t.Fatal(err)
	}
	client := &link.Client{State: state, Info: core.DeviceInfo{Name: "mac"}, Handler: http.NotFoundHandler()}
	go func() { _ = client.Run(ctx) }()

	var handovers atomic.Int32
	follower := &Follower{Sink: followStore, Uplink: client.Uplink, BeforeSnapshot: func(context.Context) error {
		handovers.Add(1)
		return nil
	}}
	followCtl := &Controller{
		Store: followStore, Mode: ModeFollow, Follower: follower, IsolateAfter: time.Second,
		Probe: func(ctx context.Context) error {
			_, err := ProbePrimary(ctx, client.Uplink())
			return err
		},
	}
	if err := followCtl.Start(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the first snapshot", func() bool {
		device, _ := followStore.GetDevice(ctx, state.DeviceID)
		return device != nil
	})
	if followCtl.Accepting() == nil {
		t.Fatal("a following hub accepts devices")
	}
	if _, err := followStore.CreateDevicePairingCode(ctx, "while following"); err == nil {
		t.Fatal("a following hub wrote hub data")
	}

	// The lead goes away: the follower takes over after IsolateAfter.
	down.Store(true)
	hub.Close()
	eventually(t, "the follower to take over", func() bool {
		status, _ := followCtl.Status(ctx)
		return status.Role == store.HubRolePrimary && status.Isolated
	})
	if followCtl.Accepting() != nil {
		t.Fatal("a hub serving on its own refuses devices")
	}
	if _, err := followStore.CreateDevicePairingCode(ctx, "written alone"); err != nil {
		t.Fatalf("a hub serving on its own cannot write hub data: %v", err)
	}
	if err := leadStore.RenameDevice(ctx, state.DeviceID, "renamed on the lead"); err != nil {
		t.Fatal(err)
	}

	// The lead answers again: the follower follows it and reloads.
	before := handovers.Load()
	down.Store(false)
	eventually(t, "the follower to follow again", func() bool {
		device, _ := followStore.GetDevice(ctx, state.DeviceID)
		status, _ := followCtl.Status(ctx)
		return status.Role == store.HubRoleStandby && !status.Isolated && device != nil && device.Name == "renamed on the lead"
	})
	if handovers.Load() <= before {
		t.Fatal("the follower reloaded without handing over what it kept first")
	}
	leadRows, _ := leadStore.HubLocalRows(ctx)
	followRows, _ := followStore.HubLocalRows(ctx)
	if leadRows["device_pairing_codes"] != followRows["device_pairing_codes"] {
		t.Fatalf("pairing codes: lead %d, follower %d; what the follower wrote alone should be gone", leadRows["device_pairing_codes"], followRows["device_pairing_codes"])
	}
}
