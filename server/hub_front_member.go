package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/config"
	"github.com/wangning19940904/AgentMux/hubha"
	linkpkg "github.com/wangning19940904/AgentMux/link"
	mailerpkg "github.com/wangning19940904/AgentMux/mailer"
	"github.com/wangning19940904/AgentMux/store"
)

// The machine's half of a front door pair (hub_front.go has the server's):
// this machine is a hub whose lease the server grants. It keeps a connection
// open to the server, on which the server reaches this hub's listener (the
// public requests it passes on), its lease and its change feed. While it is
// the standby it copies the server over its ordinary link.
//
//	POST   /api/v1/hub/front/member — from the server over the link: take part
//	DELETE /api/v1/hub/front/member — from the server: stop
//	GET    /api/v1/hub/front/member — this machine's part

const (
	frontMemberPath = "/api/v1/hub/front/member"
	frontMemberFile = "hub-front-member.json"
	// frontClientIPHeader is the header the server's tunnel sets to the
	// visitor's address; requests from the front link carry it.
	frontClientIPHeader = "CF-Connecting-IP"
)

// frontMemberConfig is what the server tells the machine.
type frontMemberConfig struct {
	HubURL       string        `json:"hub_url"`
	Credential   string        `json:"credential"`
	LeaseSecret  string        `json:"lease_secret"`
	PeerDeviceID string        `json:"peer_device_id"`
	MachineID    string        `json:"machine_id"`
	Settings     frontSettings `json:"settings"`
	Since        time.Time     `json:"since"`
}

type hubFrontMember struct {
	cfg    frontMemberConfig
	client *linkpkg.Client
	cancel context.CancelFunc
	mailer mailerpkg.Sender
}

type frontClientIPKey struct{}

// frontStopPath is where the server tells the machine, over its front link,
// that the pair ends.
const frontStopPath = "/front/v1/stop"

func frontSecretOK(r *http.Request, secret string) bool {
	token, _ := strings.CutPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
	return secret != "" && subtle.ConstantTimeCompare([]byte(token), []byte(secret)) == 1
}

func (s *Server) frontMemberStatePath() (string, error) {
	dir, err := s.linkStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, frontMemberFile), nil
}

func (s *Server) loadFrontMemberConfig() (frontMemberConfig, bool, error) {
	path, err := s.frontMemberStatePath()
	if err != nil {
		return frontMemberConfig{}, false, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return frontMemberConfig{}, false, nil
	}
	if err != nil {
		return frontMemberConfig{}, false, err
	}
	var cfg frontMemberConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return frontMemberConfig{}, false, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, true, nil
}

// frontMemberBlocker says why this machine cannot be a front door's primary.
func (s *Server) frontMemberBlocker() string {
	switch {
	case s.st == nil || !s.st.IsPostgres():
		return "this machine needs PostgreSQL to be a hub"
	case s.linkHub == nil:
		return "this machine cannot keep hub data"
	}
	if secret, _ := s.hubLeaseSecret(); secret != "" {
		return "this machine is a hub behind a relay ([hub] lease_secret); retire that hub first"
	}
	if _, paired, _ := s.loadHubPair(); paired {
		return "this machine is part of a backup hub pair; stop that first"
	}
	if s.front.Load() != nil {
		return "this machine is itself a front door"
	}
	if _, joined := s.node.status(); !joined {
		return "this machine is not linked to the server"
	}
	return ""
}

func (s *Server) handleFrontMemberStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	out := map[string]any{"active": false}
	if m := s.frontMember.Load(); m != nil {
		status := m.client.Status()
		out = map[string]any{"active": true, "hub_url": m.cfg.HubURL, "connected": status.Connected, "since": m.cfg.Since}
	} else {
		out["reason"] = s.frontMemberBlocker()
	}
	writeJSON(w, http.StatusOK, out)
}

// handleFrontMemberStart takes part in the server's front door. Only the
// hub this machine is linked to asks.
func (s *Server) handleFrontMemberStart(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if r.Header.Get("X-AgentMux-Hub-Link") != "1" {
		writeErr(w, http.StatusForbidden, "only the hub this machine is linked to sets this up")
		return
	}
	var cfg frontMemberConfig
	if !decodeJSONInto(w, r, &cfg) {
		return
	}
	if cfg.HubURL == "" || cfg.Credential == "" || cfg.LeaseSecret == "" || cfg.PeerDeviceID == "" {
		writeErr(w, http.StatusBadRequest, "incomplete front door setup")
		return
	}
	s.frontMu.Lock()
	defer s.frontMu.Unlock()
	if s.frontMember.Load() != nil {
		s.stopFrontMember()
	}
	if reason := s.frontMemberBlocker(); reason != "" {
		writeErr(w, http.StatusConflict, reason)
		return
	}
	cfg.Since = time.Now().UTC()
	// Whatever hub data this machine held is replaced by the server's: it
	// starts as a standby with nothing copied, so the front door never
	// makes it the primary before it holds the server's data.
	state, err := s.st.HubReplication(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.st.SetHubRole(r.Context(), store.HubRoleStandby, state.Epoch); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	path, err := s.frontMemberStatePath()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := writePrivateJSON(path, cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.startFrontMember(cfg); err != nil {
		_ = os.Remove(path)
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleFrontMemberStop leaves the server's front door. This machine keeps
// its copy of hub data but no longer serves it.
func (s *Server) handleFrontMemberStop(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	s.leaveFront(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// leaveFront ends this machine's part and forgets it.
func (s *Server) leaveFront(ctx context.Context) {
	s.frontMu.Lock()
	defer s.frontMu.Unlock()
	if s.frontMember.Load() == nil {
		return
	}
	s.stopFrontMember()
	// Back to a plain node of the server: the server keeps the accounts and
	// devices, so the copy here would only go stale.
	if err := s.st.ClearHubData(ctx); err != nil {
		s.log.Warn("clear this machine's copy of hub data", "err", err)
	}
	if path, err := s.frontMemberStatePath(); err == nil {
		_ = os.Remove(path)
	}
	s.log.Info("this machine no longer takes part in the hub front door")
}

// startFrontMember runs this machine's part: its lease controller and its
// connection to the server.
func (s *Server) startFrontMember(cfg frontMemberConfig) error {
	s.haMu.Lock()
	parent := s.haCtx
	s.haMu.Unlock()
	if parent == nil {
		return errors.New("the server is not running yet")
	}
	ha := s.newFrontStandby(cfg.LeaseSecret, s.node.uplink, nil)
	s.installHA(ha)
	if err := s.startHA(ha); err != nil {
		s.uninstallHA()
		return err
	}
	ctx, cancel := context.WithCancel(parent)
	m := &hubFrontMember{cfg: cfg, cancel: cancel}
	if cfg.Settings.Mail.Enabled() {
		m.mailer = mailerpkg.New(cfg.Settings.Mail)
	}
	info := linkpkg.LocalDeviceInfo(s.machineName(), s.version)
	m.client = &linkpkg.Client{
		State:       linkpkg.State{HubURL: cfg.HubURL, DeviceID: cfg.MachineID, Token: cfg.Credential},
		Info:        info,
		Handler:     s.frontMemberHandler(ha, cfg),
		Log:         s.log,
		Reports:     []linkpkg.Report{},
		ConnectPath: frontLinkPath,
	}
	s.frontMember.Store(m)
	go func() {
		if err := m.client.Run(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("hub front door connection stopped", "err", err)
		}
	}()
	s.log.Info("this machine takes part in the hub front door", "server", cfg.HubURL)
	return nil
}

func (s *Server) stopFrontMember() {
	m := s.frontMember.Swap(nil)
	if m == nil {
		return
	}
	m.cancel()
	s.uninstallHA()
}

// frontMemberHandler answers the server on the front link: its lease calls,
// its follower's requests (as the device the server is in hub data), and
// the public requests it passes on, as this hub's listener would with the
// client API and the Console on.
func (s *Server) frontMemberHandler(ha *hubStandby, cfg frontMemberConfig) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+hubha.LeasePath, ha.controller.ServeLease)
	// The server ends the pair. Leaving closes this very connection, so it
	// answers first.
	mux.HandleFunc("POST "+frontStopPath, func(w http.ResponseWriter, r *http.Request) {
		if !frontSecretOK(r, cfg.LeaseSecret) {
			writeErr(w, http.StatusUnauthorized, "wrong secret")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		go func() {
			// Let the answer reach the server before the connection closes.
			time.Sleep(500 * time.Millisecond)
			s.leaveFront(context.Background())
		}()
	})
	uplink := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler := s.hubUplink
		if handler == nil {
			http.NotFound(w, r)
			return
		}
		handler.ServeHTTP(w, r.WithContext(linkpkg.WithDeviceID(r.Context(), cfg.PeerDeviceID)))
	})
	// The server's follower and, while it is the standby, its account
	// operations: the same two uplink routes any standby uses.
	mux.Handle(hubha.FeedPrefix, uplink)
	mux.Handle("POST "+accountsUplinkPath, uplink)
	public := http.NewServeMux()
	s.linkHub.Register(public)
	public.Handle("/api/v1/", s.hubClientAPI(s.withAuth(s.mux)))
	pages := http.NewServeMux()
	s.registerWeb(pages, true)
	public.Handle("/", pages)
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		public.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), frontClientIPKey{}, frontClientIPHeader)))
	}))
	return mux
}

// resumeFrontMember starts this machine's part kept from before a restart.
func (s *Server) resumeFrontMember() {
	cfg, ok, err := s.loadFrontMemberConfig()
	if err != nil {
		s.log.Error("hub front door: this machine's record could not be read", "err", err)
		return
	}
	if !ok {
		return
	}
	if s.ha() != nil {
		s.log.Error("hub front door: this machine also has a relay or a backup pair set up; its front door part is not resumed")
		return
	}
	if err := s.startFrontMember(cfg); err != nil {
		s.log.Error("hub front door: this machine's part did not start", "err", err)
	}
}

// frontSettingsInUse are the server's settings this machine serves sign-in
// and mail with, or nil when it takes part in no front door.
func (s *Server) frontSettingsInUse() *frontSettings {
	if m := s.frontMember.Load(); m != nil {
		return &m.cfg.Settings
	}
	return nil
}

// googleAuth is the Google sign-in client: this machine's own, or, on a front
// door's primary machine without one, the server's.
func (s *Server) googleAuth() config.GoogleAuthConfig {
	if s.cfg != nil && s.cfg.Auth.Google.Enabled() {
		return s.cfg.Auth.Google
	}
	if settings := s.frontSettingsInUse(); settings != nil && settings.Google.Enabled() {
		return settings.Google
	}
	if s.cfg != nil {
		return s.cfg.Auth.Google
	}
	return config.GoogleAuthConfig{}
}

// publicConsoleURL is where people open the Console: this machine's own
// setting or, on a front door's primary machine, the server's address.
func (s *Server) publicConsoleURL() string {
	if s.cfg != nil && strings.TrimSpace(s.cfg.Server.ConsoleURL) != "" {
		return s.cfg.Server.ConsoleURL
	}
	if settings := s.frontSettingsInUse(); settings != nil {
		return settings.ConsoleURL
	}
	return ""
}

// mailSender sends account mail: this machine's own server, or the front
// door server's.
func (s *Server) mailSender() mailerpkg.Sender {
	if s.mailer != nil {
		return s.mailer
	}
	if m := s.frontMember.Load(); m != nil && m.mailer != nil {
		return m.mailer
	}
	return nil
}
