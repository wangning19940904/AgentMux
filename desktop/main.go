//go:build desktop
// +build desktop

// Command agentmux-desktop is the Wails v2 desktop shell. It starts the
// AgentMux daemon in-process and renders the same React WebUI (web/dist)
// inside a native WebView. On macOS it also launches the bundled menu bar
// helper so the app remains reachable after the main window is closed.
//
// Build (requires the Wails v2 toolchain and a built web/dist):
//
//	cd web && npm run build
//	wails build            # uses wails.json in this directory
//
// This file is excluded from the plain `go build ./...` of the CLI module via
// the `desktop` build tag so the core build never requires the Wails toolchain.

package main

import (
	"context"
	"embed"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"github.com/wangning19940904/AgentMux/config"
	"github.com/wangning19940904/AgentMux/internal/consolelogin"
	"github.com/wangning19940904/AgentMux/internal/desktophost"
	"github.com/wangning19940904/AgentMux/internal/keepawake"
)

//go:embed all:frontend/dist
var assets embed.FS

// version is injected by the release build so the desktop daemon and bundled
// remote artifacts expose the same status version.
var version = "0.1.0"

func main() {
	app := newApp()
	err := wails.Run(&options.App{
		Title:             "AgentMux",
		Width:             1100,
		Height:            720,
		HideWindowOnClose: true,
		Mac:               agentMuxMacOptions(app.showWindow),
		AssetServer: &assetserver.Options{
			Assets:     assets,
			Middleware: app.assetServerMiddleware,
		},
		OnStartup:  app.startup,
		OnShutdown: app.shutdown,
		Bind:       []any{app},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "com.agentmux.desktop",
			OnSecondInstanceLaunch: func(_ options.SecondInstanceData) {
				app.showWindow()
			},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}

// agentMuxMacOptions sets the window's title bar and what an agentmux:// link
// does (wails.json registers the scheme). The only such link today ends a
// Google sign-in the app started in the browser: the browser's last page
// opens it so the person lands back in the app, which then finishes the
// sign-in by itself, so the link only has to bring the window forward.
func agentMuxMacOptions(show func()) *mac.Options {
	return &mac.Options{
		TitleBar: mac.TitleBarHiddenInset(),
		OnUrlOpen: func(link string) {
			if strings.HasPrefix(strings.ToLower(link), "agentmux:") && show != nil {
				show()
			}
		},
	}
}

// showWindow brings the window back: from a second launch, or from an
// agentmux:// link. Closing the window hides the whole application, which
// showing the window alone does not undo, so the application is unhidden and
// activated first.
func (a *App) showWindow() {
	if a.ctx == nil {
		return
	}
	wailsruntime.Show(a.ctx)
	wailsruntime.WindowShow(a.ctx)
	wailsruntime.WindowUnminimise(a.ctx)
}

// App holds desktop lifecycle state. The daemon runs in-process so the WebView
// hits the same /api endpoints as the browser WebUI.
type App struct {
	ctx     context.Context
	cancel  context.CancelFunc
	menubar *menuBarProcess

	// The WebView talks to /api on its own wails.localhost origin. Wails hands
	// those requests to apiProxy, which reaches the in-process loopback daemon
	// from Go. Keeping HTTP out of WebKit avoids macOS mixed-content/ATS failures
	// that otherwise surface in the UI as the opaque "TypeError: Load failed".
	apiTarget          atomic.Value // *url.URL
	apiToken           atomic.Value // string; injected only by the native Go proxy
	databaseSetupError atomic.Value // string; startup failure surfaced before the API exists
	databaseReady      atomic.Bool  // the desktop store connected; stale setup dialogs stop
	apiProxy           *httputil.ReverseProxy
	updateMu           sync.Mutex

	log         *slog.Logger
	localConfig *config.Config
	// hostingMode is the desktophost.Mode in use; hosting holds the rest.
	hostingMode atomic.Value
	hosting     desktopHosting

	// keepAwake holds this Mac's power assertion in hosted mode, where the
	// local daemon is stopped and the central server cannot reach this Mac.
	// In local mode the daemon owns keep-awake as before.
	keepAwake    *keepawake.Manager
	keepAwakeAPI *http.ServeMux
}

func newApp() *App {
	app := &App{}
	app.apiTarget.Store(desktopAPITarget("127.0.0.1:8765"))
	app.apiToken.Store("")
	app.databaseSetupError.Store("")
	app.hostingMode.Store(desktophost.ModeUnset)
	app.keepAwake = keepawake.New()
	app.keepAwakeAPI = http.NewServeMux()
	app.keepAwake.Register(app.keepAwakeAPI)
	app.apiProxy = &httputil.ReverseProxy{
		Director: func(request *http.Request) {
			target := app.apiTarget.Load().(*url.URL)
			request.URL.Scheme = target.Scheme
			request.URL.Host = target.Host
			request.Host = target.Host
			if token := app.apiToken.Load().(string); token != "" {
				request.Header.Set("Authorization", "Bearer "+token)
			}
		},
		ErrorHandler: func(response http.ResponseWriter, _ *http.Request, _ error) {
			if message, _ := app.databaseSetupError.Load().(string); message != "" {
				http.Error(response, "PostgreSQL setup failed: "+message, http.StatusInternalServerError)
				return
			}
			http.Error(response, "desktop API is starting", http.StatusServiceUnavailable)
		},
	}
	return app
}

func (a *App) assetServerMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/api" || strings.HasPrefix(request.URL.Path, "/api/") {
			// Local or hosted AgentMux, whichever this app uses (hosting.go).
			a.serveHostingAPI(response, request)
			return
		}
		next.ServeHTTP(response, request)
	})
}

func isDesktopObservationSessionPath(path string) bool {
	if path == "/api/v1/observability/session" {
		return true
	}
	return strings.HasPrefix(path, "/api/v1/remote/proxy/") &&
		strings.HasSuffix(path, "/observability/session")
}

func (a *App) setAPITarget(addr string) {
	a.apiTarget.Store(desktopAPITarget(addr))
}

func (a *App) setAPIToken(token string) {
	a.apiToken.Store(strings.TrimSpace(token))
}

// OpenLocalWebUI opens the in-process daemon's Web UI in the user's default
// browser. The target follows the configured server address and is normalized
// to loopback when the daemon listens on a wildcard interface. In hosted mode
// it opens the hosted server's Console.
func (a *App) OpenLocalWebUI() error {
	if a.ctx == nil {
		return fmt.Errorf("desktop app is not ready")
	}
	if a.currentHostingMode() == desktophost.ModeHosted {
		hosted := a.GetHosting().HostedURL
		if hosted == "" {
			return fmt.Errorf("hosted AgentMux is unavailable")
		}
		wailsruntime.BrowserOpenURL(a.ctx, hosted)
		return nil
	}
	entryURL, err := a.localWebUIEntryURL(a.ctx)
	if err != nil {
		return err
	}
	wailsruntime.BrowserOpenURL(a.ctx, entryURL)
	return nil
}

// OpenExternalURL opens a validated web link in the user's default browser.
// Login links contain short-lived OAuth/device challenges and must leave the
// embedded WebView without allowing arbitrary local schemes.
func (a *App) OpenExternalURL(raw string) error {
	if a.ctx == nil {
		return fmt.Errorf("desktop app is not ready")
	}
	target, err := externalBrowserURL(raw)
	if err != nil {
		return err
	}
	wailsruntime.BrowserOpenURL(a.ctx, target)
	return nil
}

func externalBrowserURL(raw string) (string, error) {
	target, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || target.Host == "" || target.Scheme != "https" && target.Scheme != "http" {
		return "", fmt.Errorf("invalid external web URL")
	}
	return target.String(), nil
}

func (a *App) localWebUIURL() string {
	return a.apiTarget.Load().(*url.URL).String()
}

func (a *App) localWebUIEntryURL(ctx context.Context) (string, error) {
	return consolelogin.EntryURL(ctx, a.localWebUIURL(), a.apiToken.Load().(string))
}

func desktopAPITarget(addr string) *url.URL {
	return consolelogin.TargetURL(addr)
}
