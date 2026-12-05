//go:build desktop

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/config"
	"github.com/wangning19940904/AgentMux/internal/desktophost"
	"github.com/wangning19940904/AgentMux/internal/keepawake"
	"github.com/wangning19940904/AgentMux/store"
)

func TestDesktopAssetMiddlewareProxiesAPIOnSameOrigin(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v1/status" {
			t.Fatalf("upstream path = %q", request.URL.Path)
		}
		if got := request.Header.Get("Authorization"); got != "Bearer admin-secret" {
			t.Fatalf("upstream authorization = %q", got)
		}
		_, _ = io.WriteString(response, `{"ok":true}`)
	}))
	defer upstream.Close()
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}

	app := newLocalTestApp()
	app.apiTarget.Store(target)
	app.setAPIToken("admin-secret")
	handler := app.assetServerMiddleware(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusTeapot)
	}))

	request := httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/status", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != `{"ok":true}` {
		t.Fatalf("proxied response = %d %q", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "http://wails.localhost/assets/index.js", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusTeapot {
		t.Fatalf("asset fallback status = %d", response.Code)
	}
}

func TestDesktopMacTitleBarIntegratesContentWithoutTitleText(t *testing.T) {
	options := agentMuxMacOptions(nil)
	if options == nil || options.TitleBar == nil {
		t.Fatal("macOS titlebar options are missing")
	}
	if !options.TitleBar.HideTitle || !options.TitleBar.FullSizeContent || !options.TitleBar.TitlebarAppearsTransparent {
		t.Fatalf("titlebar options = %+v", options.TitleBar)
	}
}

func TestDesktopAgentMuxLinkBringsTheWindowForward(t *testing.T) {
	shown := 0
	options := agentMuxMacOptions(func() { shown++ })
	options.OnUrlOpen("agentmux://auth/google?status=ok")
	options.OnUrlOpen("https://example.com/")
	if shown != 1 {
		t.Fatalf("window shown %d times, want once for the agentmux link only", shown)
	}
	agentMuxMacOptions(nil).OnUrlOpen("agentmux://auth/google")
}

func TestDesktopAssetMiddlewareMarksObservabilitySession(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-AgentMux-Desktop") != "1" {
			t.Fatalf("desktop marker = %q", request.Header.Get("X-AgentMux-Desktop"))
		}
		if request.Header.Get("Origin") != "wails://wails.localhost" {
			t.Fatalf("origin = %q", request.Header.Get("Origin"))
		}
		response.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}

	app := newLocalTestApp()
	app.apiTarget.Store(target)
	handler := app.assetServerMiddleware(http.NotFoundHandler())
	for _, path := range []string{
		"/api/v1/observability/session",
		"/api/v1/remote/proxy/host-id/observability/session",
	} {
		request := httptest.NewRequest(http.MethodPost, "http://wails.localhost"+path, nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusNoContent {
			t.Fatalf("%s status = %d", path, response.Code)
		}
	}
}

func TestDesktopAPITargetUsesLoopbackForWildcardListener(t *testing.T) {
	for _, addr := range []string{":9000", "0.0.0.0:9000", "[::]:9000"} {
		target := desktopAPITarget(addr)
		if target.String() != "http://127.0.0.1:9000" {
			t.Fatalf("desktopAPITarget(%q) = %q", addr, target)
		}
	}
}

func TestLocalWebUIURLFollowsConfiguredDesktopTarget(t *testing.T) {
	app := newLocalTestApp()
	app.setAPITarget("0.0.0.0:9123")
	if got := app.localWebUIURL(); got != "http://127.0.0.1:9123" {
		t.Fatalf("localWebUIURL() = %q", got)
	}
}

func TestLocalWebUIEntryCreatesBrowserSession(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/console/sessions" || r.Header.Get("Authorization") != "Bearer admin-secret" {
			t.Errorf("unexpected session request: %s %s", r.Method, r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"enter_url":"http://`+r.Host+`/console/enter?nonce=single-use"}`)
	}))
	defer upstream.Close()
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	app := newLocalTestApp()
	app.apiTarget.Store(target)
	app.setAPIToken("admin-secret")
	entry, err := app.localWebUIEntryURL(context.Background())
	if err != nil || entry != upstream.URL+"/console/enter?nonce=single-use" {
		t.Fatalf("browser entry = %q, %v", entry, err)
	}
}

func TestExternalBrowserURLOnlyAllowsWebLinks(t *testing.T) {
	got, err := externalBrowserURL(" https://auth.example.test/device?code=one ")
	if err != nil || got != "https://auth.example.test/device?code=one" {
		t.Fatalf("externalBrowserURL() = %q, %v", got, err)
	}
	for _, raw := range []string{"javascript:alert(1)", "file:///tmp/secret", "https:///missing-host"} {
		if _, err := externalBrowserURL(raw); err == nil {
			t.Fatalf("externalBrowserURL(%q) succeeded", raw)
		}
	}
}

func TestWaitForDesktopStoreRecoversAfterDependencyStarts(t *testing.T) {
	var attempts atomic.Int32
	want := &store.Store{}
	opener := func(context.Context, *config.Config) (*store.Store, error) {
		if attempts.Add(1) < 3 {
			return nil, errors.New("postgres is starting")
		}
		return want, nil
	}

	got, err := waitForDesktopStore(
		context.Background(),
		config.Default(),
		time.Millisecond,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		opener,
	)
	if err != nil {
		t.Fatal(err)
	}
	if got != want || attempts.Load() != 3 {
		t.Fatalf("store = %p, attempts = %d", got, attempts.Load())
	}
}

func TestWaitForDesktopStoreStopsWhenDesktopShutsDown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var attempts atomic.Int32
	opener := func(context.Context, *config.Config) (*store.Store, error) {
		attempts.Add(1)
		return nil, errors.New("postgres is unavailable")
	}

	got, err := waitForDesktopStore(ctx, config.Default(), time.Hour, nil, opener)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	if got != nil || attempts.Load() != 1 {
		t.Fatalf("store = %p, attempts = %d", got, attempts.Load())
	}
}

func TestDesktopDatabaseSetupFailureIsActionableAndNotRetriedAsStartup(t *testing.T) {
	app := newLocalTestApp()
	app.setAPITarget("127.0.0.1:1")
	app.databaseSetupError.Store("Homebrew installation needs administrator access")
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/auth/session", nil)
	app.assetServerMiddleware(http.NotFoundHandler()).ServeHTTP(response, request)
	if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "administrator access") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestDesktopDatabaseSetupRetriesBeforeReporting(t *testing.T) {
	calls := 0
	err := retryDatabaseSetup(context.Background(), nil, 4, time.Millisecond, func(context.Context) error {
		calls++
		if calls < 3 {
			return errors.New("Bootstrap failed: 5: Input/output error")
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}

	calls = 0
	err = retryDatabaseSetup(context.Background(), nil, 4, time.Millisecond, func(context.Context) error {
		calls++
		return errors.New("still down")
	})
	if err == nil || calls != 4 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}

	ctx, cancel := context.WithCancel(context.Background())
	calls = 0
	err = retryDatabaseSetup(ctx, nil, 4, time.Hour, func(context.Context) error {
		calls++
		cancel()
		return errors.New("still down")
	})
	if err == nil || calls != 1 {
		t.Fatalf("cancelled retry: err=%v calls=%d", err, calls)
	}
}

func TestDesktopDatabaseSetupMessageSaysHowToStartPostgres(t *testing.T) {
	err := errors.New("prepare local PostgreSQL: exit status 1: Error: Failure while executing; `/bin/launchctl bootstrap gui/501 /Users/me/Library/LaunchAgents/sh.brew.postgresql@18.plist` exited with 5.")
	message := databaseSetupMessage(err, "darwin")
	for _, want := range []string{"exited with 5", "brew services restart postgresql@18", startDatabaseButton, "continues as soon as the database is running"} {
		if !strings.Contains(message, want) {
			t.Fatalf("message lacks %q:\n%s", want, message)
		}
	}
	if message := databaseSetupMessage(errors.New("timeout"), "darwin"); !strings.Contains(message, "brew services restart postgresql@<version>") {
		t.Fatalf("unknown formula: %s", message)
	}
	if message := databaseSetupMessage(errors.New("timeout"), "linux"); !strings.Contains(message, "systemctl start postgresql") {
		t.Fatalf("linux: %s", message)
	}
}

// newLocalTestApp is an app that runs AgentMux on this machine.
func newLocalTestApp() *App {
	app := newApp()
	app.hostingMode.Store(desktophost.ModeLocal)
	return app
}

func TestDesktopHostedModeSendsAPIToHostedServer(t *testing.T) {
	var seen http.Header
	hosted := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		seen = request.Header.Clone()
		http.SetCookie(response, &http.Cookie{Name: "agentmux_console", Value: "amxs_hosted", Path: "/"})
		_, _ = io.WriteString(response, `{"hosted":true}`)
	}))
	defer hosted.Close()
	t.Setenv(desktophost.EnvHostedURL, hosted.URL)
	dir := t.TempDir()

	app := newApp()
	app.setAPIToken("admin-secret")
	app.hosting.statePath = filepath.Join(dir, desktophost.StateFile)
	app.prepareHostedLocked(slog.New(slog.NewTextHandler(io.Discard, nil)), dir)
	handler := app.assetServerMiddleware(http.NotFoundHandler())

	// Before the first choice nothing answers /api.
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/auth/session", nil))
	if response.Code != http.StatusConflict {
		t.Fatalf("unchosen status = %d", response.Code)
	}

	status, err := app.SetHosting("hosted")
	if err != nil || status.Mode != "hosted" || status.HostedURL != hosted.URL || status.LocalRunning {
		t.Fatalf("SetHosting = %+v, %v", status, err)
	}
	if saved, exists, err := desktophost.LoadState(app.hosting.statePath); err != nil || !exists || saved.Mode != desktophost.ModeHosted {
		t.Fatalf("saved choice = %+v, %v, %v", saved, exists, err)
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/auth/session", nil))
	if response.Code != http.StatusOK || response.Body.String() != `{"hosted":true}` {
		t.Fatalf("hosted response = %d %q", response.Code, response.Body.String())
	}
	if seen.Get("Authorization") != "" || seen.Get("X-AgentMux-Desktop") != "" {
		t.Fatalf("local credentials reached the hosted server: %v", seen)
	}
	if response.Header().Get("Set-Cookie") != "" {
		t.Fatal("hosted cookie reached the WebView")
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/auth/session", nil))
	if got := seen.Get("Cookie"); got != "agentmux_console=amxs_hosted" {
		t.Fatalf("hosted session cookie = %q", got)
	}

	if _, err := app.SetHosting("cloud"); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

// Keep-awake holds a power assertion on this Mac, so in hosted mode the app
// answers it itself instead of sending it to the central server.
func TestDesktopHostedModeAnswersKeepAwakeOnThisMac(t *testing.T) {
	var hostedPaths []string
	hosted := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		hostedPaths = append(hostedPaths, request.URL.Path)
		http.Error(response, "bad gateway", http.StatusBadGateway)
	}))
	defer hosted.Close()
	t.Setenv(desktophost.EnvHostedURL, hosted.URL)
	dir := t.TempDir()

	app := newApp()
	app.hosting.statePath = filepath.Join(dir, desktophost.StateFile)
	app.prepareHostedLocked(slog.New(slog.NewTextHandler(io.Discard, nil)), dir)
	if _, err := app.SetHosting("hosted"); err != nil {
		t.Fatal(err)
	}
	handler := app.assetServerMiddleware(http.NotFoundHandler())

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://wails.localhost"+keepawake.Path, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("keep-awake status = %d %q", response.Code, response.Body.String())
	}
	var status keepawake.Status
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Supported != (runtime.GOOS == "darwin") || status.Enabled {
		t.Fatalf("keep-awake status = %+v", status)
	}

	// Everything else still goes to the hosted server.
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/system/keep-awake-other", nil))
	if len(hostedPaths) != 1 || hostedPaths[0] != "/api/v1/system/keep-awake-other" {
		t.Fatalf("hosted server saw %v", hostedPaths)
	}
}
