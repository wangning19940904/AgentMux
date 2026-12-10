package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	linkpkg "github.com/wangning19940904/AgentMux/link"
)

// Setting a machine up from another computer.
//
// Where the hub runs on a server (the desktop app's hosted mode), SSH import
// runs there, with the server's own ~/.ssh/config and keys, so it cannot add
// a machine that only the person's own computer reaches: an intranet or VPN
// host, or one behind a bastion only that computer has keys for. Bootstrap
// runs on that computer instead. It connects once with this computer's SSH
// config, agent and keys, checks that the machine can reach the hub, installs
// or checks AgentMux there the way Import does, and has that AgentMux join the
// hub with a pairing code. From then on the machine dials the hub itself:
// this computer keeps nothing about it and never carries its traffic.

// BootstrapRequest is one machine to set up.
type BootstrapRequest struct {
	// Host is the machine as this computer's SSH config resolves it.
	Host Host
	// HostKeyFingerprint is the SSH host key the person confirmed. Empty
	// asks: Bootstrap then fails with *UnknownHostKeyError.
	HostKeyFingerprint string
	// JoinToken is a pairing code from the hub, as `amux join` takes it.
	// It names the hub address the machine will dial.
	JoinToken string
	// Name is what the hub calls the machine; empty keeps the code's name.
	Name string
	// Replace has a machine that belongs to another hub leave it and join
	// this one. Without it Bootstrap stops with *OtherHubError.
	Replace bool
}

// BootstrapResult says how the setup went.
type BootstrapResult struct {
	Name               string `json:"name"`
	HostKeyFingerprint string `json:"host_key_fingerprint"`
	// Installed says AgentMux was installed or started on the machine.
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	HubURL    string `json:"hub_url"`
	DeviceID  string `json:"device_id,omitempty"`
	// AlreadyJoined says the machine already belonged to this hub, so the
	// pairing code was not used.
	AlreadyJoined bool `json:"already_joined,omitempty"`
}

// OtherHubError means the machine already belongs to another hub. Nothing
// was changed on it; Replace moves it to this hub.
type OtherHubError struct {
	Machine string
	HubURL  string
}

func (e *OtherHubError) Error() string {
	return fmt.Sprintf("%s already belongs to the hub at %s", e.Machine, e.HubURL)
}

// HubUnreachableError means the machine cannot open a connection to the
// hub's address, so it could not stay connected after setup.
type HubUnreachableError struct {
	Machine string
	Address string
	// Forwarding says the machine's SSH server refused to open the test
	// connection, so whether the hub is reachable is unknown.
	Forwarding bool
	Err        error
}

func (e *HubUnreachableError) Error() string {
	if e.Forwarding {
		return fmt.Sprintf("%s's SSH server does not allow TCP forwarding, so AgentMux cannot check that it reaches the hub at %s or talk to AgentMux there; allow it (AllowTcpForwarding yes) or pair the machine by hand", e.Machine, e.Address)
	}
	return fmt.Sprintf("%s cannot reach the hub at %s (%v). After setup the machine connects to the hub by itself, so it needs a route to that address; open it in the machine's firewall or proxy, or pair the machine by hand with a hub address it can reach", e.Machine, e.Address, e.Err)
}

func (e *HubUnreachableError) Unwrap() error { return e.Err }

// bootstrapTimeout bounds each SSH step; installing has its own limits.
const bootstrapTimeout = 15 * time.Second

// hubReachTimeout bounds the machine's test connection to the hub.
const hubReachTimeout = 10 * time.Second

// Bootstrap sets a machine up from this computer: see the top of this file.
func Bootstrap(ctx context.Context, request BootstrapRequest, log *slog.Logger) (BootstrapResult, error) {
	m := &Manager{log: log, timeout: bootstrapTimeout, install: installRemoteAgentMux}
	return m.bootstrap(ctx, request)
}

func (m *Manager) bootstrap(ctx context.Context, request BootstrapRequest) (BootstrapResult, error) {
	join, err := linkpkg.ParseJoinToken(request.JoinToken)
	if err != nil {
		return BootstrapResult{}, err
	}
	hubAddress, err := hubDialAddress(join.HubURL)
	if err != nil {
		return BootstrapResult{}, err
	}
	candidate := request.Host
	candidate.ID = "bootstrap"
	host, err := normalizeHost(candidate)
	if err != nil {
		return BootstrapResult{}, err
	}
	// An empty fingerprint asks the person to confirm the one presented.
	host.HostKeyFingerprint = strings.TrimSpace(request.HostKeyFingerprint)
	client, fingerprint, err := m.dial(ctx, host, false)
	if err != nil {
		return BootstrapResult{}, err
	}
	defer client.Close()
	result := BootstrapResult{Name: host.Name, HostKeyFingerprint: fingerprint, HubURL: join.HubURL}

	// Before anything is installed: a machine that cannot reach the hub
	// would join and then never connect.
	if err := checkHubReachable(ctx, client, host.Name, hubAddress); err != nil {
		return result, err
	}

	host, status, installed, err := m.readyService(ctx, client, host, true)
	result.Installed = installed
	if err != nil {
		return result, err
	}
	result.Version = statusVersion(status)

	transport := statusTransport(client, host)
	defer transport.CloseIdleConnections()
	var link struct {
		Joined bool   `json:"joined"`
		HubURL string `json:"hub_url"`
	}
	if err := remoteJSON(ctx, transport, host, http.MethodGet, "/api/v1/link", nil, &link); err != nil {
		return result, fmt.Errorf("read %s's hub membership: %w", host.Name, err)
	}
	if link.Joined {
		if sameHubURL(link.HubURL, join.HubURL) {
			result.AlreadyJoined = true
			return result, nil
		}
		if !request.Replace {
			return result, &OtherHubError{Machine: host.Name, HubURL: link.HubURL}
		}
	}
	var joined struct {
		HubURL   string `json:"hub_url"`
		DeviceID string `json:"device_id"`
		Name     string `json:"name"`
	}
	// replace has the machine leave the hub it belongs to (handleLinkJoin);
	// it is only sent when that hub is another one.
	body := map[string]any{
		"token": strings.TrimSpace(request.JoinToken), "name": strings.TrimSpace(request.Name),
		"replace": link.Joined && request.Replace,
	}
	if err := remoteJSON(ctx, transport, host, http.MethodPost, "/api/v1/link/join", body, &joined); err != nil {
		return result, fmt.Errorf("join %s to the hub: %w", host.Name, err)
	}
	result.DeviceID = joined.DeviceID
	if joined.HubURL != "" {
		result.HubURL = joined.HubURL
	}
	if joined.Name != "" {
		result.Name = joined.Name
	}
	return result, nil
}

// hubDialAddress is the host:port a hub URL is dialed at.
func hubDialAddress(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Hostname() == "" {
		return "", fmt.Errorf("the hub address %q is not a URL", raw)
	}
	port := parsed.Port()
	switch {
	case port != "":
	case parsed.Scheme == "https":
		port = "443"
	case parsed.Scheme == "http":
		port = "80"
	default:
		return "", fmt.Errorf("the hub address %q is not http or https", raw)
	}
	return net.JoinHostPort(parsed.Hostname(), port), nil
}

func sameHubURL(left, right string) bool {
	normalize := func(raw string) string {
		return strings.ToLower(strings.TrimRight(strings.TrimSpace(raw), "/"))
	}
	return normalize(left) != "" && normalize(left) == normalize(right)
}

// checkHubReachable has the machine open a TCP connection to the hub: the
// SSH server makes the connection, from the machine's own network.
func checkHubReachable(ctx context.Context, client remoteClient, machine, address string) error {
	dialCtx, cancel := context.WithTimeout(ctx, hubReachTimeout)
	defer cancel()
	conn, err := client.DialContext(dialCtx, "tcp", address)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &HubUnreachableError{Machine: machine, Address: address, Forwarding: forwardingProhibited(err), Err: err}
	}
	_ = conn.Close()
	return nil
}

// forwardingProhibited says the SSH server refused a TCP channel by policy,
// not because the target refused or timed out.
func forwardingProhibited(err error) bool {
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "administratively prohibited")
}

// remoteJSON calls the machine's AgentMux API over the SSH tunnel.
func remoteJSON(ctx context.Context, transport *http.Transport, host Host, method, path string, body, output any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	callCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	request, err := http.NewRequestWithContext(callCtx, method, "http://"+host.RemoteAddr+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if host.APIToken != "" {
		request.Header.Set("Authorization", "Bearer "+host.APIToken)
	}
	response, err := transport.RoundTrip(request)
	if err != nil {
		return &ServiceUnavailableError{Err: err}
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode < 200 || response.StatusCode > 299 {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &failure) == nil && failure.Error != "" {
			return errors.New(failure.Error)
		}
		if response.StatusCode == http.StatusNotFound {
			return errors.New("the AgentMux there is too old to join a hub; update it and try again")
		}
		return &remoteHTTPError{status: response.StatusCode, body: strings.TrimSpace(string(data))}
	}
	if output == nil {
		return nil
	}
	return json.Unmarshal(data, output)
}
