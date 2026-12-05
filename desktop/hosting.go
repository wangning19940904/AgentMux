//go:build desktop
// +build desktop

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/wangning19940904/AgentMux/config"
	"github.com/wangning19940904/AgentMux/internal/desktophost"
	"github.com/wangning19940904/AgentMux/internal/keepawake"
	linkpkg "github.com/wangning19940904/AgentMux/link"
)

// Where AgentMux runs for this app: on this machine (local) or on the
// central server (hosted). See internal/desktophost.
//
// The choice is made at first start and can be changed at any time. Local
// mode runs the daemon in this process as before. Hosted mode stops it and
// sends the Console's /api calls to the server, where the person signs in
// with an account registered there.

// HostingStatus is what the Console shows about the choice.
type HostingStatus struct {
	// Mode is "local", "hosted", or "" before the first choice.
	Mode string `json:"mode"`
	// HostedURL is the server hosted mode uses.
	HostedURL string `json:"hosted_url"`
	// LocalRunning says AgentMux is running on this machine.
	LocalRunning bool `json:"local_running"`
	// Error explains a hosted server address that cannot be used.
	Error string `json:"error,omitempty"`
}

type desktopHosting struct {
	mu        sync.Mutex
	statePath string
	state     desktophost.State
	// hostedProxy is nil when the hosted address is unusable.
	hostedProxy *httputil.ReverseProxy
	hostedURL   string
	hostedError string

	// The local daemon, while it runs.
	backendCancel context.CancelFunc
	backendDone   chan struct{}
}

func desktopSettingsDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "agentmux"), nil
}

// desktopUsedBefore reports whether this machine already ran AgentMux
// locally, so an update keeps local mode without asking.
func desktopUsedBefore(cfg *config.Config) bool {
	if _, _, err := config.ResolvePath(""); err == nil {
		return true
	}
	if dir, err := desktopSettingsDir(); err == nil {
		if _, err := os.Stat(filepath.Join(dir, launchAtLoginPreferenceFile)); err == nil {
			return true
		}
	}
	if dir, err := linkpkg.StateDir(cfg.Hub.StateDir); err == nil {
		if _, err := os.Stat(filepath.Join(dir, "device-account.json")); err == nil {
			return true
		}
	}
	return false
}

// loadHosting reads the saved choice. Without one, a machine that ran
// AgentMux before stays local; a new one asks.
func (a *App) loadHosting(log *slog.Logger, usedBefore bool) {
	h := &a.hosting
	h.mu.Lock()
	defer h.mu.Unlock()
	dir, err := desktopSettingsDir()
	if err != nil {
		log.Warn("locate desktop settings", "err", err)
		dir = os.TempDir()
	}
	h.statePath = filepath.Join(dir, desktophost.StateFile)
	state, exists, err := desktophost.LoadState(h.statePath)
	if err != nil {
		log.Warn("read hosting choice; asking again", "err", err)
	}
	if !exists && usedBefore {
		state.Mode = desktophost.ModeLocal
	}
	h.state = state
	a.prepareHostedLocked(log, dir)
	a.hostingMode.Store(state.Mode)
}

// prepareHostedLocked builds the proxy to the hosted server.
func (a *App) prepareHostedLocked(log *slog.Logger, dir string) {
	h := &a.hosting
	h.hostedProxy, h.hostedURL, h.hostedError = nil, "", ""
	server, err := desktophost.HostedURL(h.state)
	if err != nil {
		h.hostedError = err.Error()
		log.Warn("hosted AgentMux address", "err", err)
		return
	}
	h.hostedURL = server.String()
	jar, err := desktophost.OpenSessionJar(filepath.Join(dir, desktophost.SessionFile), server)
	if err != nil {
		log.Warn("read hosted session; signing in again", "err", err)
	}
	h.hostedProxy = desktophost.NewHostedProxy(server, jar, func(response http.ResponseWriter, _ *http.Request, err error) {
		log.Warn("hosted AgentMux unreachable", "server", server.String(), "err", err)
		http.Error(response, "hosted AgentMux at "+server.Host+" cannot be reached", http.StatusBadGateway)
	})
}

func (a *App) currentHostingMode() desktophost.Mode {
	mode, _ := a.hostingMode.Load().(desktophost.Mode)
	return mode
}

// serveHostingAPI answers an /api call for the current mode.
func (a *App) serveHostingAPI(response http.ResponseWriter, request *http.Request) {
	switch a.currentHostingMode() {
	case desktophost.ModeLocal:
		// This middleware is the native trust boundary. Every request
		// carries the desktop marker, so the daemon answers as the
		// account this machine is signed in to (server/device_account.go).
		request.Header.Set("X-AgentMux-Desktop", "1")
		if isDesktopObservationSessionPath(request.URL.Path) {
			if request.Header.Get("Origin") == "" {
				request.Header.Set("Origin", "wails://wails.localhost")
			}
		}
		a.apiProxy.ServeHTTP(response, request)
	case desktophost.ModeHosted:
		if isKeepAwakePath(request.URL.Path) {
			// Keep-awake acts on this Mac, which the central server cannot.
			a.keepAwakeAPI.ServeHTTP(response, request)
			return
		}
		a.hosting.mu.Lock()
		proxy, problem := a.hosting.hostedProxy, a.hosting.hostedError
		a.hosting.mu.Unlock()
		if proxy == nil {
			http.Error(response, problem, http.StatusBadGateway)
			return
		}
		proxy.ServeHTTP(response, request)
	default:
		http.Error(response, "choose where AgentMux runs first", http.StatusConflict)
	}
}

func isKeepAwakePath(path string) bool {
	return path == keepawake.Path || strings.HasPrefix(path, keepawake.Path+"/")
}

// GetHosting tells the Console where AgentMux runs.
func (a *App) GetHosting() HostingStatus {
	h := &a.hosting
	h.mu.Lock()
	defer h.mu.Unlock()
	return HostingStatus{
		Mode:         string(h.state.Mode),
		HostedURL:    h.hostedURL,
		LocalRunning: h.backendCancel != nil,
		Error:        h.hostedError,
	}
}

// SetHosting saves where AgentMux runs and switches to it: hosted mode stops
// AgentMux on this machine, local mode starts it. The Console reloads after.
func (a *App) SetHosting(raw string) (HostingStatus, error) {
	mode, err := desktophost.ParseMode(raw)
	if err != nil {
		return a.GetHosting(), err
	}
	h := &a.hosting
	h.mu.Lock()
	if mode == desktophost.ModeHosted && h.hostedProxy == nil {
		problem := h.hostedError
		h.mu.Unlock()
		return a.GetHosting(), fmt.Errorf("hosted AgentMux is unavailable: %s", problem)
	}
	next := h.state
	next.Mode = mode
	if err := desktophost.SaveState(h.statePath, next); err != nil {
		h.mu.Unlock()
		return a.GetHosting(), fmt.Errorf("save hosting choice: %w", err)
	}
	h.state = next
	a.hostingMode.Store(mode)
	h.mu.Unlock()

	if a.log != nil {
		a.log.Info("hosting mode changed", "mode", mode)
	}
	if mode == desktophost.ModeLocal {
		// The local daemon owns keep-awake again; release the app's own.
		a.keepAwake.Stop()
		a.startLocalBackend()
	} else {
		a.stopLocalBackend()
	}
	return a.GetHosting(), nil
}

// startLocalBackend runs AgentMux on this machine unless it already runs. A
// daemon that is still stopping is waited for first, so two never share the
// database and port.
func (a *App) startLocalBackend() {
	h := &a.hosting
	h.mu.Lock()
	if h.backendCancel != nil || a.ctx == nil || a.ctx.Err() != nil {
		h.mu.Unlock()
		return
	}
	previous := h.backendDone
	ctx, cancel := context.WithCancel(a.ctx)
	done := make(chan struct{})
	h.backendCancel, h.backendDone = cancel, done
	h.mu.Unlock()

	go func() {
		defer close(done)
		if previous != nil {
			select {
			case <-previous:
			case <-ctx.Done():
				return
			}
		}
		a.runDesktopBackend(ctx, a.log, a.localConfig)
	}()
}

// stopLocalBackend stops AgentMux on this machine; it finishes in the
// background.
func (a *App) stopLocalBackend() {
	h := &a.hosting
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.backendCancel == nil {
		return
	}
	h.backendCancel()
	h.backendCancel = nil
}
