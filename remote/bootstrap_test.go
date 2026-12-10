package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	linkpkg "github.com/wangning19940904/AgentMux/link"
)

// bootstrapFixture is a machine reached over SSH with AgentMux on its
// loopback, and a hub the machine may or may not reach.
type bootstrapFixture struct {
	host        Host
	fingerprint string
	hubURL      string

	mu       sync.Mutex
	joined   string // hub URL the machine belongs to
	joinBody map[string]any
	joins    int
}

func newBootstrapFixture(t *testing.T) *bootstrapFixture {
	t.Helper()
	_, clientPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clientSigner, err := ssh.NewSignerFromKey(clientPrivate)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(clientPrivate, "")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	sshHost, sshPort, hostKey := startSSHForwarderWithHostKey(t, clientSigner.PublicKey())

	// The hub only has to accept a connection.
	hub := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(hub.Close)

	fixture := &bootstrapFixture{fingerprint: ssh.FingerprintSHA256(hostKey), hubURL: hub.URL}
	api := httptest.NewServer(http.HandlerFunc(fixture.serveAgentMux))
	t.Cleanup(api.Close)
	fixture.host = Host{
		Name: "intranet-box", Host: sshHost, Port: sshPort, User: "tester",
		KeyPath: keyPath, RemoteAddr: api.Listener.Addr().String(),
	}
	return fixture
}

func (f *bootstrapFixture) serveAgentMux(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/status":
		_, _ = io.WriteString(w, `{"ok":true,"version":"9.9.9"}`)
	case "GET /api/v1/link":
		_ = json.NewEncoder(w).Encode(map[string]any{"joined": f.joined != "", "hub_url": f.joined})
	case "POST /api/v1/link/join":
		f.joins++
		_ = json.NewDecoder(r.Body).Decode(&f.joinBody)
		f.joined = f.hubURL
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "hub_url": f.hubURL, "device_id": "dev-1", "name": f.joinBody["name"]})
	default:
		http.NotFound(w, r)
	}
}

func (f *bootstrapFixture) token(hubURL string) string {
	return linkpkg.JoinToken{HubURL: hubURL, Code: "ABCD-1234"}.String()
}

func (f *bootstrapFixture) manager(install func(context.Context, remoteClient, Host) error) *Manager {
	return &Manager{timeout: 3 * time.Second, install: install}
}

func noInstall(t *testing.T) func(context.Context, remoteClient, Host) error {
	return func(context.Context, remoteClient, Host) error {
		t.Error("AgentMux was installed")
		return errors.New("unexpected install")
	}
}

func TestBootstrapAsksToConfirmTheHostKeyFirst(t *testing.T) {
	fixture := newBootstrapFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := fixture.manager(noInstall(t)).bootstrap(ctx, BootstrapRequest{
		Host: fixture.host, JoinToken: fixture.token(fixture.hubURL),
	})
	var unknown *UnknownHostKeyError
	if !errors.As(err, &unknown) || unknown.Fingerprint != fixture.fingerprint {
		t.Fatalf("error = %v, want the host key to confirm", err)
	}
	if fixture.joins != 0 {
		t.Fatal("joined before the host key was confirmed")
	}

	_, err = fixture.manager(noInstall(t)).bootstrap(ctx, BootstrapRequest{
		Host: fixture.host, HostKeyFingerprint: "SHA256:someone-else", JoinToken: fixture.token(fixture.hubURL),
	})
	if err == nil || !strings.Contains(err.Error(), "host key changed") {
		t.Fatalf("error = %v, want a host key mismatch", err)
	}
}

func TestBootstrapJoinsTheMachineToTheHub(t *testing.T) {
	fixture := newBootstrapFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	result, err := fixture.manager(noInstall(t)).bootstrap(ctx, BootstrapRequest{
		Host: fixture.host, HostKeyFingerprint: fixture.fingerprint,
		JoinToken: fixture.token(fixture.hubURL), Name: "intranet-box",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.DeviceID != "dev-1" || result.HubURL != fixture.hubURL || result.Version != "9.9.9" ||
		result.Installed || result.AlreadyJoined || result.HostKeyFingerprint != fixture.fingerprint {
		t.Fatalf("result = %+v", result)
	}
	if fixture.joins != 1 || fixture.joinBody["token"] != fixture.token(fixture.hubURL) || fixture.joinBody["name"] != "intranet-box" {
		t.Fatalf("join = %d %+v", fixture.joins, fixture.joinBody)
	}

	// A machine already on this hub keeps its membership.
	again, err := fixture.manager(noInstall(t)).bootstrap(ctx, BootstrapRequest{
		Host: fixture.host, HostKeyFingerprint: fixture.fingerprint, JoinToken: fixture.token(fixture.hubURL),
	})
	if err != nil || !again.AlreadyJoined || fixture.joins != 1 {
		t.Fatalf("second setup = %+v, %v (joins %d)", again, err, fixture.joins)
	}
}

func TestBootstrapLeavesAMachineOfAnotherHubAlone(t *testing.T) {
	fixture := newBootstrapFixture(t)
	fixture.joined = "https://other-hub.example"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := fixture.manager(noInstall(t)).bootstrap(ctx, BootstrapRequest{
		Host: fixture.host, HostKeyFingerprint: fixture.fingerprint, JoinToken: fixture.token(fixture.hubURL),
	})
	var other *OtherHubError
	if !errors.As(err, &other) || other.HubURL != "https://other-hub.example" || other.Machine != "intranet-box" {
		t.Fatalf("error = %v, want the other hub", err)
	}
	if fixture.joins != 0 {
		t.Fatal("replaced the machine's hub")
	}
}

func TestBootstrapMovesAMachineOfAnotherHubWhenAsked(t *testing.T) {
	fixture := newBootstrapFixture(t)
	fixture.joined = "https://other-hub.example"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	result, err := fixture.manager(noInstall(t)).bootstrap(ctx, BootstrapRequest{
		Host: fixture.host, HostKeyFingerprint: fixture.fingerprint, JoinToken: fixture.token(fixture.hubURL),
		Replace: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if fixture.joins != 1 || fixture.joinBody["replace"] != true || result.HubURL != fixture.hubURL || fixture.joined != fixture.hubURL {
		t.Fatalf("join = %d %+v, result %+v", fixture.joins, fixture.joinBody, result)
	}
}

func TestBootstrapSendsNoReplaceForAMachineOfNoHub(t *testing.T) {
	fixture := newBootstrapFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := fixture.manager(noInstall(t)).bootstrap(ctx, BootstrapRequest{
		Host: fixture.host, HostKeyFingerprint: fixture.fingerprint, JoinToken: fixture.token(fixture.hubURL),
		Replace: true,
	}); err != nil {
		t.Fatal(err)
	}
	if fixture.joinBody["replace"] != false {
		t.Fatalf("join body = %+v", fixture.joinBody)
	}
}

func TestBootstrapChecksTheHubIsReachableBeforeInstalling(t *testing.T) {
	fixture := newBootstrapFixture(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := listener.Addr().String()
	_ = listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err = fixture.manager(noInstall(t)).bootstrap(ctx, BootstrapRequest{
		Host: fixture.host, HostKeyFingerprint: fixture.fingerprint, JoinToken: fixture.token("http://" + closed),
	})
	var unreachable *HubUnreachableError
	if !errors.As(err, &unreachable) || unreachable.Address != closed || unreachable.Forwarding {
		t.Fatalf("error = %v, want the hub unreachable", err)
	}
	if !strings.Contains(err.Error(), "intranet-box cannot reach the hub at "+closed) {
		t.Fatalf("message = %q", err)
	}
	if fixture.joins != 0 {
		t.Fatal("joined a hub the machine cannot reach")
	}
}

func TestBootstrapInstallsAgentMuxWhenItIsNotRunning(t *testing.T) {
	fixture := newBootstrapFixture(t)
	// Nothing answers at the machine's AgentMux address until installed.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	fixture.host.RemoteAddr = address
	installs := 0
	install := func(context.Context, remoteClient, Host) error {
		installs++
		started, err := net.Listen("tcp", address)
		if err != nil {
			return err
		}
		t.Cleanup(func() { _ = started.Close() })
		go func() { _ = http.Serve(started, http.HandlerFunc(fixture.serveAgentMux)) }()
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	result, err := fixture.manager(install).bootstrap(ctx, BootstrapRequest{
		Host: fixture.host, HostKeyFingerprint: fixture.fingerprint, JoinToken: fixture.token(fixture.hubURL),
	})
	if err != nil {
		t.Fatal(err)
	}
	if installs != 1 || !result.Installed || result.DeviceID != "dev-1" {
		t.Fatalf("installs = %d, result = %+v", installs, result)
	}
}

func TestBootstrapRejectsWhatIsNotAPairingCode(t *testing.T) {
	_, err := Bootstrap(context.Background(), BootstrapRequest{
		Host: Host{Name: "box", Host: "10.0.0.5", User: "ops"}, JoinToken: "not-a-token",
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "join token") {
		t.Fatalf("error = %v", err)
	}
}

func TestHubDialAddress(t *testing.T) {
	for raw, want := range map[string]string{
		"https://hub.example":        "hub.example:443",
		"http://10.0.0.1":            "10.0.0.1:80",
		"https://hub.example:8766/x": "hub.example:8766",
		"http://[fd00::1]:8766":      "[fd00::1]:8766",
	} {
		got, err := hubDialAddress(raw)
		if err != nil || got != want {
			t.Errorf("hubDialAddress(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	if _, err := hubDialAddress("ftp://hub"); err == nil {
		t.Error("accepted a non-http hub address")
	}
}

func TestForwardingProhibitedNamesTheSSHServerPolicy(t *testing.T) {
	err := (&HubUnreachableError{Machine: "box", Address: "hub:443", Forwarding: forwardingProhibited(
		errors.New("ssh: rejected: administratively prohibited (open failed)"))}).Error()
	if !strings.Contains(err, "AllowTcpForwarding") {
		t.Fatalf("message = %q", err)
	}
}

func TestBootstrapSaysWhenThisComputerCannotReachTheMachine(t *testing.T) {
	// A network proxy that accepts the connection and never answers, as a
	// VPN or TUN client does for an address it has no route to.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	fixture := newBootstrapFixture(t)
	host := fixture.host
	address := listener.Addr().(*net.TCPAddr)
	host.Host, host.Port = address.IP.String(), address.Port
	manager := fixture.manager(noInstall(t))
	manager.timeout = 300 * time.Millisecond
	_, err = manager.bootstrap(context.Background(), BootstrapRequest{
		Host: host, HostKeyFingerprint: fixture.fingerprint, JoinToken: fixture.token(fixture.hubURL), Name: "intranet-box",
	})
	var unreachable *UnreachableError
	if !errors.As(err, &unreachable) || unreachable.Address != listener.Addr().String() {
		t.Fatalf("err = %v, want an UnreachableError for %s", err, listener.Addr())
	}
}

func TestADialThatTimesOutIsUnreachable(t *testing.T) {
	if !isUnreachable(&net.OpError{Op: "dial", Net: "tcp", Err: timeoutError{}}) {
		t.Fatal("a timed-out dial is unreachable")
	}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func TestARefusedConnectionIsNotUnreachable(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	_, err = (&net.Dialer{Timeout: time.Second}).Dial("tcp", address)
	if err == nil || isUnreachable(err) {
		t.Fatalf("err = %v: a refused connection reached the host", err)
	}
}

func TestAnUnreachableMachineIsTriedAgain(t *testing.T) {
	err := &UnreachableError{Address: "192.0.2.1:22", Err: fmt.Errorf("no SSH answer before the timeout: %w", context.DeadlineExceeded)}
	if !retryableSSHError(err) {
		t.Fatal("an unreachable machine may answer on the next attempt")
	}
}
