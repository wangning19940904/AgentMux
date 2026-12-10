package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

type cachedClient struct {
	host   Host
	client remoteClient
}

// Manager owns persisted profiles and reusable SSH connections.
type Manager struct {
	store        *Store
	log          *slog.Logger
	timeout      time.Duration
	install      func(context.Context, remoteClient, Host) error
	update       func(context.Context, remoteClient, Host) (remoteUpdateArtifact, error)
	mu           sync.Mutex
	clients      map[string]*cachedClient
	links        LinkBackend
	connLocks    sync.Map
	attemptGates sync.Map
	updateMu     sync.Mutex

	// Machines with more than one path (machines.go).
	relays     RelayBackend
	localUID   string
	localDial  func(ctx context.Context) (net.Conn, error)
	paths      *pathChooser
	machinesMu sync.Mutex
	machines   *machineIndex
}

type TestResult struct {
	OK                 bool           `json:"ok"`
	Name               string         `json:"name"`
	LatencyMS          int64          `json:"latency_ms"`
	HostKeyFingerprint string         `json:"host_key_fingerprint"`
	Status             map[string]any `json:"status,omitempty"`
	Installed          bool           `json:"installed,omitempty"`
}

type ImportResult struct {
	Host HostView `json:"host"`
	TestResult
}

// SSHConfigSyncResult summarizes a refresh of persisted machines from the
// current user's OpenSSH config. Unmatched and ambiguous machines are left
// untouched so refreshing never guesses between aliases that share a target.
type SSHConfigSyncResult struct {
	Hosts     []HostView `json:"hosts"`
	Updated   int        `json:"updated"`
	Unchanged int        `json:"unchanged"`
	Unmatched int        `json:"unmatched"`
	Ambiguous int        `json:"ambiguous"`
}

type UpdateResult struct {
	OK                 bool           `json:"ok"`
	Name               string         `json:"name"`
	LatencyMS          int64          `json:"latency_ms"`
	HostKeyFingerprint string         `json:"host_key_fingerprint"`
	PreviousVersion    string         `json:"previous_version,omitempty"`
	Version            string         `json:"version,omitempty"`
	Platform           string         `json:"platform"`
	Arch               string         `json:"arch"`
	SHA256             string         `json:"sha256"`
	DataPath           string         `json:"data_path"`
	DatabaseURL        string         `json:"database_url,omitempty"`
	BackupPath         string         `json:"backup_path,omitempty"`
	Status             map[string]any `json:"status,omitempty"`
}

type UnknownHostKeyError struct {
	Fingerprint string
}

func (e *UnknownHostKeyError) Error() string {
	return "SSH host key is not trusted; confirm fingerprint " + e.Fingerprint
}

// UnreachableError says this computer could not open a connection to the
// host's SSH address at all, with no ProxyJump or ProxyCommand in between:
// the dial timed out or found no route. The network here does not reach the
// address, so no key or setting on the host can help; a jump host can.
type UnreachableError struct {
	Address string
	Err     error
}

func (e *UnreachableError) Error() string {
	return fmt.Sprintf("connect SSH %s: %v", e.Address, e.Err)
}

func (e *UnreachableError) Unwrap() error { return e.Err }

// isUnreachable tells a dial that never reached the host (a timeout, no
// route) from one the host answered, such as a refused connection.
func isUnreachable(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH)
}

func NewManager(hostsFile string, timeout time.Duration, log *slog.Logger) (*Manager, error) {
	store, err := NewStore(hostsFile)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &Manager{
		store: store, log: log, timeout: timeout, install: installRemoteAgentMux,
		update:  updateRemoteAgentMux,
		clients: map[string]*cachedClient{},
		paths:   newPathChooser(time.Now, defaultPathHold),
	}, nil
}

// List returns the machines: the SSH hosts followed by the devices paired
// with this hub, each computer once. A computer known more than one way is
// listed as its first entry, with every path to it (machines.go).
func (m *Manager) List() []HostView {
	ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
	defer cancel()
	index := m.buildMachines(ctx)
	out := make([]HostView, 0, len(index.groups))
	for _, group := range index.groups {
		out = append(out, m.machineView(ctx, group))
	}
	return out
}

// SyncSSHConfig refreshes configured machines from freshly discovered SSH
// aliases. A machine is identified by its resolved host, port and user; when
// several aliases resolve to that endpoint, the existing alias/name or a
// unique identity-file match is required before any fields are changed.
func (m *Manager) SyncSSHConfig(candidates []DiscoveredHost) (SSHConfigSyncResult, error) {
	result := SSHConfigSyncResult{}
	for _, host := range m.store.List() {
		candidate, match := sshConfigCandidate(host, candidates)
		switch match {
		case sshConfigUnmatched:
			result.Unmatched++
			continue
		case sshConfigAmbiguous:
			result.Ambiguous++
			continue
		}

		updated := host
		updated.Name = candidate.Name
		updated.Host = candidate.Host
		updated.Port = candidate.Port
		updated.User = candidate.User
		updated.KeyPath = candidate.KeyPath
		updated.SSHAlias = candidate.SSHAlias
		if sameSSHConfigFields(host, updated) {
			result.Unchanged++
			continue
		}
		if _, err := m.store.Upsert(updated, false); err != nil {
			return SSHConfigSyncResult{}, err
		}
		m.invalidate(host.ID)
		result.Updated++
	}
	result.Hosts = m.List()
	return result, nil
}

// Get returns an entry by its id, or the entry a machine UID is listed as.
// A request built from it may travel any path of its machine, so an entry
// without an API token borrows the token of its machine's SSH host.
func (m *Manager) Get(id string) (Host, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
	defer cancel()
	id = m.resolveID(ctx, id)
	host, ok := m.store.Get(id)
	if !ok {
		device, linked := m.linked(ctx, id)
		if !linked {
			return Host{}, false
		}
		host, ok = device.host(), true
	}
	if host.APIToken == "" {
		if group, merged := m.multiPath(ctx, id); merged {
			host.APIToken = group.sshToken()
		}
	}
	return host, true
}

func (m *Manager) Upsert(host Host, clearAPIToken bool) (HostView, error) {
	if _, stored := m.store.Get(host.ID); !stored && host.ID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
		defer cancel()
		if _, linked := m.linked(ctx, host.ID); linked {
			return HostView{}, ErrLinkedDevice
		}
	}
	saved, err := m.store.Upsert(host, clearAPIToken)
	if err != nil {
		return HostView{}, err
	}
	m.invalidate(saved.ID)
	m.invalidateMachines()
	return saved.View(), nil
}

// Delete forgets an SSH host, or unpairs a linked device.
func (m *Manager) Delete(id string) error {
	if _, ok := m.store.Get(id); !ok {
		ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
		defer cancel()
		if device, ok := m.linked(ctx, id); ok {
			m.invalidateMachines()
			return m.linkBackend().Remove(ctx, device.ID)
		}
	}
	m.invalidate(id)
	m.invalidateMachines()
	return m.store.Delete(id)
}

// Import verifies a discovered SSH target before persisting it. A successful
// import always leaves the host ready for the Console: SSH works, the host key
// is pinned, and the remote AgentMux status endpoint is reachable. When SSH is
// healthy but the loopback service is absent, the matching bundled CLI is
// installed and started automatically. An API authentication failure triggers
// credential discovery over the verified SSH connection before saving.
// With an existing ID, Import verifies a replacement SSH route against the
// saved host key and only connects to an already-running AgentMux service.
func (m *Manager) Import(ctx context.Context, candidate Host, trustOnFirstUse bool) (ImportResult, error) {
	candidate.ID = strings.TrimSpace(candidate.ID)
	rebind := candidate.ID != ""
	if candidate.ID == "" {
		candidate.ID = "pending-import"
	}
	host, err := normalizeHost(candidate)
	if err != nil {
		return ImportResult{}, err
	}
	var existing Host
	var found bool
	if rebind {
		existing, found = m.store.Get(host.ID)
		if !found {
			return ImportResult{}, os.ErrNotExist
		}
		if existing.HostKeyFingerprint == "" || host.SSHAlias == "" {
			return ImportResult{}, errors.New("changing the SSH route requires a verified machine and an SSH Config alias")
		}
	} else {
		existing, found = m.find(host)
	}
	if found {
		host.ID = existing.ID
		if strings.TrimSpace(candidate.RemoteAddr) == "" {
			host.RemoteAddr = existing.RemoteAddr
		}
		if host.APIToken == "" {
			host.APIToken = existing.APIToken
		}
		host.HostKeyFingerprint = existing.HostKeyFingerprint
	}
	started := time.Now()
	host, client, status, installed, err := m.verifyHost(ctx, host, trustOnFirstUse, !rebind, func(fingerprint string) (Host, error) {
		host.HostKeyFingerprint = fingerprint
		return host, nil
	})
	if err != nil {
		return ImportResult{}, err
	}
	if !found {
		host.ID = ""
	}
	var saved Host
	if rebind {
		saved, err = m.store.replaceVerifiedRoute(existing, host)
	} else {
		saved, err = m.store.Upsert(host, false)
	}
	if err != nil {
		_ = client.Close()
		return ImportResult{}, err
	}
	m.cache(saved, client)
	m.learnMachineUID(saved.ID, status)
	if updated, ok := m.store.Get(saved.ID); ok {
		saved = updated
	}
	result := TestResult{
		OK: true, Name: saved.Name, LatencyMS: time.Since(started).Milliseconds(),
		HostKeyFingerprint: saved.HostKeyFingerprint, Status: status, Installed: installed,
	}
	return ImportResult{Host: saved.View(), TestResult: result}, nil
}

func (m *Manager) Test(ctx context.Context, id string, trustOnFirstUse bool) (TestResult, error) {
	host, ok := m.store.Get(id)
	if !ok {
		// Testing a linked device is asking whether it answers now.
		if device, linked := m.linked(ctx, id); linked {
			return m.linkedStatus(ctx, device)
		}
		return TestResult{}, os.ErrNotExist
	}
	started := time.Now()
	previousToken := host.APIToken
	host, client, status, installed, err := m.verifyHost(ctx, host, trustOnFirstUse, true, func(fingerprint string) (Host, error) {
		return m.store.SetHostKeyFingerprint(id, fingerprint)
	})
	if err != nil {
		return TestResult{}, err
	}
	if host.APIToken != previousToken {
		if _, err := m.store.Upsert(host, false); err != nil {
			_ = client.Close()
			return TestResult{}, err
		}
	}
	m.cache(host, client)
	m.learnMachineUID(id, status)
	return TestResult{
		OK: true, Name: host.Name, LatencyMS: time.Since(started).Milliseconds(),
		HostKeyFingerprint: host.HostKeyFingerprint, Status: status, Installed: installed,
	}, nil
}

// verifyHost dials the host, enforces host-key trust (pin persists a newly
// trusted fingerprint) and ensures the remote AgentMux service is reachable,
// installing it when absent. On success ownership of the returned client
// passes to the caller, who must cache or close it.
func (m *Manager) verifyHost(ctx context.Context, host Host, trustOnFirstUse, installIfMissing bool, pin func(fingerprint string) (Host, error)) (Host, remoteClient, map[string]any, bool, error) {
	client, fingerprint, err := m.dial(ctx, host, trustOnFirstUse)
	if err != nil {
		return host, nil, nil, false, err
	}
	verified := false
	defer func() {
		if !verified {
			_ = client.Close()
		}
	}()
	if host.HostKeyFingerprint == "" {
		if !trustOnFirstUse {
			return host, nil, nil, false, &UnknownHostKeyError{Fingerprint: fingerprint}
		}
		host, err = pin(fingerprint)
		if err != nil {
			return host, nil, nil, false, err
		}
	}
	host, status, installed, err := m.readyService(ctx, client, host, installIfMissing)
	if err != nil {
		return host, nil, nil, false, err
	}
	verified = true
	return host, client, status, installed, nil
}

// readyService reads the remote AgentMux status over a verified client,
// installing AgentMux first when asked and it does not answer. A daemon that
// wants an API token has it read from its config over SSH.
func (m *Manager) readyService(ctx context.Context, client remoteClient, host Host, installIfMissing bool) (Host, map[string]any, bool, error) {
	var status map[string]any
	var installed bool
	var err error
	if installIfMissing {
		status, installed, err = m.ensureService(ctx, client, host)
	} else {
		probeCtx, cancel := context.WithTimeout(ctx, m.timeout)
		defer cancel()
		status, err = requestStatus(probeCtx, client, host)
	}
	var response *remoteHTTPError
	if errors.As(err, &response) && response.status == http.StatusUnauthorized {
		authCtx, cancel := context.WithTimeout(ctx, m.timeout)
		defer cancel()
		host, status, err = recoverRemoteAPIToken(authCtx, client, host)
	}
	return host, status, installed, err
}

// Status reads the remote health endpoint without installing, updating, or
// restarting anything. The Console uses it to show live versions in the host
// list as soon as the page opens.
func (m *Manager) Status(ctx context.Context, id string) (TestResult, error) {
	// A machine reached several ways is checked along each of them.
	if group, ok := m.multiPath(ctx, id); ok {
		return m.machineStatus(ctx, group)
	}
	id = m.resolveID(ctx, id)
	host, ok := m.store.Get(id)
	if !ok {
		if device, linked := m.linked(ctx, id); linked {
			return m.linkedStatus(ctx, device)
		}
		return TestResult{}, os.ErrNotExist
	}
	started := time.Now()
	// An initial probe may need a native handshake, OpenSSH authentication,
	// and a separate tunnel. Give it the configured timeout within the caller's
	// deadline, then share any remaining time between retries.
	status, err := retrySSHWithInitialBudget(ctx, m.timeout, m.timeout, func(attemptCtx context.Context) (map[string]any, error) {
		var usedMu sync.Mutex
		var used remoteClient
		transport := &http.Transport{Proxy: nil, DisableKeepAlives: true,
			DialContext: func(_ context.Context, network, _ string) (net.Conn, error) {
				// Health shares client initialization and OpenSSH's tunnel
				// startup slot without waiting behind every queued data request.
				conn, client, err := m.openTunnel(attemptCtx, host, network)
				usedMu.Lock()
				used = client
				usedMu.Unlock()
				return conn, err
			},
		}
		defer transport.CloseIdleConnections()
		result, err := requestStatusVia(attemptCtx, transport, host)
		usedMu.Lock()
		client := used
		usedMu.Unlock()
		var unavailable *ServiceUnavailableError
		if errors.As(err, &unavailable) && retryableSSHError(err) && client != nil && shouldInvalidateAfterTunnelFailure(client) {
			m.invalidateClient(id, client)
		}
		return result, err
	})
	if err != nil {
		return TestResult{}, err
	}
	m.learnMachineUID(id, status)
	return TestResult{OK: true, Name: host.Name, LatencyMS: time.Since(started).Milliseconds(), HostKeyFingerprint: host.HostKeyFingerprint, Status: status}, nil
}

// Update replaces the remote CLI with the binary bundled in the local Console,
// migrates a legacy SQLite store into PostgreSQL, and takes a backup. Only one
// update is allowed at a time so repeated button clicks cannot race service
// stop/start operations.
func (m *Manager) Update(ctx context.Context, id string) (UpdateResult, error) {
	m.updateMu.Lock()
	defer m.updateMu.Unlock()

	host, ok := m.store.Get(id)
	if !ok {
		if _, linked := m.linked(ctx, id); linked {
			return UpdateResult{}, ErrLinkedDevice
		}
		return UpdateResult{}, os.ErrNotExist
	}
	if m.update == nil {
		return UpdateResult{}, errors.New("remote AgentMux updates are unavailable")
	}
	started := time.Now()
	client, err := m.client(ctx, host)
	if err != nil {
		return UpdateResult{}, err
	}
	previousStatus, _ := requestStatus(ctx, client, host)
	artifact, err := m.update(ctx, client, host)
	if err != nil {
		return UpdateResult{}, fmt.Errorf("update remote AgentMux: %w", err)
	}

	status, err := waitForStatus(ctx, client, host, 20*time.Second, "verify updated remote AgentMux")
	if err != nil {
		return UpdateResult{}, err
	}
	version := artifact.Version
	if version == "" {
		version = statusVersion(status)
	}
	return UpdateResult{
		OK: true, Name: host.Name, LatencyMS: time.Since(started).Milliseconds(),
		HostKeyFingerprint: host.HostKeyFingerprint,
		PreviousVersion:    statusVersion(previousStatus), Version: version,
		Platform: artifact.Platform, Arch: artifact.Arch, SHA256: artifact.SHA256,
		DataPath: artifact.DataPath, DatabaseURL: artifact.DatabaseURL,
		BackupPath: artifact.BackupPath, Status: status,
	}, nil
}

func statusVersion(status map[string]any) string {
	if status == nil {
		return ""
	}
	version, _ := status["version"].(string)
	return strings.TrimSpace(version)
}

func (m *Manager) ensureService(ctx context.Context, client remoteClient, host Host) (map[string]any, bool, error) {
	status, err := requestStatus(ctx, client, host)
	if err == nil {
		return status, false, nil
	}
	var unavailable *ServiceUnavailableError
	if !errors.As(err, &unavailable) {
		return nil, false, err
	}
	if m.install == nil {
		return nil, false, err
	}
	if m.log != nil {
		m.log.Info("remote AgentMux is not running; installing it", "remote", host.Name)
	}
	if installErr := m.install(ctx, client, host); installErr != nil {
		return nil, false, fmt.Errorf("install remote AgentMux: %w", installErr)
	}
	status, err = waitForStatus(ctx, client, host, 12*time.Second, "start remote AgentMux")
	if err != nil {
		return nil, true, err
	}
	return status, true, nil
}

// ServiceUnavailableError means the SSH connection succeeded but nothing
// accepted the configured AgentMux loopback connection. HTTP errors are not
// classified this way because they usually indicate an already-running
// service with an authentication or configuration problem.
type ServiceUnavailableError struct{ Err error }

func (e *ServiceUnavailableError) Error() string { return "reach remote AgentMux: " + e.Err.Error() }
func (e *ServiceUnavailableError) Unwrap() error { return e.Err }

func requestStatus(ctx context.Context, client remoteClient, host Host) (map[string]any, error) {
	transport := statusTransport(client, host)
	defer transport.CloseIdleConnections()
	return requestStatusVia(ctx, transport, host)
}

// statusTransport tunnels HTTP through the SSH client with keep-alives on so
// polling loops reuse one tunneled connection instead of re-dialing per probe.
func statusTransport(client remoteClient, host Host) *http.Transport {
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return client.DialContext(ctx, network, host.RemoteAddr)
		},
		MaxIdleConns:    1,
		IdleConnTimeout: 30 * time.Second,
	}
}

func requestStatusVia(ctx context.Context, transport *http.Transport, host Host) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host.RemoteAddr+"/api/v1/status", nil)
	if err != nil {
		return nil, err
	}
	if host.APIToken != "" {
		req.Header.Set("Authorization", "Bearer "+host.APIToken)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return nil, &ServiceUnavailableError{Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, &remoteHTTPError{status: resp.StatusCode, body: strings.TrimSpace(string(body))}
	}
	var status map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&status); err != nil {
		return nil, fmt.Errorf("decode remote status: %w", err)
	}
	return status, nil
}

// waitForStatus polls the remote status endpoint until it answers or the
// timeout elapses, reusing one tunneled connection and appending the remote
// service log to the returned error so startup failures stay diagnosable.
func waitForStatus(ctx context.Context, client remoteClient, host Host, timeout time.Duration, action string) (map[string]any, error) {
	transport := statusTransport(client, host)
	defer transport.CloseIdleConnections()
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		status, err := requestStatusVia(ctx, transport, host)
		if err == nil {
			return status, nil
		}
		var response *remoteHTTPError
		if errors.As(err, &response) && response.status == http.StatusUnauthorized {
			// The daemon is ready and requires a credential. Preserve the typed
			// error so import can discover it instead of polling or reading logs.
			return nil, fmt.Errorf("%s: %w", action, err)
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	if logText, _ := remoteAgentMuxLog(ctx, client); logText != "" {
		return nil, fmt.Errorf("%s: %v; remote log: %s", action, lastErr, logText)
	}
	return nil, fmt.Errorf("%s: %w", action, lastErr)
}

func (m *Manager) find(candidate Host) (Host, bool) {
	for _, host := range m.store.List() {
		if strings.EqualFold(strings.TrimSpace(host.Host), strings.TrimSpace(candidate.Host)) &&
			host.Port == candidate.Port && strings.TrimSpace(host.User) == strings.TrimSpace(candidate.User) {
			return host, true
		}
	}
	return Host{}, false
}

type sshConfigMatch int

const (
	sshConfigMatched sshConfigMatch = iota
	sshConfigUnmatched
	sshConfigAmbiguous
)

func sshConfigCandidate(host Host, candidates []DiscoveredHost) (DiscoveredHost, sshConfigMatch) {
	matches := make([]DiscoveredHost, 0, 1)
	for _, candidate := range candidates {
		if strings.EqualFold(strings.TrimSpace(host.Host), strings.TrimSpace(candidate.Host)) &&
			host.Port == candidate.Port &&
			strings.TrimSpace(host.User) == strings.TrimSpace(candidate.User) {
			matches = append(matches, candidate)
		}
	}
	if len(matches) == 0 {
		return DiscoveredHost{}, sshConfigUnmatched
	}
	if len(matches) == 1 {
		return matches[0], sshConfigMatched
	}

	for _, selector := range []func(DiscoveredHost) bool{
		func(candidate DiscoveredHost) bool {
			return host.SSHAlias != "" && strings.EqualFold(host.SSHAlias, candidate.SSHAlias)
		},
		func(candidate DiscoveredHost) bool {
			return host.Name != "" && strings.EqualFold(host.Name, candidate.Name)
		},
		func(candidate DiscoveredHost) bool {
			return host.KeyPath != "" && cleanSSHPath(host.KeyPath) == cleanSSHPath(candidate.KeyPath)
		},
	} {
		var selected []DiscoveredHost
		for _, candidate := range matches {
			if selector(candidate) {
				selected = append(selected, candidate)
			}
		}
		if len(selected) == 1 {
			return selected[0], sshConfigMatched
		}
	}
	return DiscoveredHost{}, sshConfigAmbiguous
}

func cleanSSHPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	return filepath.Clean(path)
}

func sameSSHConfigFields(left, right Host) bool {
	return left.Name == right.Name && left.Host == right.Host && left.Port == right.Port &&
		left.User == right.User && left.KeyPath == right.KeyPath && left.SSHAlias == right.SSHAlias
}

func (m *Manager) cache(host Host, client remoteClient) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if current := m.clients[host.ID]; current != nil && current.client != client {
		_ = current.client.Close()
	}
	m.clients[host.ID] = &cachedClient{host: host, client: client}
}

// DialContext opens a TCP connection from the SSH host to the configured
// AgentMux loopback address. The caller-supplied address is intentionally
// ignored to keep the proxy scoped to that one service.
//
// id names an entry or a machine UID. A machine reached more than one way is
// dialed through the path the chooser picks (machines.go); the hub's relay
// is not among them, as it carries requests rather than connections.
func (m *Manager) DialContext(ctx context.Context, id, network string) (net.Conn, error) {
	if group, ok := m.multiPath(ctx, id); ok {
		return m.dialMachine(ctx, group, network)
	}
	id = m.resolveID(ctx, id)
	host, ok := m.store.Get(id)
	if !ok {
		if device, linked := m.linked(ctx, id); linked {
			return m.dialLinked(ctx, device)
		}
		return nil, os.ErrNotExist
	}
	conn, err := retrySSH(ctx, m.timeout, func(attemptCtx context.Context) (net.Conn, error) {
		conn, _, err := m.dialOnce(attemptCtx, host, network)
		return conn, err
	})
	if err != nil {
		return nil, fmt.Errorf("open SSH tunnel to %s: %w", host.RemoteAddr, err)
	}
	return conn, nil
}

// A single attempt only opens the tunnel. Retrying this cannot replay HTTP
// writes; Status separately retries its entire read without nesting retries.
func (m *Manager) dialOnce(ctx context.Context, host Host, network string) (conn net.Conn, client remoteClient, err error) {
	value, _ := m.attemptGates.LoadOrStore(host.ID, &sshAttemptGate{contextMutex: newContextMutex()})
	gate := value.(*sshAttemptGate)
	if err = gate.acquire(ctx); err != nil {
		return nil, nil, err
	}
	defer func() { err = sshAttemptError(ctx, err); gate.finish(err) }()
	return m.openTunnel(ctx, host, network)
}

func (m *Manager) openTunnel(ctx context.Context, host Host, network string) (net.Conn, remoteClient, error) {
	client, err := m.client(ctx, host)
	if err != nil {
		return nil, nil, err
	}
	conn, err := client.DialContext(ctx, network, host.RemoteAddr)
	if err == nil {
		return conn, client, nil
	}
	if _, ok := client.(verifiedHostKeyClient); ok && isSSHChannelOpenProtocolError(err) {
		var fallbackErr error
		conn, fallbackErr = m.dialSystemOpenSSHFallback(ctx, host, network, client)
		if fallbackErr == nil {
			return conn, m.cached(host), nil
		}
		err = &sshFallbackError{native: err, fallback: fallbackErr}
	}
	if shouldInvalidateAfterTunnelFailure(client) {
		m.invalidateClient(host.ID, client)
	}
	return nil, client, err
}

// dialSystemOpenSSHFallback promotes exactly one fallback client per host.
// Fleet views can open several tunnels at once; without this gate every
// request repeats the native handshake and creates a competing OpenSSH client,
// which can both race the temporary known_hosts lifecycle and trip sshd's
// unauthenticated connection limit.
func (m *Manager) dialSystemOpenSSHFallback(ctx context.Context, host Host, network string, failed remoteClient) (net.Conn, error) {
	gate := m.connectionLock(host.ID)
	if err := gate.LockContext(ctx); err != nil {
		return nil, err
	}
	defer gate.Unlock()

	if current := m.cached(host); current != nil && current != failed {
		return current.DialContext(ctx, network, host.RemoteAddr)
	}
	verified, ok := failed.(verifiedHostKeyClient)
	if !ok || verified.VerifiedHostKey() == nil {
		return nil, errors.New("system OpenSSH fallback has no verified host key")
	}
	fallback, err := newOpenSSHRemoteClient(host, verified.VerifiedHostKey(), m.timeout)
	if err != nil {
		return nil, err
	}
	if _, err = fallback.Run(ctx, "true", nil); err != nil {
		_ = fallback.Close()
		return nil, err
	}
	m.cache(host, fallback)
	conn, err := fallback.DialContext(ctx, network, host.RemoteAddr)
	if err != nil {
		m.invalidateCached(host.ID, fallback)
		return nil, err
	}
	return conn, nil
}

func isSSHChannelOpenProtocolError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unexpected packet in response to channel open")
}

// A native client represents one persistent SSH connection, so a failed
// channel can mean that cached connection is stale. openSSHClient is only a
// host-key-pinned subprocess factory: each DialContext starts an independent
// SSH process, and one process failing must not close the configuration out
// from under other in-flight tunnels.
func shouldInvalidateAfterTunnelFailure(client remoteClient) bool {
	_, stateless := client.(*openSSHClient)
	return !stateless
}

func (m *Manager) client(ctx context.Context, host Host) (remoteClient, error) {
	if client := m.cached(host); client != nil {
		return client, nil
	}
	gate := m.connectionLock(host.ID)
	if err := gate.LockContext(ctx); err != nil {
		return nil, err
	}
	defer gate.Unlock()
	if client := m.cached(host); client != nil {
		return client, nil
	}
	if host.HostKeyFingerprint == "" {
		return nil, errors.New("SSH host key is not trusted; test the connection first")
	}
	client, _, err := m.dialSSH(ctx, host, false, false)
	if err != nil {
		return nil, err
	}
	m.cache(host, client)
	return client, nil
}

func (m *Manager) cached(host Host) remoteClient {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cached := m.clients[host.ID]; cached != nil &&
		cached.host.Host == host.Host && cached.host.Port == host.Port &&
		cached.host.User == host.User && cached.host.KeyPath == host.KeyPath &&
		cached.host.SSHAlias == host.SSHAlias &&
		cached.host.HostKeyFingerprint == host.HostKeyFingerprint {
		return cached.client
	}
	return nil
}

func (m *Manager) connectionLock(id string) *contextMutex {
	lock, _ := m.connLocks.LoadOrStore(id, newContextMutex())
	return lock.(*contextMutex)
}

func (m *Manager) dial(ctx context.Context, host Host, trustOnFirstUse bool) (remoteClient, string, error) {
	return m.dialSSH(ctx, host, trustOnFirstUse, true)
}

func (m *Manager) dialSSH(ctx context.Context, host Host, trustOnFirstUse, verifyFallbackLogin bool) (remoteClient, string, error) {
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	proxy, err := sshProxyCommand(ctx, host, m.timeout)
	if err != nil {
		return nil, "", err
	}
	auth, cleanup, authErr := authMethods(host)
	defer cleanup()
	var observedFingerprint string
	var observedKey ssh.PublicKey
	callback := func(_ string, _ net.Addr, key ssh.PublicKey) error {
		observedKey = key
		observedFingerprint = ssh.FingerprintSHA256(key)
		if host.HostKeyFingerprint == "" {
			if trustOnFirstUse {
				return nil
			}
			return &UnknownHostKeyError{Fingerprint: observedFingerprint}
		}
		if observedFingerprint != host.HostKeyFingerprint {
			return fmt.Errorf("SSH host key changed: expected %s, got %s", host.HostKeyFingerprint, observedFingerprint)
		}
		return nil
	}
	address := net.JoinHostPort(host.Host, fmt.Sprintf("%d", host.Port))
	var raw net.Conn
	if proxy != nil {
		raw, err = startSSHProxy(proxy, address)
	} else {
		dialer := net.Dialer{Timeout: m.timeout}
		raw, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		if proxy == nil && isUnreachable(err) {
			return nil, "", &UnreachableError{Address: address, Err: err}
		}
		return nil, "", fmt.Errorf("connect SSH %s: %w", address, err)
	}
	deadline := time.Now().Add(m.timeout)
	if limit, ok := ctx.Deadline(); ok && limit.Before(deadline) {
		deadline = limit
	}
	_ = raw.SetDeadline(deadline)
	stopCancellation := context.AfterFunc(ctx, func() { _ = raw.Close() })
	conn, chans, reqs, err := ssh.NewClientConn(raw, address, &ssh.ClientConfig{
		User: host.User, Auth: auth, HostKeyCallback: callback, Timeout: m.timeout,
	})
	// A connection that opened but never got as far as the host's key: a
	// network proxy (a VPN or TUN client) accepts every connection itself
	// and then has nowhere to send it, so this is the same as a dial that
	// timed out.
	silent := func(cause error) bool {
		return proxy == nil && observedKey == nil && (errors.Is(cause, context.DeadlineExceeded) || isUnreachable(cause))
	}
	if !stopCancellation() || ctx.Err() != nil {
		_ = raw.Close()
		if silent(ctx.Err()) {
			return nil, "", &UnreachableError{Address: address, Err: fmt.Errorf("no SSH answer before the timeout: %w", ctx.Err())}
		}
		return nil, observedFingerprint, ctx.Err()
	}
	_ = raw.SetDeadline(time.Time{})
	if err == nil {
		return &nativeSSHClient{client: ssh.NewClient(conn, chans, reqs), verifiedKey: observedKey}, observedFingerprint, nil
	}
	_ = raw.Close()
	if silent(err) {
		return nil, "", &UnreachableError{Address: address, Err: fmt.Errorf("no SSH answer before the timeout: %w", err)}
	}

	// OpenSSH can provide non-interactive authentication methods that the Go
	// client cannot, notably GSSAPI on enterprise SSH hosts and credentials
	// supplied by platform integrations. Only fall back after the native key
	// exchange has verified (or collected) the exact server host key.
	if observedKey != nil && isSSHAuthenticationError(err) {
		fallback, fallbackErr := newOpenSSHRemoteClient(host, observedKey, m.timeout)
		if fallbackErr == nil {
			// For a saved, pinned host, the requested command or tunnel
			// authenticates itself. A separate "true" would log in twice.
			if !verifyFallbackLogin {
				return fallback, observedFingerprint, nil
			}
			if _, fallbackErr = fallback.Run(ctx, "true", nil); fallbackErr == nil {
				return fallback, observedFingerprint, nil
			}
			_ = fallback.Close()
		}
		if authErr != nil {
			err = authErr
		}
		if fallbackErr != nil {
			return nil, observedFingerprint, fmt.Errorf("SSH authentication %s: %w", address, &sshFallbackError{native: err, fallback: fallbackErr})
		}
	}
	if authErr != nil && isSSHAuthenticationError(err) {
		return nil, observedFingerprint, authErr
	}
	return nil, observedFingerprint, fmt.Errorf("SSH handshake %s: %w", address, err)
}

func isSSHAuthenticationError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "unable to authenticate")
}

func authMethods(host Host) ([]ssh.AuthMethod, func(), error) {
	var methods []ssh.AuthMethod
	var closers []io.Closer
	cleanup := func() {
		for _, closer := range closers {
			_ = closer.Close()
		}
	}
	addKey := func(path string, required bool) error {
		raw, err := os.ReadFile(path)
		if err != nil {
			if !required && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("read SSH key %s: %w", path, err)
		}
		signer, err := ssh.ParsePrivateKey(raw)
		if err != nil {
			return fmt.Errorf("parse SSH key %s (encrypted keys require ssh-agent): %w", path, err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
		return nil
	}
	if host.KeyPath != "" {
		if err := addKey(host.KeyPath, true); err != nil {
			return methods, cleanup, err
		}
	}
	if socket := strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK")); socket != "" {
		conn, err := net.Dial("unix", socket)
		if err == nil {
			closers = append(closers, conn)
			methods = append(methods, ssh.PublicKeysCallback(agent.NewClient(conn).Signers))
		}
	}
	if host.KeyPath == "" {
		if home, err := os.UserHomeDir(); err == nil {
			for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
				_ = addKey(filepath.Join(home, ".ssh", name), false)
			}
		}
	}
	if len(methods) == 0 {
		return methods, cleanup, errors.New("no SSH key available; set key_path, load a key into ssh-agent, or use an SSH Config alias supported by system OpenSSH")
	}
	return methods, cleanup, nil
}

func (m *Manager) invalidate(id string) {
	gate := m.connectionLock(id)
	gate.Lock()
	defer gate.Unlock()
	m.invalidateCached(id, nil)
}

func (m *Manager) invalidateClient(id string, expected remoteClient) {
	// Conditional invalidation is already protected by m.mu. Do not wait
	// behind another handshake after the failed request has been cancelled.
	m.invalidateCached(id, expected)
}

func (m *Manager) invalidateCached(id string, expected remoteClient) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cached := m.clients[id]; cached != nil {
		if expected != nil && cached.client != expected {
			return
		}
		_ = cached.client.Close()
		delete(m.clients, id)
	}
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, cached := range m.clients {
		_ = cached.client.Close()
		delete(m.clients, id)
	}
	if m.log != nil {
		m.log.Debug("remote SSH connections closed")
	}
}
