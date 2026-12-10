package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/config"
	"github.com/wangning19940904/AgentMux/core"
	linkpkg "github.com/wangning19940904/AgentMux/link"
	pushpkg "github.com/wangning19940904/AgentMux/push"
	remotepkg "github.com/wangning19940904/AgentMux/remote"
	"github.com/wangning19940904/AgentMux/store"
)

// Devices and the hub link.
//
// A machine plays two independent parts. As a hub it pairs devices and holds
// the connections they open to it; its remote Manager then reaches a paired
// device exactly as it reaches an SSH host. As a node it joins one hub and
// keeps a connection to it, down which that hub reaches this machine's API.

// deviceBackend presents paired devices to the remote Manager.
type deviceBackend struct {
	st   *store.Store
	hub  *linkpkg.Hub
	push *pushpkg.Service
	// self returns the device records that are this machine: the one this
	// hub registered for itself, which the other hub uses to accept this one
	// after a failover, and this machine's own membership of a hub (a primary
	// that was once the standby keeps it). They are this machine, not other
	// ones to manage, so they are left out.
	self func() map[string]bool
	// hubRoles labels the devices that are hubs ("hub" or "standby"), or
	// returns nil when this hub has no standby.
	hubRoles func(ctx context.Context) map[string]string
	// passiveRefresh tells the hub's dialer the listening devices changed.
	passiveRefresh func()
	// following reports whether this machine follows another hub over its
	// own link, as a standby does. Devices then connect to that hub, not
	// here, so none is worth waiting for.
	following func() bool
	// viaHub opens a stream through the primary hub to a machine linked to
	// it, and presence says which machines are linked to it, for a standby.
	viaHub   func(ctx context.Context, id string) (net.Conn, error)
	presence func(ctx context.Context) map[string]bool
	// hubListed returns the machines the hub this machine follows lists for
	// it, or nil on the primary and on a machine that follows no hub. A
	// node keeps no records of the other machines, so these are how it
	// reaches them, through the hub.
	hubListed func(ctx context.Context) []fleetMachine
	// startingUplink returns this machine's link to the hub it follows
	// while that link is still making its first connection after the
	// server started, or nil.
	startingUplink func() uplinkWaiter
}

// uplinkWaiter is a link to a hub that can be waited on until it connects.
type uplinkWaiter interface {
	WaitConnected(ctx context.Context) bool
}

func (b *deviceBackend) isSelf(id string) bool {
	return b.self != nil && id != "" && b.self()[id]
}

func (b *deviceBackend) roles(ctx context.Context) map[string]string {
	if b.hubRoles == nil {
		return nil
	}
	return b.hubRoles(ctx)
}

func (b *deviceBackend) hubPresence(ctx context.Context) map[string]bool {
	if b.presence == nil {
		return nil
	}
	return b.presence(ctx)
}

func (b *deviceBackend) linked(device core.Device, roles map[string]string, passive, presence map[string]bool) remotepkg.LinkedDevice {
	_, online := b.hub.Connection(device.ID)
	online = online || presence[device.ID]
	linked := remotepkg.LinkedDevice{ID: device.ID, Name: device.Name, Version: device.Version, Online: online, LastSeenAt: device.LastSeenAt,
		HubRole: roles[device.ID], MachineUID: device.MachineUID}
	if passive[device.ID] {
		linked.LinkMode = core.DeviceLinkPassive
	}
	return linked
}

// lastReports is when each device last sent the hub its data.
func (b *deviceBackend) lastReports(ctx context.Context) map[string]time.Time {
	latest := map[string]time.Time{}
	collections, err := b.st.ListDeviceCollections(ctx, "")
	if err != nil {
		return latest
	}
	for _, collection := range collections {
		if collection.ReportedAt.After(latest[collection.DeviceID]) {
			latest[collection.DeviceID] = collection.ReportedAt
		}
	}
	return latest
}

func (b *deviceBackend) Devices(ctx context.Context) ([]remotepkg.LinkedDevice, error) {
	devices, err := b.st.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	latest := b.lastReports(ctx)
	roles := b.roles(ctx)
	passive := b.passiveSet(ctx)
	presence := b.hubPresence(ctx)
	out := make([]remotepkg.LinkedDevice, 0, len(devices))
	listed := make(map[string]bool, len(devices))
	for _, device := range devices {
		listed[device.ID] = true
		if b.isSelf(device.ID) {
			continue
		}
		linked := b.linked(device, roles, passive, presence)
		if at, ok := latest[device.ID]; ok {
			linked.ReportedAt = &at
		}
		out = append(out, linked)
	}
	for _, machine := range b.listedByHub(ctx) {
		if !listed[machine.ID] && !b.isSelf(machine.ID) {
			listed[machine.ID] = true
			out = append(out, hubListedDevice(machine))
		}
	}
	return out, nil
}

func (b *deviceBackend) listedByHub(ctx context.Context) []fleetMachine {
	if b.hubListed == nil {
		return nil
	}
	return b.hubListed(ctx)
}

// hubListedDevice is a machine the hub listed, as this machine reaches it:
// through the hub, which dials it.
func hubListedDevice(machine fleetMachine) remotepkg.LinkedDevice {
	return remotepkg.LinkedDevice{ID: machine.ID, Name: machine.Name, Version: machine.Version, Online: machine.Online,
		LastSeenAt: machine.LastSeenAt, ReportedAt: machine.ReportedAt, HubRole: machine.HubRole, MachineUID: machine.MachineUID}
}

// onlyListedByHub reports whether id is a machine this one knows only from
// its hub's list, with no record of its own.
func (b *deviceBackend) onlyListedByHub(ctx context.Context, id string) (fleetMachine, bool) {
	if device, err := b.st.GetDevice(ctx, id); err != nil || device != nil {
		return fleetMachine{}, false
	}
	for _, machine := range b.listedByHub(ctx) {
		if machine.ID == id && !b.isSelf(id) {
			return machine, true
		}
	}
	return fleetMachine{}, false
}

func (b *deviceBackend) Device(ctx context.Context, id string) (remotepkg.LinkedDevice, bool) {
	if b.isSelf(id) {
		return remotepkg.LinkedDevice{}, false
	}
	device, err := b.st.GetDevice(ctx, id)
	if err == nil && device == nil {
		if machine, ok := b.onlyListedByHub(ctx, id); ok {
			return hubListedDevice(machine), true
		}
	}
	if err != nil || device == nil {
		return remotepkg.LinkedDevice{}, false
	}
	link, _ := b.st.PassiveLink(ctx, id)
	return b.linked(*device, b.roles(ctx), map[string]bool{id: link != nil}, b.hubPresence(ctx)), true
}

const (
	// reconnectGrace is how long after the hub starts, or takes over from
	// another, devices are still expected to come back. They back off while
	// the hub is away, so the first may take most of a minute.
	reconnectGrace = 90 * time.Second
	// reconnectWait bounds how long one request waits for its device.
	reconnectWait = 10 * time.Second
	// recentlyConnected is how close before the start a device must have
	// been connected to be expected back. Devices gone longer fail at once.
	recentlyConnected = 10 * time.Minute
)

// Dial opens a stream to the device. Right after the hub starts, its devices
// have not reconnected yet; a request then waits briefly for its device
// instead of failing, so a Console opened with the app does not load every
// machine as offline.
func (b *deviceBackend) Dial(ctx context.Context, id string) (net.Conn, error) {
	conn, err := b.hub.Dial(ctx, id)
	if err != nil && linkpkg.IsOffline(err) && b.viaHub != nil && b.following != nil && b.following() {
		return b.dialViaHub(ctx, id)
	}
	if err == nil || !linkpkg.IsOffline(err) || !b.expectingReconnect(ctx, id) {
		return conn, err
	}
	waitCtx, cancel := reconnectContext(ctx)
	defer cancel()
	if !b.hub.WaitConnected(waitCtx, id) {
		return nil, err
	}
	return b.hub.Dial(ctx, id)
}

// dialViaHub reaches a machine through the hub this one follows. Right after
// the server starts, its own link to that hub is not up yet; a request then
// waits briefly for the link instead of failing, as on the primary, so a
// Console opened with the app does not load every machine as offline.
func (b *deviceBackend) dialViaHub(ctx context.Context, id string) (net.Conn, error) {
	var starting uplinkWaiter
	if b.startingUplink != nil {
		starting = b.startingUplink()
	}
	conn, err := b.viaHub(ctx, id)
	if err == nil || !linkpkg.IsOffline(err) || starting == nil {
		return conn, err
	}
	waitCtx, cancel := reconnectContext(ctx)
	defer cancel()
	if !starting.WaitConnected(waitCtx) {
		return nil, err
	}
	return b.viaHub(ctx, id)
}

// reconnectContext bounds a wait for a connection, leaving the request time
// to fail as offline rather than time out.
func reconnectContext(ctx context.Context) (context.Context, context.CancelFunc) {
	wait := reconnectWait
	if deadline, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(deadline)/2)
	}
	return context.WithTimeout(ctx, wait)
}

func (b *deviceBackend) expectingReconnect(ctx context.Context, id string) bool {
	if b.following != nil && b.following() {
		return false
	}
	started := b.hub.StartedAt()
	if time.Since(started) > reconnectGrace {
		return false
	}
	device, err := b.st.GetDevice(ctx, id)
	if err != nil || device == nil || device.LastSeenAt == nil {
		return false
	}
	// A device seen since the start connected to this hub and left: it is
	// offline, not on its way back.
	gap := started.Sub(*device.LastSeenAt)
	return gap > 0 && gap < recentlyConnected
}

// Remove unpairs the device and drops its connection, in that order, so a
// node reconnecting in between is already refused.
func (b *deviceBackend) Remove(ctx context.Context, id string) error {
	if _, ok := b.onlyListedByHub(ctx, id); ok {
		return errHubListedMachine
	}
	if err := b.st.DeleteDevice(ctx, id); err != nil {
		return err
	}
	b.dropRemoved(id)
	return nil
}

// dropRemoved drops the connections of devices already unpaired in the
// store.
func (b *deviceBackend) dropRemoved(ids ...string) {
	if len(ids) == 0 {
		return
	}
	for _, id := range ids {
		b.hub.Disconnect(id)
		b.push.ForgetDevice(id)
	}
	if b.passiveRefresh != nil {
		b.passiveRefresh()
	}
}

// setupLink creates the hub half when there is a store to keep devices in.
func (s *Server) setupLink() {
	s.node = &nodeLink{server: s}
	if s.st == nil {
		return
	}
	s.linkHub = linkpkg.NewHub(s.st, s.log)
	var reports linkpkg.ReportSink = s.st
	if s.push != nil {
		// Machines coming and going, and agents waiting on them, are
		// notified from here (push.Service).
		reports = s.push.ReportSink(s.st, pushDeviceNames{server: s})
	}
	s.linkHub.SetPresenceListener(func(deviceID string, online bool) {
		s.push.DevicePresence(deviceID, online)
		// A machine that came back gets the mail that waited for it.
		if online && s.mail != nil {
			s.mail.Wake()
		}
	})
	s.hubUplink = s.setupHubStandby(s.mailUplink(linkpkg.NewReportHandler(reports, s.log)))
	s.linkHub.SetUplink(s.hubUplink)
	s.devices = &deviceBackend{st: s.st, hub: s.linkHub, push: s.push, self: s.unlistedDeviceIDs, hubRoles: s.deviceHubLabels,
		following: func() bool { return s.node.uplink() != nil }, viaHub: s.dialViaHub, presence: s.hubPresence, hubListed: s.hubListedMachines,
		startingUplink: func() uplinkWaiter {
			// A nil client must not become a non-nil interface.
			if client := s.node.startingUplink(); client != nil {
				return client
			}
			return nil
		}}
	s.setupPassiveLink()
	if s.remote != nil {
		s.remote.SetLinkBackend(s.devices)
	}
}

func (s *Server) registerDeviceRoutes() {
	s.mux.HandleFunc("GET /api/v1/devices", s.handleDevicesList)
	s.mux.HandleFunc("POST /api/v1/devices", s.handleDeviceRename)
	s.mux.HandleFunc("DELETE /api/v1/devices", s.handleDeviceDelete)
	s.mux.HandleFunc("POST /api/v1/devices/owner", s.handleDeviceOwner)
	s.mux.HandleFunc("POST /api/v1/devices/pairing-codes", s.handleDevicePairingCode)
	s.mux.HandleFunc("GET /api/v1/hub/client-link", s.handleHubClientLink)
	s.mux.HandleFunc("GET /api/v1/devices/reports", s.handleDeviceReports)
	s.mux.HandleFunc("GET /api/v1/link", s.handleLinkStatus)
	s.mux.HandleFunc("POST /api/v1/link/join", s.handleLinkJoin)
	s.mux.HandleFunc("POST /api/v1/link/leave", s.handleLinkLeave)
	s.registerPhoneRoutes()
	s.registerPassiveLinkRoutes()
	s.registerHubStandbyRoutes()
	s.registerHubFrontRoutes()
	s.registerHubBackupRoutes()
	if s.linkHub != nil {
		// Devices that can reach the management port may pair through it. The
		// two paths check their own credentials and sit outside /api/, so the
		// bridge token is not asked of a device that cannot have it.
		s.linkHub.Register(s.mux)
	}
}

type deviceView struct {
	core.Device
	Online         bool       `json:"online"`
	ConnectedSince *time.Time `json:"connected_since,omitempty"`
	RemoteAddr     string     `json:"remote_addr,omitempty"`
	// ReportedAt is when the device last sent the hub its data.
	ReportedAt *time.Time `json:"reported_at,omitempty"`
	// LinkMode is "passive" for a device the hub dials; Passive says where
	// and how that stands.
	LinkMode string             `json:"link_mode,omitempty"`
	Passive  *passiveDeviceView `json:"passive,omitempty"`
}

// Device ownership. A device belongs to the account that created its pairing
// code. Administrators see every device with its owner;
// a signed-in member sees and manages only their own, and a device that is
// not theirs answers as not found.

// visibleDevices lists the devices a principal may see.
func (s *Server) visibleDevices(ctx context.Context, principal *core.Principal) ([]core.Device, error) {
	if principal.IsMember() {
		return s.st.ListDevicesForAccount(ctx, principal.Account.ID)
	}
	devices, err := s.st.ListDevices(ctx)
	if err != nil || len(devices) == 0 {
		return devices, err
	}
	// This hub's own records are this machine, not paired ones.
	if self := s.unlistedDeviceIDs(); len(self) > 0 {
		devices = slices.DeleteFunc(devices, func(device core.Device) bool { return self[device.ID] })
	}
	accounts, err := s.st.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(accounts))
	for _, account := range accounts {
		names[account.ID] = account.Name()
	}
	for index := range devices {
		devices[index].OwnerAccountName = names[devices[index].OwnerAccountID]
	}
	return devices, nil
}

// authorizeDevice resolves a device the principal may manage. It writes the
// response and returns nil when the device is missing or not theirs.
func (s *Server) authorizeDevice(w http.ResponseWriter, r *http.Request, id string) *core.Device {
	device, err := s.st.GetDevice(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return nil
	}
	principal := requestPrincipal(r)
	if device == nil || (principal.IsMember() && device.OwnerAccountID != principal.Account.ID) {
		writeNotVisible(w, "device")
		return nil
	}
	return device
}

// handleDeviceReports lists what the hub holds of each device's data.
func (s *Server) handleDeviceReports(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.linkHub == nil {
		serviceUnavailable(w, "device pairing")
		return
	}
	deviceID := strings.TrimSpace(r.URL.Query().Get("device_id"))
	principal := requestPrincipal(r)
	if deviceID != "" && s.authorizeDevice(w, r, deviceID) == nil {
		return
	}
	collections, err := s.st.ListDeviceCollections(r.Context(), deviceID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if principal.IsMember() && deviceID == "" {
		owned, err := s.visibleDevices(r.Context(), principal)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		mine := make(map[string]bool, len(owned))
		for _, device := range owned {
			mine[device.ID] = true
		}
		filtered := collections[:0]
		for _, collection := range collections {
			if mine[collection.DeviceID] {
				filtered = append(filtered, collection)
			}
		}
		collections = filtered
	}
	if collections == nil {
		collections = []core.DeviceCollection{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"collections": collections})
}

// reportedResponse is the hub's copy of what an offline linked device's API
// last answered at path. Only reads have one, and only a device that is not
// connected is answered from it: a connected device answers for itself.
func (s *Server) reportedResponse(ctx context.Context, deviceID, method, path string) ([]byte, time.Time, bool) {
	if s.linkHub == nil || method != http.MethodGet {
		return nil, time.Time{}, false
	}
	if s.deviceOnline(ctx, deviceID) {
		return nil, time.Time{}, false
	}
	payload, at, ok, err := s.st.DeviceReportedResponse(ctx, deviceID, path)
	if err != nil {
		s.log.Warn("read device report failed", "device", deviceID, "path", path, "err", err)
		return nil, time.Time{}, false
	}
	return payload, at, ok
}

func (s *Server) handleDevicesList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.linkHub == nil {
		serviceUnavailable(w, "device pairing")
		return
	}
	devices, err := s.visibleDevices(r.Context(), requestPrincipal(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	latest := s.devices.lastReports(r.Context())
	passive := s.passiveDevices(r.Context())
	views := make([]deviceView, 0, len(devices))
	for _, device := range devices {
		view := deviceView{Device: device}
		if link, ok := passive[device.ID]; ok {
			view.LinkMode, view.Passive = core.DeviceLinkPassive, &link
		}
		if at, ok := latest[device.ID]; ok {
			view.ReportedAt = &at
		}
		if connection, ok := s.linkHub.Connection(device.ID); ok {
			view.Online, view.ConnectedSince, view.RemoteAddr = true, &connection.Since, connection.RemoteAddr
		}
		views = append(views, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": views})
}

func (s *Server) handleDeviceRename(w http.ResponseWriter, r *http.Request) {
	if s.linkHub == nil {
		serviceUnavailable(w, "device pairing")
		return
	}
	var req struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	req.ID, req.Name = strings.TrimSpace(req.ID), strings.TrimSpace(req.Name)
	if req.ID == "" || req.Name == "" || len(req.Name) > 120 {
		writeErr(w, http.StatusBadRequest, "id and a name of at most 120 characters are required")
		return
	}
	if s.authorizeDevice(w, r, req.ID) == nil {
		return
	}
	if err := s.st.RenameDevice(r.Context(), req.ID, req.Name); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w)
}

// handleDeviceOwner hands a device to an account, or with an empty
// account_id back to administrators only. Members cannot reach it.
func (s *Server) handleDeviceOwner(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if s.st == nil {
		serviceUnavailable(w, "device pairing")
		return
	}
	var req struct {
		ID        string `json:"id"`
		AccountID string `json:"account_id"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	req.ID, req.AccountID = strings.TrimSpace(req.ID), strings.TrimSpace(req.AccountID)
	if device, err := s.st.GetDevice(r.Context(), req.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	} else if device == nil {
		writeNotVisible(w, "device")
		return
	}
	if req.AccountID != "" {
		account, err := s.st.GetAccount(r.Context(), req.AccountID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if account == nil {
			writeErr(w, http.StatusNotFound, "account not found")
			return
		}
	}
	if err := s.st.SetDeviceOwner(r.Context(), req.ID, req.AccountID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w)
}

func (s *Server) handleDeviceDelete(w http.ResponseWriter, r *http.Request) {
	if s.linkHub == nil {
		serviceUnavailable(w, "device pairing")
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id is required")
		return
	}
	if requestPrincipal(r).IsMember() && s.authorizeDevice(w, r, id) == nil {
		return
	}
	if err := s.devices.Remove(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w)
}

type pairingCodeResponse struct {
	Code        string    `json:"code"`
	ExpiresAt   time.Time `json:"expires_at"`
	HubURL      string    `json:"hub_url"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	JoinToken   string    `json:"join_token"`
	Command     string    `json:"command"`
	Warning     string    `json:"warning,omitempty"`
}

func (s *Server) handleDevicePairingCode(w http.ResponseWriter, r *http.Request) {
	if s.linkHub == nil {
		serviceUnavailable(w, "device pairing")
		return
	}
	var req struct {
		Name string `json:"name"`
		// HubURL overrides the address devices dial, for a tunnel or proxy
		// set up for this one device. Pin says that address still presents
		// the hub's own certificate.
		HubURL string `json:"hub_url"`
		Pin    *bool  `json:"pin"`
	}
	if r.ContentLength != 0 && !decodeJSONInto(w, r, &req) {
		return
	}
	address, err := s.hubJoinAddress(req.HubURL, req.Pin)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// The device will belong to whoever asked for the code: a signed-in
	// account's namespace, or nobody (administrators only) for the bridge
	// token and the loopback administrator.
	code, err := s.st.CreateOwnedDevicePairingCode(r.Context(), req.Name, requestPrincipal(r).OwnerAccountID())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	token := linkpkg.JoinToken{HubURL: address.url, Code: code.Code, Fingerprint: address.fingerprint}.String()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, pairingCodeResponse{
		Code: code.Code, ExpiresAt: code.ExpiresAt, HubURL: address.url, Fingerprint: address.fingerprint,
		JoinToken: token, Command: "amux join " + token, Warning: address.warning,
	})
}

type hubAddress struct {
	url         string
	fingerprint string
	warning     string
}

// hubJoinAddress decides what a join token tells a device to dial, and
// whether to pin the hub's own certificate there.
func (s *Server) hubJoinAddress(override string, pin *bool) (hubAddress, error) {
	hub := s.cfg.Hub
	var raw string
	var pinned bool
	switch {
	case strings.TrimSpace(override) != "":
		raw, pinned = override, pin != nil && *pin
	case s.frontMember.Load() != nil:
		// The primary machine of a front door is reached at the server's
		// address, whose certificate is an ordinary public one.
		raw = s.frontMember.Load().cfg.HubURL
	case hub.PublicURL != "":
		raw, pinned = hub.PublicURL, hub.PinCertificate
	case hub.Addr != "":
		scheme := "https"
		if hub.TLS == config.HubTLSOff {
			scheme = "http"
		}
		raw, pinned = scheme+"://"+reachableAddr(hub.Addr), hub.TLS == config.HubTLSAuto
	default:
		raw = "http://" + reachableAddr(s.cfg.Server.Addr)
	}
	if pin != nil && strings.TrimSpace(override) == "" && s.frontMember.Load() == nil {
		pinned = *pin
	}
	address, err := linkpkg.NormalizeHubURL(raw)
	if err != nil {
		return hubAddress{}, err
	}
	out := hubAddress{url: address}
	parsed, _ := url.Parse(address)
	loopback := isLoopbackHost(parsed.Hostname())
	if pinned {
		if parsed.Scheme != "https" {
			return hubAddress{}, errors.New("a pinned certificate needs an https:// hub address")
		}
		_, fingerprint, err := s.hubCertificate()
		if err != nil {
			return hubAddress{}, err
		}
		out.fingerprint = fingerprint
	}
	switch {
	case loopback:
		out.warning = "This address only works on this machine. Set [hub] addr or public_url so other machines can reach the hub."
	case parsed.Scheme == "http":
		out.warning = "Devices send their token unencrypted over http. Use this address only on a network you trust."
	}
	return out, nil
}

// reachableAddr replaces a listen-on-everything host with this machine's
// outbound address, which is the best guess at what another machine dials.
func reachableAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = outboundIP()
	}
	return net.JoinHostPort(host, port)
}

// outboundIP guesses the address other machines reach this one at. Interface
// addresses come first: asking the routing table, as the fallback does, names
// a VPN or proxy tunnel when one holds the default route, and nothing outside
// this machine can dial that.
func outboundIP() string {
	interfaces, _ := net.Interfaces()
	for _, candidate := range interfaces {
		if candidate.Flags&net.FlagUp == 0 || candidate.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addrs, _ := candidate.Addrs()
		for _, addr := range addrs {
			network, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			if ip := network.IP.To4(); ip != nil && ip.IsGlobalUnicast() && !benchmarkNet.Contains(ip) {
				return ip.String()
			}
		}
	}
	// A UDP "connection" sends nothing; it only asks the routing table which
	// local address faces the outside.
	conn, err := net.Dial("udp", "192.0.2.1:9")
	if err != nil {
		return "127.0.0.1"
	}
	defer conn.Close()
	if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		return addr.IP.String()
	}
	return "127.0.0.1"
}

// benchmarkNet is 198.18.0.0/15, which proxy tunnels use for made-up
// addresses.
var benchmarkNet = &net.IPNet{IP: net.IPv4(198, 18, 0, 0), Mask: net.CIDRMask(15, 32)}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) linkStateDir() (string, error) {
	return linkpkg.StateDir(s.cfg.Hub.StateDir)
}

// hubCertificate returns the certificate devices see: the configured files,
// or the hub's own, created on first use.
func (s *Server) hubCertificate() (tls.Certificate, string, error) {
	if s.cfg.Hub.TLS == config.HubTLSFiles {
		cert, err := tls.LoadX509KeyPair(s.cfg.Hub.CertFile, s.cfg.Hub.KeyFile)
		if err != nil {
			return tls.Certificate{}, "", fmt.Errorf("read hub certificate: %w", err)
		}
		return cert, linkpkg.Fingerprint(cert.Certificate[0]), nil
	}
	dir, err := s.linkStateDir()
	if err != nil {
		return tls.Certificate{}, "", err
	}
	return linkpkg.LoadOrCreateCertificate(dir)
}

// startHubListener opens the device-only listener when [hub] addr is set. It
// fails loudly: a hub nobody can reach should not start as if it were fine.
func (s *Server) startHubListener(ctx context.Context) error {
	if s.cfg.Hub.Addr == "" {
		return nil
	}
	if s.linkHub == nil {
		return errors.New("hub.addr is set but there is no database to keep paired devices in")
	}
	listener, err := net.Listen("tcp", s.cfg.Hub.Addr)
	if err != nil {
		return fmt.Errorf("hub.addr: %w", err)
	}
	s.hubLocal = s.hubListenerHandler()
	server := &http.Server{Handler: s.frontWrap(s.hubLocal), ReadHeaderTimeout: 15 * time.Second}
	secure := s.cfg.Hub.TLS != config.HubTLSOff
	if secure {
		if _, _, err := s.hubCertificate(); err != nil {
			_ = listener.Close()
			return err
		}
		// The device connection is a WebSocket, which needs HTTP/1.1. The
		// certificate is read per handshake: a standby hub replaces it with
		// the primary's while running.
		server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"},
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
				cert, _, err := s.hubCertificate()
				return &cert, err
			}}
	}
	go func() {
		<-ctx.Done()
		_ = server.Close()
		s.linkHub.Close()
	}()
	go func() {
		var err error
		if secure {
			err = server.ServeTLS(listener, "", "")
		} else {
			err = server.Serve(listener)
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.log.Error("hub listener stopped", "addr", s.cfg.Hub.Addr, "err", err)
		}
	}()
	s.log.Info("hub listening for devices", "addr", s.cfg.Hub.Addr, "tls", s.cfg.Hub.TLS)
	return nil
}

// nodeLink is this machine's membership of a hub.
type nodeLink struct {
	server *Server
	mu     sync.Mutex
	ctx    context.Context
	client *linkpkg.Client
	cancel context.CancelFunc
	// reportInterval overrides how often the node looks for changes to
	// report; zero is the default.
	reportInterval time.Duration
	// uid is this machine's UID, read from the state directory when the
	// server starts; empty before that, as in tests that never run it.
	uid string
	// pathsStarted is set once the remote Manager knows this machine's
	// own paths (startMachinePaths).
	pathsStarted bool
	// passive listens for a hub that dials this machine (passive link),
	// once it was told to; nil before.
	passive *linkpkg.PassiveNode
}

// machineUID is this machine's UID, or "" when the server has not started.
func (n *nodeLink) machineUID() string {
	if n == nil {
		return ""
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.uid
}

// loadMachineUID reads this machine's UID, creating it on first run. A
// machine without one still works; it is only never merged with another
// entry for the same computer.
func (n *nodeLink) loadMachineUID() {
	uid, err := linkpkg.LoadOrCreateMachineUID(n.server.cfg.Hub.StateDir)
	if err != nil {
		n.server.log.Warn("machine UID unavailable", "err", err)
		return
	}
	n.mu.Lock()
	n.uid = uid
	n.mu.Unlock()
}

func (n *nodeLink) statePath() (string, error) {
	return linkpkg.StatePath(n.server.cfg.Hub.StateDir)
}

// run starts the connection kept in the membership file, if there is one,
// and stops it when ctx ends.
func (n *nodeLink) run(ctx context.Context) {
	n.loadMachineUID()
	n.startMachinePaths(ctx)
	n.mu.Lock()
	n.ctx = ctx
	n.mu.Unlock()
	path, err := n.statePath()
	if err != nil {
		return
	}
	state, ok, err := linkpkg.LoadState(path)
	if err != nil {
		n.server.log.Warn("hub membership could not be read", "path", path, "err", err)
		return
	}
	if ok {
		n.start(state)
	}
	n.openPassive()
}

func (n *nodeLink) start(state linkpkg.State) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.cancel != nil {
		n.cancel()
	}
	parent := n.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	s := n.server
	token := ""
	if s.cfg.Bridge.Enabled {
		token = s.cfg.Bridge.Token
	}
	info := linkpkg.LocalDeviceInfo(state.Name, s.version)
	info.MachineUID = n.uid
	client := &linkpkg.Client{
		State: state, Info: info,
		Handler: linkpkg.LocalAPIHandler(linkpkg.LoopbackAddr(s.cfg.Server.Addr), token), Log: s.log,
		ReportInterval: n.reportInterval,
	}
	if state.Via != "" {
		// A backup hub's follower reaches it over SSH (hub_backup.go).
		client.Dial = s.sshLinkDialer(state.Via)
	}
	n.client, n.cancel = client, cancel
	go func() { _ = client.Run(ctx) }()
}

func (n *nodeLink) stop() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.cancel != nil {
		n.cancel()
	}
	n.client, n.cancel = nil, nil
}

// startingUplink returns this machine's link to its hub while the link is
// still coming up after the server started: it is not connected and began
// less than reconnectGrace ago. A link that stays down past that is offline, and
// requests fail at once again.
func (n *nodeLink) startingUplink() *linkpkg.Client {
	n.mu.Lock()
	client := n.client
	n.mu.Unlock()
	if client == nil || client.Connected() {
		return nil
	}
	started := client.StartedAt()
	if started.IsZero() || time.Since(started) > reconnectGrace {
		return nil
	}
	return client
}

// uplink is the client for requests up this machine's link, or nil without
// one.
func (n *nodeLink) uplink() *http.Client {
	n.mu.Lock()
	client, passive := n.client, n.passive
	n.mu.Unlock()
	if client == nil {
		if passive != nil && passive.Status().Paired {
			// A machine is linked one way at a time: the hub that dials
			// it carries its uplink.
			return passive.Uplink()
		}
		return nil
	}
	return client.Uplink()
}

func (n *nodeLink) status() (linkpkg.ClientStatus, bool) {
	n.mu.Lock()
	client := n.client
	n.mu.Unlock()
	if client == nil {
		return linkpkg.ClientStatus{}, false
	}
	return client.Status(), true
}

type linkStatusResponse struct {
	Joined bool `json:"joined"`
	linkpkg.ClientStatus
	// Passive is this machine listening for a hub that dials it, when it
	// was told to.
	Passive *linkpkg.PassiveStatus `json:"passive,omitempty"`
}

func (s *Server) handleLinkStatus(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	status, joined := s.node.status()
	writeJSON(w, http.StatusOK, linkStatusResponse{Joined: joined, ClientStatus: status, Passive: s.node.passiveStatus()})
}

// handleLinkJoin makes this machine a device of a hub. Whoever runs that hub
// can then use this machine's AgentMux as its administrator does, so the
// route is the administrator's alone.
func (s *Server) handleLinkJoin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token   string `json:"token"`
		Name    string `json:"name"`
		Replace bool   `json:"replace"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	join, err := linkpkg.ParseJoinToken(req.Token)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	path, err := s.node.statePath()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if existing, ok, _ := linkpkg.LoadState(path); ok && !req.Replace {
		writeErr(w, http.StatusConflict, "this machine already belongs to the hub at "+existing.HubURL+"; leave it first")
		return
	}
	// A machine is linked one way at a time.
	if s.node.passiveActive() {
		writeErr(w, http.StatusConflict, "this machine listens for a hub that dials it (passive link); stop that first (amux leave --passive)")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	info := linkpkg.LocalDeviceInfo(req.Name, s.version)
	info.MachineUID = s.node.machineUID()
	state, err := linkpkg.Pair(ctx, join, info)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if err := linkpkg.SaveState(path, state); err != nil {
		writeErr(w, http.StatusInternalServerError, "paired, but the membership could not be saved: "+err.Error())
		return
	}
	s.node.start(state)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hub_url": state.HubURL, "device_id": state.DeviceID, "name": state.Name})
}

// handleLinkLeave disconnects from the hub and forgets it. The hub keeps the
// device in its list, offline, until someone removes it there.
func (s *Server) handleLinkLeave(w http.ResponseWriter, _ *http.Request) {
	path, err := s.node.statePath()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.node.stop()
	if err := linkpkg.RemoveState(path); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w)
}
