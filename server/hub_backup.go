package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/hubha"
	linkpkg "github.com/wangning19940904/AgentMux/link"
	remotepkg "github.com/wangning19940904/AgentMux/remote"
	"github.com/wangning19940904/AgentMux/store"
)

// A backup hub on the user's own server, without a relay
// (docs/architecture/hub-and-super-agents.md §4.2, "Backup hub on a server").
//
// This machine (a laptop, usually) joins a server it reaches over SSH as a
// device, over that same SSH route. The server leads: it is always the
// primary, since nothing else is there to grant it a lease. This machine
// follows it and keeps a copy of all hub data. When it cannot reach the
// server for a while it serves on its own, so its Console and agents keep
// working; once the server answers again it follows it once more and reloads
// the copy, handing over the accounts it holds first.
//
//	GET    /api/v1/hub/backup         — this machine's part, either side
//	POST   /api/v1/hub/backup         — follow the server host_id (SSH)
//	DELETE /api/v1/hub/backup         — stop following it
//	POST   /api/v1/hub/backup/invite  — on the server: a code to pair with
//	POST   /api/v1/hub/backup/lead    — on the server: lead for device_id
//	DELETE /api/v1/hub/backup/lead    — on the server: stop leading for it

const (
	hubPairFile = "hub-pair.json"
	// backupSetupTimeout bounds the whole setup: two calls to the server,
	// pairing over SSH, and starting to follow.
	backupSetupTimeout = 90 * time.Second
	backupCallLimit    = 1 << 20
)

// hubPair is a machine's part in a backup pair, kept in the hub state
// directory.
type hubPair struct {
	Mode hubha.Mode `json:"mode"`
	// HostID and HostName are, on the machine that follows, the SSH
	// machine the lead runs on.
	HostID   string    `json:"host_id,omitempty"`
	HostName string    `json:"host_name,omitempty"`
	Since    time.Time `json:"since"`
}

func (s *Server) hubPairPath() (string, error) {
	dir, err := s.linkStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, hubPairFile), nil
}

func (s *Server) loadHubPair() (hubPair, bool, error) {
	path, err := s.hubPairPath()
	if err != nil {
		return hubPair{}, false, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return hubPair{}, false, nil
	}
	if err != nil {
		return hubPair{}, false, err
	}
	var pair hubPair
	if err := json.Unmarshal(data, &pair); err != nil {
		return hubPair{}, false, fmt.Errorf("%s: %w", path, err)
	}
	if pair.Mode != hubha.ModeLead && pair.Mode != hubha.ModeFollow {
		return hubPair{}, false, fmt.Errorf("%s: unknown mode %q", path, pair.Mode)
	}
	return pair, true, nil
}

func (s *Server) saveHubPair(pair hubPair) error {
	path, err := s.hubPairPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(pair, "", "  ")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Server) removeHubPair() error {
	path, err := s.hubPairPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// newPairedStandby builds the controller for one side of a backup pair.
func (s *Server) newPairedStandby(pair hubPair) *hubStandby {
	ha := &hubStandby{tracker: hubha.NewTracker()}
	ha.feed = hubha.NewFeedHandler(s.st, s.hubIdentity, ha.tracker, s.log)
	if pair.Mode == hubha.ModeLead {
		ha.controller = &hubha.Controller{Store: s.st, Mode: hubha.ModeLead, Log: s.log}
		return ha
	}
	// The copy keeps this machine's own certificate: devices reach the
	// server at its own address, never this machine in its place.
	ha.follower = &hubha.Follower{Sink: s.st, Uplink: s.node.uplink, BeforeSnapshot: s.handOverAccounts, Log: s.log}
	ha.controller = &hubha.Controller{
		Store: s.st, Mode: hubha.ModeFollow, Follower: ha.follower, Log: s.log,
		Probe: func(ctx context.Context) error {
			_, err := hubha.ProbePrimary(ctx, s.node.uplink())
			return err
		},
		OnFence: s.linkHub.Close,
		OnPromote: func() {
			s.linkHub.MarkStarted()
			s.refreshPassiveLink()
		},
	}
	return ha
}

// enableHubPair saves pair and starts acting on it.
func (s *Server) enableHubPair(pair hubPair) error {
	if err := s.saveHubPair(pair); err != nil {
		return err
	}
	ha := s.newPairedStandby(pair)
	s.installHA(ha)
	if err := s.startHA(ha); err != nil {
		s.uninstallHA()
		_ = s.removeHubPair()
		return err
	}
	return nil
}

// disableHubPair stops acting on the pair and forgets it. Hub data stays as it
// is; this machine is a lone hub again.
func (s *Server) disableHubPair(ctx context.Context) error {
	s.uninstallHA()
	if err := s.removeHubPair(); err != nil {
		return err
	}
	state, err := s.st.HubReplication(ctx)
	if err != nil {
		return err
	}
	return s.st.SetHubRole(ctx, store.HubRoleNone, state.Epoch)
}

func (s *Server) registerHubBackupRoutes() {
	s.mux.HandleFunc("GET /api/v1/hub/backup", s.handleHubBackupStatus)
	s.mux.HandleFunc("POST /api/v1/hub/backup", s.handleHubBackupStart)
	s.mux.HandleFunc("DELETE /api/v1/hub/backup", s.handleHubBackupStop)
	s.mux.HandleFunc("POST /api/v1/hub/backup/invite", s.handleHubBackupInvite)
	s.mux.HandleFunc("POST /api/v1/hub/backup/lead", s.handleHubBackupLead)
	s.mux.HandleFunc("DELETE /api/v1/hub/backup/lead", s.handleHubBackupLeadStop)
}

// hubBackupView is this machine's part in a backup pair, for the Console.
type hubBackupView struct {
	// Available says this machine can take part (it has PostgreSQL and no
	// relay); Reason says why not.
	Available bool       `json:"available"`
	Reason    string     `json:"reason,omitempty"`
	Mode      hubha.Mode `json:"mode,omitempty"`
	HostID    string     `json:"host_id,omitempty"`
	HostName  string     `json:"host_name,omitempty"`
	Since     *time.Time `json:"since,omitempty"`
	// Status is the controller's view: role, whether this machine serves on
	// its own, how far its copy is.
	Status *hubha.Status `json:"status,omitempty"`
	// Followers are, on the lead, the machines that keep its copy.
	Followers []hubBackupFollower `json:"followers,omitempty"`
	// Linked says this machine's link to the lead is up, on the follower.
	Linked *bool `json:"linked,omitempty"`
}

type hubBackupFollower struct {
	DeviceID   string     `json:"device_id"`
	Name       string     `json:"name"`
	AppliedSeq *int64     `json:"applied_seq,omitempty"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
}

func (s *Server) hubBackupView(ctx context.Context) (hubBackupView, error) {
	view := hubBackupView{}
	if s.st == nil || !s.st.IsPostgres() {
		view.Reason = "a backup hub needs PostgreSQL on this machine"
		return view, nil
	}
	ha := s.ha()
	if ha != nil && ha.controller.Mode == hubha.ModeRelay {
		view.Reason = "this hub already has a standby behind a relay ([hub] lease_secret)"
		return view, nil
	}
	view.Available = true
	pair, paired, err := s.loadHubPair()
	if err != nil {
		return view, err
	}
	if !paired {
		return view, nil
	}
	since := pair.Since
	view.Mode, view.HostID, view.HostName, view.Since = pair.Mode, pair.HostID, pair.HostName, &since
	if ha != nil {
		status, err := ha.controller.Status(ctx)
		if err != nil {
			return view, err
		}
		view.Status = &status
	}
	switch pair.Mode {
	case hubha.ModeLead:
		roles, err := s.st.DeviceHubRoles(ctx)
		if err != nil {
			return view, err
		}
		applied := map[string]int64{}
		if ha != nil {
			applied = ha.tracker.Standbys()
		}
		for id, role := range roles {
			if role != "standby" {
				continue
			}
			follower := hubBackupFollower{DeviceID: id}
			if device, err := s.st.GetDevice(ctx, id); err == nil && device != nil {
				follower.Name, follower.LastSeenAt = device.Name, device.LastSeenAt
			}
			if seq, ok := applied[id]; ok {
				follower.AppliedSeq = &seq
			}
			view.Followers = append(view.Followers, follower)
		}
		sort.Slice(view.Followers, func(i, j int) bool { return view.Followers[i].Name < view.Followers[j].Name })
	case hubha.ModeFollow:
		status, _ := s.node.status()
		linked := status.Connected
		view.Linked = &linked
	}
	return view, nil
}

func (s *Server) handleHubBackupStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	view, err := s.hubBackupView(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// backupBlocker says why this machine cannot start following a server now.
func (s *Server) backupBlocker(ctx context.Context) (string, error) {
	view, err := s.hubBackupView(ctx)
	if err != nil {
		return "", err
	}
	switch {
	case !view.Available:
		return view.Reason, nil
	case view.Mode == hubha.ModeFollow:
		return "this machine already keeps a copy of the hub on " + view.HostName, nil
	case view.Mode == hubha.ModeLead:
		return "this machine is itself the backup hub of another machine", nil
	case s.remote == nil:
		return "this machine cannot reach other machines over SSH", nil
	}
	if _, joined := s.node.status(); joined {
		return "this machine belongs to another hub already; leave it first", nil
	}
	if s.node.passiveActive() {
		return "this machine waits for a hub to dial it (passive link); stop that first", nil
	}
	devices, err := s.st.ListDevices(ctx)
	if err != nil {
		return "", err
	}
	self := s.ownDeviceIDs()
	var names []string
	for _, device := range devices {
		if !self[device.ID] {
			names = append(names, device.Name)
		}
	}
	if len(names) > 0 {
		sort.Strings(names)
		// They dial this machine; once it follows the server they would
		// have to be paired with the server instead.
		return "machines paired with this hub would lose it: " + strings.Join(names, ", ") +
			". Remove them here and pair them with the server instead", nil
	}
	return "", nil
}

// handleHubBackupStart makes this machine follow a server it reaches over SSH.
func (s *Server) handleHubBackupStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HostID string `json:"host_id"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), backupSetupTimeout)
	defer cancel()
	blocker, err := s.backupBlocker(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if blocker != "" {
		writeErr(w, http.StatusConflict, blocker)
		return
	}
	host, ok := s.remote.Get(strings.TrimSpace(req.HostID))
	if !ok {
		writeErr(w, http.StatusNotFound, "no such SSH machine")
		return
	}
	view, err := s.followServer(ctx, host)
	if err != nil {
		var refused *backupRefusedError
		if errors.As(err, &refused) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// backupRefusedError is the server's own refusal, as opposed to not reaching it.
type backupRefusedError struct{ message string }

func (e *backupRefusedError) Error() string { return e.message }

// followServer pairs this machine with host over SSH, has host lead, and
// starts following it. A failure part way undoes what was done.
func (s *Server) followServer(ctx context.Context, host remotepkg.Host) (hubBackupView, error) {
	name := s.machineName()
	var invite struct {
		Token string `json:"token"`
	}
	if err := s.callBackupServer(ctx, host, http.MethodPost, "/api/v1/hub/backup/invite", map[string]string{"name": name}, &invite); err != nil {
		return hubBackupView{}, err
	}
	join, err := linkpkg.ParseJoinToken(invite.Token)
	if err != nil {
		return hubBackupView{}, fmt.Errorf("%s sent an unusable invite: %w", host.Name, err)
	}
	info := linkpkg.LocalDeviceInfo(name, s.version)
	info.MachineUID = s.node.machineUID()
	dial := s.sshLinkDialer(host.ID)
	state, err := linkpkg.PairVia(ctx, join, info, dial)
	if err != nil {
		return hubBackupView{}, fmt.Errorf("pair with %s over SSH: %w", host.Name, err)
	}
	state.Via = host.ID
	undoPairing := func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = s.callBackupServer(cleanup, host, http.MethodDelete, "/api/v1/hub/backup/lead", map[string]string{"device_id": state.DeviceID}, nil)
	}
	if err := s.callBackupServer(ctx, host, http.MethodPost, "/api/v1/hub/backup/lead", map[string]string{"device_id": state.DeviceID}, nil); err != nil {
		undoPairing()
		return hubBackupView{}, err
	}
	path, err := s.node.statePath()
	if err == nil {
		err = linkpkg.SaveState(path, state)
	}
	if err != nil {
		undoPairing()
		return hubBackupView{}, fmt.Errorf("paired, but the membership could not be saved: %w", err)
	}
	s.node.start(state)
	pair := hubPair{Mode: hubha.ModeFollow, HostID: host.ID, HostName: host.Name, Since: time.Now().UTC()}
	if err := s.enableHubPair(pair); err != nil {
		s.node.stop()
		_ = linkpkg.RemoveState(path)
		undoPairing()
		return hubBackupView{}, fmt.Errorf("start following %s: %w", host.Name, err)
	}
	s.log.Info("this machine now follows its backup hub", "host", host.Name, "device", state.DeviceID)
	return s.hubBackupView(ctx)
}

// handleHubBackupStop stops following the server. This machine keeps the copy
// it holds and is a lone hub again; the server forgets it.
func (s *Server) handleHubBackupStop(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pair, paired, err := s.loadHubPair()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !paired || pair.Mode != hubha.ModeFollow {
		writeErr(w, http.StatusConflict, "this machine does not follow a backup hub")
		return
	}
	path, err := s.node.statePath()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	state, _, _ := linkpkg.LoadState(path)
	// Stop following first, so the server forgetting this machine does not
	// read as the link failing.
	s.uninstallHA()
	s.node.stop()
	warning := ""
	if host, ok := s.remote.Get(pair.HostID); ok && state.DeviceID != "" {
		call, cancel := context.WithTimeout(ctx, 30*time.Second)
		if err := s.callBackupServer(call, host, http.MethodDelete, "/api/v1/hub/backup/lead", map[string]string{"device_id": state.DeviceID}, nil); err != nil {
			warning = pair.HostName + " could not be told: " + err.Error() + ". Remove this machine there yourself."
		}
		cancel()
	}
	if err := linkpkg.RemoveState(path); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.disableHubPair(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	// The copy lists this machine as one of the server's devices.
	if state.DeviceID != "" {
		_ = s.st.DeleteDevice(ctx, state.DeviceID)
	}
	s.log.Info("this machine no longer follows its backup hub", "host", pair.HostName)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "warning": warning})
}

// handleHubBackupInvite, on the server, gives a machine that wants to keep
// its copy a code to pair with, at the address its SSH route reaches.
func (s *Server) handleHubBackupInvite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	ctx := r.Context()
	if reason := s.leadBlocker(ctx); reason != "" {
		writeErr(w, http.StatusConflict, reason)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "backup follower"
	}
	code, err := s.st.CreateDevicePairingCode(ctx, name)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	// The follower comes in over SSH, which ends at this machine's own API.
	token := linkpkg.JoinToken{HubURL: "http://" + linkpkg.LoopbackAddr(s.cfg.Server.Addr), Code: code.Code}
	writeJSON(w, http.StatusOK, map[string]any{"token": token.String(), "expires_at": code.ExpiresAt})
}

// leadBlocker says why this machine cannot lead a backup pair.
func (s *Server) leadBlocker(ctx context.Context) string {
	view, err := s.hubBackupView(ctx)
	switch {
	case err != nil:
		return err.Error()
	case !view.Available:
		return s.machineName() + ": " + view.Reason
	case view.Mode == hubha.ModeFollow:
		return s.machineName() + " itself keeps a copy of another hub"
	}
	if _, joined := s.node.status(); joined {
		return s.machineName() + " belongs to another hub; a machine that follows a hub cannot lead one"
	}
	if s.node.passiveActive() {
		return s.machineName() + " waits for a hub to dial it (passive link)"
	}
	return ""
}

// handleHubBackupLead, on the server, lets a paired device follow it and makes
// this machine the lead.
func (s *Server) handleHubBackupLead(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	ctx := r.Context()
	if reason := s.leadBlocker(ctx); reason != "" {
		writeErr(w, http.StatusConflict, reason)
		return
	}
	device, err := s.st.GetDevice(ctx, strings.TrimSpace(req.DeviceID))
	if err != nil || device == nil {
		writeErr(w, http.StatusNotFound, "no such device")
		return
	}
	if err := s.st.SetDeviceHubRole(ctx, device.ID, "standby"); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.ha() == nil {
		if err := s.enableHubPair(hubPair{Mode: hubha.ModeLead, Since: time.Now().UTC()}); err != nil {
			_ = s.st.SetDeviceHubRole(ctx, device.ID, "")
			writeErr(w, http.StatusInternalServerError, "lead the pair: "+err.Error())
			return
		}
		s.log.Info("this hub now leads a backup pair", "follower", device.Name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "device_id": device.ID})
}

// handleHubBackupLeadStop, on the server, forgets a machine that kept its copy.
// With none left it is a lone hub again.
func (s *Server) handleHubBackupLeadStop(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	ctx := r.Context()
	if id := strings.TrimSpace(req.DeviceID); id != "" {
		if device, _ := s.st.GetDevice(ctx, id); device != nil {
			if err := s.st.SetDeviceHubRole(ctx, id, ""); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			if err := s.st.DeleteDevice(ctx, id); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			s.linkHub.Disconnect(id)
		}
	}
	pair, paired, err := s.loadHubPair()
	if err != nil || !paired || pair.Mode != hubha.ModeLead {
		writeOK(w)
		return
	}
	roles, err := s.st.DeviceHubRoles(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, role := range roles {
		if role == "standby" {
			writeOK(w)
			return
		}
	}
	if err := s.disableHubPair(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log.Info("this hub no longer leads a backup pair")
	writeOK(w)
}

// sshLinkDialer opens the link to a hub through the SSH route to host id.
func (s *Server) sshLinkDialer(id string) linkpkg.Dialer {
	return func(ctx context.Context) (net.Conn, error) {
		if s.sshDialForTest != nil {
			return s.sshDialForTest(ctx, id)
		}
		if s.remote == nil {
			return nil, errors.New("this machine cannot reach other machines over SSH")
		}
		return s.remote.DialContext(ctx, id, "tcp")
	}
}

// callBackupServer calls the AgentMux API of host through its SSH route.
func (s *Server) callBackupServer(ctx context.Context, host remotepkg.Host, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, "http://"+host.RemoteAddr+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if host.APIToken != "" {
		request.Header.Set("Authorization", "Bearer "+host.APIToken)
	}
	var status int
	var payload []byte
	if s.sshDialForTest != nil {
		status, payload, err = doHTTPVia(request, s.sshLinkDialer(host.ID))
	} else {
		status, payload, err = s.remote.DoHTTP(host.ID, request, backupCallLimit)
	}
	if err != nil {
		return fmt.Errorf("reach AgentMux on %s: %w", host.Name, err)
	}
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		if !strings.Contains(string(payload), "no such device") {
			return &backupRefusedError{message: "AgentMux on " + host.Name + " is too old to be a backup hub; update it first"}
		}
	}
	if status < 200 || status >= 300 {
		var envelope struct {
			Error string `json:"error"`
		}
		message := strings.TrimSpace(string(payload))
		if json.Unmarshal(payload, &envelope) == nil && envelope.Error != "" {
			message = envelope.Error
		}
		return &backupRefusedError{message: host.Name + ": " + message}
	}
	if out != nil {
		if err := json.Unmarshal(payload, out); err != nil {
			if bytes.HasPrefix(bytes.TrimSpace(payload), []byte("<")) {
				// An older AgentMux answers unknown paths with its Console.
				return &backupRefusedError{message: "AgentMux on " + host.Name + " is too old to be a backup hub; update it first"}
			}
			return fmt.Errorf("read the answer from %s: %w", host.Name, err)
		}
	}
	return nil
}

// doHTTPVia sends request over a connection dial opens.
func doHTTPVia(request *http.Request, dial linkpkg.Dialer) (int, []byte, error) {
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) }}
	defer transport.CloseIdleConnections()
	response, err := transport.RoundTrip(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, backupCallLimit))
	return response.StatusCode, payload, err
}

// machineName is this machine's name as other machines list it.
func (s *Server) machineName() string {
	hostname, _ := os.Hostname()
	return strings.TrimSuffix(hostname, ".local")
}
