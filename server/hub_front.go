package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/config"
	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/hubfront"
	"github.com/wangning19940904/AgentMux/hubha"
	linkpkg "github.com/wangning19940904/AgentMux/link"
	"github.com/wangning19940904/AgentMux/store"
)

// A machine as the primary hub behind this server
// (docs/architecture/hub-front-door.md). This file is the server's half: the
// front door at the hub listener, the primary machine's connection to it,
// and the API the Console uses. hub_front_member.go is the machine's half.
//
//	GET    /api/v1/hub/front          — the front door, on the server
//	POST   /api/v1/hub/front/primary  — {device_id}: make that machine, or
//	                                    "server", the primary
//	DELETE /api/v1/hub/front          — back to the server alone
//
// The server answers these itself whichever hub is the primary, so the
// Console can always move the role back.

const (
	frontLinkPath   = "/front/v1/link"
	frontAPIPath    = "/api/v1/hub/front"
	frontStateFile  = "hub-front.json"
	frontDoorFile   = "hub-front-door.json"
	frontServerName = "server"
	frontMachine    = "machine"
	// frontSetupWait bounds how long the first switch waits for the machine
	// to load its copy.
	frontSetupWait = 10 * time.Minute
	// frontCallTimeout bounds one call to the machine over its links.
	frontCallTimeout = 30 * time.Second
)

// frontDoorTimingForTest, when set, replaces the front door's timings.
var frontDoorTimingForTest *hubfront.Config

// frontConfig is the server's record of the machine it fronts.
type frontConfig struct {
	MachineID   string `json:"machine_id"`
	MachineName string `json:"machine_name"`
	// CredentialHash is the SHA-256 of the credential the machine connects
	// with (hex).
	CredentialHash string `json:"credential_hash"`
	LeaseSecret    string `json:"lease_secret"`
	// PeerDeviceID is this server's own record in hub data, which the
	// machine knows as its standby.
	PeerDeviceID string    `json:"peer_device_id"`
	Since        time.Time `json:"since"`
}

// hubFront is the server's front door while it fronts a machine.
type hubFront struct {
	cfg    frontConfig
	door   *hubfront.Door
	links  *linkpkg.Hub
	proxy  *frontProxy
	cancel context.CancelFunc
	// uplink reaches the machine's hub over its front link, for the
	// server's follower and its account operations while it is standby.
	uplink *http.Client
}

func (f *hubFront) machineConnected() bool {
	_, ok := f.links.Connection(f.cfg.MachineID)
	return ok
}

// machineUplink is the client up to the machine's hub, or nil while the
// machine has no front link.
func (f *hubFront) machineUplink() *http.Client {
	if !f.machineConnected() {
		return nil
	}
	return f.uplink
}

func (s *Server) frontStatePath() (string, error) {
	dir, err := s.linkStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, frontStateFile), nil
}

func (s *Server) loadFrontConfig() (frontConfig, bool, error) {
	path, err := s.frontStatePath()
	if err != nil {
		return frontConfig{}, false, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return frontConfig{}, false, nil
	}
	if err != nil {
		return frontConfig{}, false, err
	}
	var cfg frontConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return frontConfig{}, false, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, true, nil
}

func writePrivateJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func randomSecret() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// frontRegistry admits the one machine the server fronts, by its credential.
type frontRegistry struct {
	machineID, machineName, credentialHash string
}

func (r frontRegistry) RedeemDevicePairingCode(context.Context, string, core.DeviceInfo) (*core.Device, string, error) {
	return nil, "", nil
}

func (r frontRegistry) AuthenticateDevice(_ context.Context, token string) (*core.Device, error) {
	if token == "" || subtle.ConstantTimeCompare([]byte(sha256Hex(token)), []byte(r.credentialHash)) != 1 {
		return nil, nil
	}
	return &core.Device{ID: r.machineID, Name: r.machineName}, nil
}

func (r frontRegistry) TouchDevice(context.Context, string, core.DeviceInfo, time.Time) error {
	return nil
}

// frontProxy passes public requests to the machine over its front link and
// closes them when the lease moves away from it.
type frontProxy struct {
	handler http.Handler
	mu      sync.Mutex
	conns   map[net.Conn]struct{}
}

type trackedConn struct {
	net.Conn
	proxy *frontProxy
	once  sync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() {
		c.proxy.mu.Lock()
		delete(c.proxy.conns, c.Conn)
		c.proxy.mu.Unlock()
	})
	return c.Conn.Close()
}

func newFrontProxy(dial func(ctx context.Context) (net.Conn, error)) *frontProxy {
	p := &frontProxy{conns: map[net.Conn]struct{}{}}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			conn, err := dial(ctx)
			if err != nil {
				return nil, err
			}
			p.mu.Lock()
			p.conns[conn] = struct{}{}
			p.mu.Unlock()
			return &trackedConn{Conn: conn, proxy: p}, nil
		},
		// A stream per request: one kept idle can be gone by the next request,
		// and a POST is not retried.
		DisableKeepAlives: true,
	}
	target := &url.URL{Scheme: "http", Host: "hub"}
	p.handler = &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(target)
			// The machine sees the address people used (cookies, Google's
			// redirect, links) and the visitor's address the tunnel set.
			request.Out.Host = request.In.Host
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			w.Header().Set("Retry-After", "5")
			writeErr(w, http.StatusBadGateway, "the primary hub did not answer: "+err.Error())
		},
	}
	return p
}

func (p *frontProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) { p.handler.ServeHTTP(w, r) }

// drop closes every connection to the machine, idle or in use, so clients
// reconnect to the new primary.
func (p *frontProxy) drop() {
	p.mu.Lock()
	conns := make([]net.Conn, 0, len(p.conns))
	for conn := range p.conns {
		conns = append(conns, conn)
	}
	p.conns = map[net.Conn]struct{}{}
	p.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}

// frontWrap puts the front door in front of the hub listener: the machine's
// connection and this API are answered here, everything else goes to the
// primary.
func (s *Server) frontWrap(local http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f := s.front.Load()
		if f == nil {
			local.ServeHTTP(w, r)
			return
		}
		path := r.URL.Path
		switch {
		case path == frontLinkPath:
			f.links.ConnectHandler().ServeHTTP(w, r)
		case strings.HasPrefix(path, "/front/") || strings.HasPrefix(path, "/hub/v1/") || strings.HasPrefix(path, "/uplink/"):
			// Only the front link carries these; never a public request.
			http.NotFound(w, r)
		case path == frontAPIPath || strings.HasPrefix(path, frontAPIPath+"/"):
			local.ServeHTTP(w, r)
		default:
			f.door.ServeHTTP(w, r)
		}
	})
}

// startFront runs the front door for cfg: the machine's connection, this
// hub's lease controller, and the door choosing between the two.
func (s *Server) startFront(cfg frontConfig) error {
	s.haMu.Lock()
	parent := s.haCtx
	s.haMu.Unlock()
	if parent == nil {
		return errors.New("the server is not running yet")
	}
	dir, err := s.linkStateDir()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(parent)
	f := &hubFront{cfg: cfg, cancel: cancel}
	f.links = linkpkg.NewHub(frontRegistry{machineID: cfg.MachineID, machineName: cfg.MachineName, credentialHash: cfg.CredentialHash}, s.log)
	dial := func(ctx context.Context) (net.Conn, error) { return f.links.Dial(ctx, cfg.MachineID) }
	f.uplink = &http.Client{Transport: &http.Transport{
		Proxy:             nil,
		DialContext:       func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
		DisableKeepAlives: true,
	}}
	f.proxy = newFrontProxy(dial)

	ha := s.newFrontStandby(cfg.LeaseSecret, f.machineUplink, nil)
	s.installHA(ha)
	if err := s.startHA(ha); err != nil {
		cancel()
		s.uninstallHA()
		return err
	}
	local := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hubLocal.ServeHTTP(w, r)
	}))
	machine := &hubfront.Backend{
		Name: frontMachine,
		Lease: func(ctx context.Context, request hubha.LeaseRequest) (hubha.LeaseResponse, error) {
			return f.machineLease(ctx, request)
		},
		Serve: f.proxy,
		Drop:  f.proxy.drop,
	}
	server := &hubfront.Backend{Name: frontServerName, Lease: ha.controller.Lease, Serve: local, Drop: s.linkHub.Close}
	doorConfig := hubfront.Config{}
	if frontDoorTimingForTest != nil {
		doorConfig = *frontDoorTimingForTest
	}
	doorConfig.StatePath, doorConfig.Log = filepath.Join(dir, frontDoorFile), s.log
	door, err := hubfront.New(doorConfig, server, machine)
	if err != nil {
		cancel()
		s.uninstallHA()
		return err
	}
	f.door = door
	s.front.Store(f)
	go door.Run(ctx)
	go func() {
		<-ctx.Done()
		f.links.Close()
		f.proxy.drop()
	}()
	s.log.Info("hub front door: this server fronts a primary machine", "machine", cfg.MachineName, "device", cfg.MachineID)
	return nil
}

// machineLease makes a lease call on the machine's hub over its front link.
func (f *hubFront) machineLease(ctx context.Context, request hubha.LeaseRequest) (hubha.LeaseResponse, error) {
	client := f.machineUplink()
	if client == nil {
		return hubha.LeaseResponse{}, errors.New("the machine is not connected")
	}
	body, _ := json.Marshal(request)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://hub"+hubha.LeasePath, bytes.NewReader(body))
	if err != nil {
		return hubha.LeaseResponse{}, err
	}
	req.Header.Set("Authorization", "Bearer "+f.cfg.LeaseSecret)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return hubha.LeaseResponse{}, err
	}
	defer res.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	if res.StatusCode != http.StatusOK {
		return hubha.LeaseResponse{}, fmt.Errorf("lease: %d %s", res.StatusCode, strings.TrimSpace(string(payload)))
	}
	var out hubha.LeaseResponse
	if err := json.Unmarshal(payload, &out); err != nil {
		return hubha.LeaseResponse{}, fmt.Errorf("lease: %w", err)
	}
	return out, nil
}

// tellMachineToStop ends the machine's part over its front link.
func (f *hubFront) tellMachineToStop(ctx context.Context) error {
	client := f.machineUplink()
	if client == nil {
		return errors.New("the machine is not connected")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://hub"+frontStopPath, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+f.cfg.LeaseSecret)
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		payload, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return errors.New(linkErrorText(payload, res.StatusCode))
	}
	return nil
}

// stopFront takes the front door down. The caller has moved the lease to
// this server first.
func (s *Server) stopFront() {
	f := s.front.Swap(nil)
	if f == nil {
		return
	}
	f.cancel()
	s.uninstallHA()
}

// newFrontStandby is the lease controller of either hub of a front door
// pair: the server's (follower up the machine's front link) or the
// machine's (follower up its ordinary link to the server). A hub that comes
// back after a failover drops what it wrote and never copied, so nothing is
// handed over before a snapshot.
func (s *Server) newFrontStandby(secret string, uplink func() *http.Client, onPromote func()) *hubStandby {
	ha := &hubStandby{tracker: hubha.NewTracker()}
	ha.follower = &hubha.Follower{Sink: s.st, Uplink: uplink, Log: s.log}
	ha.controller = &hubha.Controller{
		Store: s.st, Secret: secret, Follower: ha.follower, Log: s.log,
		OnFence: s.linkHub.Close,
		OnPromote: func() {
			s.linkHub.MarkStarted()
			s.refreshPassiveLink()
			if onPromote != nil {
				onPromote()
			}
		},
	}
	ha.feed = hubha.NewFeedHandler(s.st, s.hubIdentity, ha.tracker, s.log)
	return ha
}

// primaryUplink reaches the primary hub while this hub is its standby: up
// the machine's front link on a front door server, up the ordinary link
// anywhere else.
func (s *Server) primaryUplink() *http.Client {
	if f := s.front.Load(); f != nil {
		return f.machineUplink()
	}
	if s.node != nil {
		return s.node.uplink()
	}
	return nil
}

// resumeFront starts the front door kept from before a restart.
func (s *Server) resumeFront() {
	cfg, ok, err := s.loadFrontConfig()
	if err != nil {
		s.log.Error("hub front door: its record could not be read", "err", err)
		return
	}
	if !ok {
		return
	}
	if s.ha() != nil {
		s.log.Error("hub front door: this server also has a relay or a backup pair set up; the front door is not resumed")
		return
	}
	if err := s.startFront(cfg); err != nil {
		s.log.Error("hub front door did not start", "err", err)
	}
}

// frontView is the front door as the Console shows it.
type frontView struct {
	// Available says this server can front a machine; Reason says why not.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	// Configured is true while it fronts one.
	Configured  bool             `json:"configured"`
	MachineID   string           `json:"machine_id,omitempty"`
	MachineName string           `json:"machine_name,omitempty"`
	Connected   bool             `json:"connected"`
	PublicURL   string           `json:"public_url,omitempty"`
	Door        *hubfront.Status `json:"door,omitempty"`
	Since       *time.Time       `json:"since,omitempty"`
}

// frontBlocker says why this server cannot front a machine, or "".
func (s *Server) frontBlocker() string {
	switch {
	case s.st == nil || !s.st.IsPostgres():
		return "the server needs PostgreSQL"
	case s.linkHub == nil || strings.TrimSpace(s.cfg.Hub.Addr) == "":
		return "this AgentMux is not a hub with a listener ([hub] addr)"
	case s.frontPublicURL() == "":
		return "the hub has no https address people use ([server] console_url or [hub] public_url)"
	}
	if ha := s.ha(); ha != nil && s.front.Load() == nil {
		return "this hub already has a standby (relay or backup pair)"
	}
	if _, joined := s.node.status(); joined {
		return "this server is a node of another hub"
	}
	return ""
}

// frontPublicURL is the https address the machine dials and people use. A
// plain http address is taken only on loopback, for a trial on one computer.
func (s *Server) frontPublicURL() string {
	for _, candidate := range []string{s.cfg.Hub.PublicURL, s.cfg.Server.ConsoleURL} {
		candidate = strings.TrimRight(strings.TrimSpace(candidate), "/")
		if strings.HasPrefix(strings.ToLower(candidate), "https://") {
			return candidate
		}
		if parsed, err := url.Parse(candidate); err == nil && parsed.Scheme == "http" {
			if ip := net.ParseIP(parsed.Hostname()); (ip != nil && ip.IsLoopback()) || parsed.Hostname() == "localhost" {
				return candidate
			}
		}
	}
	return ""
}

func (s *Server) frontView() frontView {
	view := frontView{PublicURL: s.frontPublicURL()}
	f := s.front.Load()
	if f == nil {
		view.Reason = s.frontBlocker()
		view.Available = view.Reason == ""
		return view
	}
	status := f.door.Status()
	since := f.cfg.Since
	view.Available, view.Configured = true, true
	view.MachineID, view.MachineName = f.cfg.MachineID, f.cfg.MachineName
	view.Connected, view.Door, view.Since = f.machineConnected(), &status, &since
	return view
}

func (s *Server) registerHubFrontRoutes() {
	s.mux.HandleFunc("GET "+frontAPIPath, s.handleFrontStatus)
	s.mux.HandleFunc("POST "+frontAPIPath+"/primary", s.handleFrontPrimary)
	s.mux.HandleFunc("DELETE "+frontAPIPath, s.handleFrontStop)
	s.mux.HandleFunc("POST "+frontMemberPath, s.handleFrontMemberStart)
	s.mux.HandleFunc("DELETE "+frontMemberPath, s.handleFrontMemberStop)
	s.mux.HandleFunc("GET "+frontMemberPath, s.handleFrontMemberStatus)
}

func (s *Server) handleFrontStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.frontView())
}

// handleFrontPrimary makes a machine, or this server, the primary hub.
// Making a machine the primary for the first time sets the pair up: the
// machine is told to connect and copy the hub, and the lease moves to it
// once it has.
func (s *Server) handleFrontPrimary(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var req struct {
		DeviceID string `json:"device_id"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	target := strings.TrimSpace(req.DeviceID)
	s.frontMu.Lock()
	defer s.frontMu.Unlock()
	f := s.front.Load()
	switch {
	case f == nil && (target == "" || target == frontServerName):
		writeJSON(w, http.StatusOK, s.frontView())
		return
	case f == nil:
		if err := s.setUpFront(r.Context(), target); err != nil {
			var refused *frontRefusal
			if errors.As(err, &refused) {
				writeErr(w, http.StatusConflict, err.Error())
				return
			}
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		f = s.front.Load()
	case target != frontServerName && target != f.cfg.MachineID:
		writeErr(w, http.StatusConflict, "this server already fronts "+f.cfg.MachineName+"; make the server the primary and stop that first")
		return
	}
	name := frontMachine
	if target == frontServerName {
		name = frontServerName
	}
	if err := f.door.SetPreferred(name); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	go s.switchFrontWhenReady(f, name, frontSetupWait)
	writeJSON(w, http.StatusAccepted, s.frontView())
}

// switchFrontWhenReady moves the lease to name as soon as it holds a full
// copy, or gives up after wait.
func (s *Server) switchFrontWhenReady(f *hubFront, name string, wait time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	if err := s.switchFront(ctx, f, name); err != nil {
		s.log.Warn("hub front door: gave up switching; the lease stays where it is", "to", name, "err", err)
	}
}

// switchFront waits until name holds a full copy of the primary, then moves
// the lease to it, trying again until ctx ends.
func (s *Server) switchFront(ctx context.Context, f *hubFront, name string) error {
	var last error
	for {
		if s.front.Load() != f {
			return errors.New("the front door was stopped")
		}
		status := f.door.Status()
		if status.Active == name {
			return nil
		}
		for _, b := range status.Backends {
			if b.Name == name && b.OK && b.Lease != nil && b.Lease.Ready && b.CaughtUp {
				if last = f.door.Switch(ctx, name); last == nil {
					return nil
				}
				s.log.Warn("hub front door: switch failed; trying again", "to", name, "err", last)
			}
		}
		select {
		case <-ctx.Done():
			if last == nil {
				last = errors.New(name + " did not finish copying the hub data in time")
			}
			return last
		case <-time.After(time.Second):
		}
	}
}

type frontRefusal struct{ message string }

func (e *frontRefusal) Error() string { return e.message }

// setUpFront makes deviceID, a machine linked to this hub, the machine this
// server fronts: this server gets a record of its own to follow with, both
// are allowed to follow, and the machine is told to connect and copy.
func (s *Server) setUpFront(ctx context.Context, deviceID string) error {
	if reason := s.frontBlocker(); reason != "" {
		return &frontRefusal{reason}
	}
	device, err := s.st.GetDevice(ctx, deviceID)
	if err != nil {
		return err
	}
	if device == nil {
		return &frontRefusal{"no such machine"}
	}
	if _, ok := s.linkHub.Connection(deviceID); !ok {
		return &frontRefusal{device.Name + " is not connected to this hub right now"}
	}
	credential, err := randomSecret()
	if err != nil {
		return err
	}
	secret, err := randomSecret()
	if err != nil {
		return err
	}
	peer, err := s.frontPeerDevice(ctx)
	if err != nil {
		return fmt.Errorf("make this server's own record: %w", err)
	}
	for _, id := range []string{peer, deviceID} {
		if err := s.st.SetDeviceHubRole(ctx, id, "standby"); err != nil {
			return err
		}
	}
	cfg := frontConfig{MachineID: deviceID, MachineName: device.Name, CredentialHash: sha256Hex(credential),
		LeaseSecret: secret, PeerDeviceID: peer, Since: time.Now().UTC()}
	member := frontMemberConfig{
		HubURL: s.frontPublicURL(), Credential: credential, LeaseSecret: secret,
		PeerDeviceID: peer, MachineID: deviceID,
		Settings: frontSettings{ConsoleURL: s.frontPublicURL(), Google: s.cfg.Auth.Google, Mail: s.cfg.Mail},
	}
	path, err := s.frontStatePath()
	if err != nil {
		return err
	}
	if err := writePrivateJSON(path, cfg); err != nil {
		return err
	}
	undo := func() {
		_ = os.Remove(path)
		_ = s.st.SetDeviceHubRole(context.WithoutCancel(ctx), deviceID, "")
	}
	call, cancel := context.WithTimeout(ctx, frontCallTimeout)
	defer cancel()
	if err := s.callLinkedMachine(call, deviceID, http.MethodPost, frontMemberPath, member, nil); err != nil {
		undo()
		return fmt.Errorf("%s did not take the role: %w", device.Name, err)
	}
	if err := s.startFront(cfg); err != nil {
		undo()
		_ = s.callLinkedMachine(context.WithoutCancel(call), deviceID, http.MethodDelete, frontMemberPath, nil, nil)
		return err
	}
	s.log.Info("hub front door set up", "machine", device.Name)
	return nil
}

// frontPeerDevice is this server's own record in hub data, made once: the
// machine knows the server by it when the server follows.
func (s *Server) frontPeerDevice(ctx context.Context) (string, error) {
	if cfg, ok, _ := s.loadFrontConfig(); ok && cfg.PeerDeviceID != "" {
		if device, err := s.st.GetDevice(ctx, cfg.PeerDeviceID); err == nil && device != nil {
			return device.ID, nil
		}
	}
	code, err := s.st.CreateDevicePairingCode(ctx, s.machineName())
	if err != nil {
		return "", err
	}
	info := linkpkg.LocalDeviceInfo(s.machineName(), s.version)
	info.MachineUID = s.node.machineUID()
	device, _, err := s.st.RedeemDevicePairingCode(ctx, code.Code, info)
	if err != nil {
		return "", err
	}
	if device == nil {
		return "", errors.New("the pairing code was not accepted")
	}
	return device.ID, nil
}

// callLinkedMachine calls a machine's own API over its link to this hub.
func (s *Server) callLinkedMachine(ctx context.Context, deviceID, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, "http://node"+path, reader)
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: &http.Transport{Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return s.linkHub.Dial(ctx, deviceID) }}}
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode/100 != 2 {
		return errors.New(linkErrorText(payload, response.StatusCode))
	}
	if out != nil {
		return json.Unmarshal(payload, out)
	}
	return nil
}

func linkErrorText(payload []byte, status int) string {
	var envelope struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(payload, &envelope) == nil && envelope.Error != "" {
		return envelope.Error
	}
	if text := strings.TrimSpace(string(payload)); text != "" && len(text) < 300 {
		return text
	}
	return http.StatusText(status)
}

// handleFrontStop moves the lease back to this server and ends the pair.
func (s *Server) handleFrontStop(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	s.frontMu.Lock()
	defer s.frontMu.Unlock()
	f := s.front.Load()
	if f == nil {
		writeJSON(w, http.StatusOK, s.frontView())
		return
	}
	if err := f.door.SetPreferred(frontServerName); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if f.door.Status().Active != frontServerName {
		// The server may still be loading its copy, after a switch moments
		// ago.
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		err := s.switchFront(ctx, f, frontServerName)
		cancel()
		if err != nil {
			writeErr(w, http.StatusConflict, "the server could not take the primary role back: "+err.Error())
			return
		}
	}
	warning := ""
	ctx, cancel := context.WithTimeout(r.Context(), frontCallTimeout)
	defer cancel()
	if err := f.tellMachineToStop(ctx); err != nil {
		if err2 := s.callLinkedMachine(ctx, f.cfg.MachineID, http.MethodDelete, frontMemberPath, nil, nil); err2 != nil {
			warning = f.cfg.MachineName + " could not be told to stop: " + err.Error() + ". It stops serving by itself, since nothing renews its lease."
		}
	}
	s.stopFront()
	bg := context.WithoutCancel(r.Context())
	if state, err := s.st.HubReplication(bg); err == nil {
		// A lone hub logs no changes.
		_ = s.st.SetHubRole(bg, store.HubRoleNone, state.Epoch)
	}
	_ = s.st.SetDeviceHubRole(bg, f.cfg.MachineID, "")
	if f.cfg.PeerDeviceID != "" {
		_ = s.st.DeleteDevice(bg, f.cfg.PeerDeviceID)
	}
	if path, err := s.frontStatePath(); err == nil {
		_ = os.Remove(path)
	}
	if dir, err := s.linkStateDir(); err == nil {
		_ = os.Remove(filepath.Join(dir, frontDoorFile))
	}
	s.log.Info("hub front door stopped; this server is the only hub", "machine", f.cfg.MachineName)
	view := s.frontView()
	writeJSON(w, http.StatusOK, map[string]any{"front": view, "warning": warning})
}

// frontSettingsFromConfig is what a machine needs from this server's
// configuration to serve sign-in and mail as the primary.
type frontSettings struct {
	ConsoleURL string                  `json:"console_url,omitempty"`
	Google     config.GoogleAuthConfig `json:"google"`
	Mail       config.MailConfig       `json:"mail"`
}
