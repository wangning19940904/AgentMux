package server

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/config"
	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/hubha"
	remotepkg "github.com/wangning19940904/AgentMux/remote"
	"github.com/wangning19940904/AgentMux/store"
)

// openTestPostgres gives a test its own schema in AGENTMUX_TEST_DATABASE_URL.
func openTestPostgres(t *testing.T) *store.Store {
	t.Helper()
	dsn := os.Getenv("AGENTMUX_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("AGENTMUX_TEST_DATABASE_URL is not set")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("amux_backup_%d", time.Now().UnixNano())
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(dsn)
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	st, err := store.OpenPostgres(context.Background(), store.DatabaseConfig{URL: parsed.String()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = st.Close()
		_, _ = admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		_ = admin.Close()
	})
	return st
}

// newBackupTestServer runs a PostgreSQL-backed server as a daemon does.
func newBackupTestServer(t *testing.T, ctx context.Context) liveServer {
	t.Helper()
	return restartBackupTestServer(t, ctx, openTestPostgres(t), filepath.Join(t.TempDir(), "remote-hosts.json"), t.TempDir(), nil)
}

// restartBackupTestServer starts a server on an existing database and state,
// as AgentMux starting again does. dial, when set, is in place before it
// starts, as the SSH route is.
func restartBackupTestServer(t *testing.T, ctx context.Context, st *store.Store, hostsFile, stateDir string,
	dial func(ctx context.Context, id string) (net.Conn, error)) liveServer {
	t.Helper()
	cfg := config.Default()
	cfg.Remote.HostsFile = hostsFile
	cfg.Hub.StateDir = stateDir
	s := New(Dependencies{Config: cfg, Store: st, Log: slog.New(slog.NewTextHandler(backupTestLog(), nil))})
	s.version = "9.9.9-test"
	s.sshDialForTest = dial
	listener := httptest.NewServer(s.withAuth(s.mux))
	t.Cleanup(listener.Close)
	t.Cleanup(s.node.stop)
	t.Cleanup(s.uninstallHA)
	if s.linkHub != nil {
		t.Cleanup(s.linkHub.Close)
	}
	s.cfg.Server.Addr = strings.TrimPrefix(listener.URL, "http://")
	s.node.run(ctx)
	if err := s.startHubStandby(ctx); err != nil {
		t.Fatal(err)
	}
	return liveServer{Server: s, url: listener.URL}
}

// A laptop makes a server it reaches over SSH its backup hub: it pairs over
// that route, the server leads, and the laptop keeps a copy, its accounts
// handed over; stopping undoes it on both machines.
func TestBackupHubOnAServerReachedOverSSH(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := newBackupTestServer(t, ctx)
	laptop := newBackupTestServer(t, ctx)

	if _, err := laptop.st.CreateAccount(ctx, store.NewAccount{Login: "wang", Role: "admin", Password: "correct horse battery"}); err != nil {
		t.Fatal(err)
	}
	host, err := laptop.remote.Upsert(remotepkg.Host{
		Name: "my-server", Host: "server.example.test", Port: 22, User: "ops",
		RemoteAddr: server.cfg.Server.Addr, HostKeyFingerprint: "test-pin",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	// The SSH route ends at the server's own API, as `ssh -W` does.
	laptop.sshDialForTest = func(ctx context.Context, id string) (net.Conn, error) {
		if id != host.ID {
			return nil, fmt.Errorf("dialed %q, want %q", id, host.ID)
		}
		var dialer net.Dialer
		return dialer.DialContext(ctx, "tcp", server.cfg.Server.Addr)
	}

	var before hubBackupView
	if code := laptop.call(t, http.MethodGet, "/api/v1/hub/backup", "", nil, &before); code != http.StatusOK || !before.Available || before.Mode != "" {
		t.Fatalf("before = %d %+v", code, before)
	}
	var started hubBackupView
	if code := laptop.call(t, http.MethodPost, "/api/v1/hub/backup", "", map[string]string{"host_id": host.ID}, &started); code != http.StatusOK {
		t.Fatalf("start = %d", code)
	}
	if started.Mode != hubha.ModeFollow || started.HostName != "my-server" {
		t.Fatalf("started = %+v", started)
	}

	var lead hubBackupView
	if code := server.call(t, http.MethodGet, "/api/v1/hub/backup", "", nil, &lead); code != http.StatusOK || lead.Mode != hubha.ModeLead || len(lead.Followers) != 1 {
		t.Fatalf("lead = %d %+v", code, lead)
	}
	if lead.Status == nil || lead.Status.Role != store.HubRolePrimary {
		t.Fatalf("the server does not lead: %+v", lead.Status)
	}
	follower := lead.Followers[0].DeviceID

	// The laptop's account reaches the server; the server's hub data
	// reaches the laptop.
	eventually(t, "the handover and first copy", func() bool {
		account, _ := server.st.GetAccountByLogin(ctx, "wang")
		device, _ := laptop.st.GetDevice(ctx, follower)
		replication, _ := laptop.st.HubReplication(ctx)
		return account != nil && device != nil && replication.Role == store.HubRoleStandby && replication.AppliedSeq > 0
	})
	if err := server.st.RenameDevice(ctx, follower, "laptop, as the server calls it"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a change to follow", func() bool {
		device, _ := laptop.st.GetDevice(ctx, follower)
		return device != nil && device.Name == "laptop, as the server calls it"
	})
	var following hubBackupView
	laptop.call(t, http.MethodGet, "/api/v1/hub/backup", "", nil, &following)
	if following.Linked == nil || !*following.Linked || following.Status == nil || following.Status.Isolated {
		t.Fatalf("following = %+v", following)
	}
	// AgentMux on the laptop starts again: it follows again, over SSH.
	laptop.node.stop()
	laptop.uninstallHA()
	laptop = restartBackupTestServer(t, ctx, laptop.st, laptop.cfg.Remote.HostsFile, laptop.cfg.Hub.StateDir, laptop.sshDialForTest)
	if err := server.st.RenameDevice(ctx, follower, "renamed while the laptop restarted"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "following after a restart", func() bool {
		var view hubBackupView
		laptop.call(t, http.MethodGet, "/api/v1/hub/backup", "", nil, &view)
		device, _ := laptop.st.GetDevice(ctx, follower)
		return view.Mode == hubha.ModeFollow && view.Linked != nil && *view.Linked &&
			device != nil && device.Name == "renamed while the laptop restarted"
	})

	// A machine that follows refuses to start again, and cannot lead.
	if code := laptop.call(t, http.MethodPost, "/api/v1/hub/backup", "", map[string]string{"host_id": host.ID}, nil); code != http.StatusConflict {
		t.Fatalf("second start = %d", code)
	}
	if code := laptop.call(t, http.MethodPost, "/api/v1/hub/backup/invite", "", map[string]string{"name": "x"}, nil); code != http.StatusConflict {
		t.Fatalf("a follower handed out an invite: %d", code)
	}

	// Stopping: the server forgets the laptop and stops leading; the laptop
	// is a lone hub again, with its copy.
	if code := laptop.call(t, http.MethodDelete, "/api/v1/hub/backup", "", nil, nil); code != http.StatusOK {
		t.Fatalf("stop = %d", code)
	}
	var after hubBackupView
	server.call(t, http.MethodGet, "/api/v1/hub/backup", "", nil, &after)
	if after.Mode != "" || len(after.Followers) != 0 {
		t.Fatalf("the server still leads: %+v", after)
	}
	if device, _ := server.st.GetDevice(ctx, follower); device != nil {
		t.Fatal("the server kept the laptop's device")
	}
	if replication, _ := server.st.HubReplication(ctx); replication.Role != store.HubRoleNone {
		t.Fatalf("server role = %s", replication.Role)
	}
	if replication, _ := laptop.st.HubReplication(ctx); replication.Role != store.HubRoleNone {
		t.Fatalf("laptop role = %s", replication.Role)
	}
	if account, _ := laptop.st.GetAccountByLogin(ctx, "wang"); account == nil {
		t.Fatal("the laptop lost its account")
	}
	if _, joined := laptop.node.status(); joined {
		t.Fatal("the laptop still belongs to the server")
	}
}

// A laptop with machines paired to it would strand them; it is refused before
// anything happens on the server.
func TestBackupHubRefusedWhileMachinesArePairedHere(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	laptop := newBackupTestServer(t, ctx)
	code, err := laptop.st.CreateDevicePairingCode(ctx, "build box")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := laptop.st.RedeemDevicePairingCode(ctx, code.Code, core.DeviceInfo{Name: "build box"}); err != nil {
		t.Fatal(err)
	}
	host, err := laptop.remote.Upsert(remotepkg.Host{Name: "my-server", Host: "server.example.test", Port: 22, User: "ops", RemoteAddr: "127.0.0.1:1", HostKeyFingerprint: "test-pin"}, false)
	if err != nil {
		t.Fatal(err)
	}
	laptop.sshDialForTest = func(context.Context, string) (net.Conn, error) {
		t.Fatal("the server was contacted")
		return nil, nil
	}
	if status := laptop.call(t, http.MethodPost, "/api/v1/hub/backup", "", map[string]string{"host_id": host.ID}, nil); status != http.StatusConflict {
		t.Fatalf("start = %d", status)
	}
}

func backupTestLog() io.Writer {
	if os.Getenv("AGENTMUX_TEST_LOG") != "" {
		return os.Stderr
	}
	return io.Discard
}
