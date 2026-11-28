//go:build desktop
// +build desktop

package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/bootstrap"
	"github.com/wangning19940904/AgentMux/config"
	"github.com/wangning19940904/AgentMux/internal/postgressetup"
	"github.com/wangning19940904/AgentMux/store"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	_ "github.com/wangning19940904/AgentMux/agent"
	_ "github.com/wangning19940904/AgentMux/platform"
)

// startup boots the in-process daemon (HTTP API on 127.0.0.1:8765) that the
// embedded WebView talks to, mirroring the CLI's `serve`.
func (a *App) startup(ctx context.Context) {
	a.ctx, a.cancel = context.WithCancel(ctx)
	configureDesktopDock()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	a.ensureLaunchAtLoginDefault(log)

	cfg, _, err := config.LoadResolved("")
	if err != nil {
		cfg = config.Default()
	}
	a.setAPITarget(cfg.Server.Addr)
	a.setAPIToken(cfg.Bridge.Token)
	a.startMenuBar(log, cfg.Server.Addr)
	go a.runDesktopBackend(log, cfg)
}

const desktopStoreRetryInterval = 2 * time.Second

// After a reboot PostgreSQL may still be starting when AgentMux launches at
// login, so a failed setup is retried for about a minute before the user sees
// an error. Each attempt itself waits up to a minute for the server.
const (
	desktopDatabaseSetupAttempts   = 4
	desktopDatabaseSetupRetryDelay = 15 * time.Second
	startDatabaseButton            = "Start PostgreSQL"
	closeDatabaseDialogButton      = "Close"
)

// runDesktopBackend keeps the native shell useful when PostgreSQL and
// AgentMux are both launched at login. Service startup order is not stable on
// macOS, so a failed first connection must not permanently strand the WebView
// behind the asset proxy's "desktop API is starting" response.
func (a *App) runDesktopBackend(log *slog.Logger, cfg *config.Config) {
	a.databaseSetupError.Store("")
	setup := func(ctx context.Context) error { return postgressetup.Ensure(ctx, cfg.Database.URL, os.Stderr) }
	if err := retryDatabaseSetup(a.ctx, log, desktopDatabaseSetupAttempts, desktopDatabaseSetupRetryDelay, setup); err != nil {
		if a.ctx.Err() != nil {
			return
		}
		log.Error("prepare desktop database", "err", err)
		a.databaseSetupError.Store(databaseSetupMessage(err, goruntime.GOOS))
		// The dialog blocks until the user answers; keep connecting meanwhile so
		// a database that comes up on its own is picked up without a click.
		go a.offerDatabaseStart(log, setup)
	}
	st, err := waitForDesktopStore(a.ctx, cfg, desktopStoreRetryInterval, log, openDesktopStore)
	if err != nil {
		return
	}
	defer st.Close()
	a.databaseReady.Store(true)
	a.databaseSetupError.Store("")

	runtime, err := bootstrap.NewRuntime(a.ctx, log, cfg, st, version, false)
	if err != nil {
		log.Error("build runtime", "err", err)
		return
	}
	defer runtime.Stop()
	if err := runtime.Run(); err != nil && a.ctx.Err() == nil {
		log.Error("serve desktop API", "err", err)
	}
}

// offerDatabaseStart shows the setup failure with a button that runs the
// start-up again (launchd kickstart / brew services start) until it works or
// the user closes the dialog. waitForDesktopStore keeps polling either way.
func (a *App) offerDatabaseStart(log *slog.Logger, setup func(context.Context) error) {
	for {
		message, _ := a.databaseSetupError.Load().(string)
		if message == "" || a.ctx.Err() != nil || a.databaseReady.Load() {
			return
		}
		choice, err := wailsruntime.MessageDialog(a.ctx, wailsruntime.MessageDialogOptions{
			Type: wailsruntime.ErrorDialog, Title: "AgentMux database setup",
			Message:       message,
			Buttons:       []string{startDatabaseButton, closeDatabaseDialogButton},
			DefaultButton: startDatabaseButton,
			CancelButton:  closeDatabaseDialogButton,
		})
		if err != nil || choice != startDatabaseButton || a.ctx.Err() != nil || a.databaseReady.Load() {
			return
		}
		if err := setup(a.ctx); err != nil {
			if a.ctx.Err() != nil {
				return
			}
			log.Error("start desktop database", "err", err)
			a.databaseSetupError.Store(databaseSetupMessage(err, goruntime.GOOS))
			continue
		}
		// The store loop connects within desktopStoreRetryInterval.
		a.databaseSetupError.Store("")
		return
	}
}

// retryDatabaseSetup runs setup up to attempts times, waiting delay between
// failures, and returns the last error.
func retryDatabaseSetup(ctx context.Context, log *slog.Logger, attempts int, delay time.Duration, setup func(context.Context) error) error {
	if attempts < 1 {
		attempts = 1
	}
	var err error
	for attempt := 1; ; attempt++ {
		if err = setup(ctx); err == nil || ctx.Err() != nil || attempt >= attempts {
			return err
		}
		if log != nil {
			log.Warn("desktop database setup failed; retrying", "attempt", attempt, "err", err, "retry_in", delay)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return err
		case <-timer.C:
		}
	}
}

var postgresFormulaPattern = regexp.MustCompile(`postgresql@[0-9]+`)

// databaseSetupMessage turns a setup failure into text a user can act on:
// what failed, how to start PostgreSQL by hand, and that the app recovers by
// itself once the database is reachable.
func databaseSetupMessage(err error, goos string) string {
	var b strings.Builder
	b.WriteString("AgentMux could not start its local PostgreSQL database.\n\n")
	b.WriteString(strings.TrimSpace(err.Error()))
	b.WriteString("\n\n")
	switch goos {
	case "darwin":
		formula := postgresFormulaPattern.FindString(err.Error())
		if formula == "" {
			formula = "postgresql@<version>"
		}
		b.WriteString("Choose \"" + startDatabaseButton + "\" to try again, or start it in Terminal:\n\n")
		b.WriteString("    brew services restart " + formula + "\n\n")
		b.WriteString("(brew services list shows the installed version.)")
	default:
		b.WriteString("Choose \"" + startDatabaseButton + "\" to try again, or start it in a terminal:\n\n")
		b.WriteString("    sudo systemctl start postgresql")
	}
	b.WriteString(" AgentMux keeps checking and continues as soon as the database is running.")
	return b.String()
}

func waitForDesktopStore(
	ctx context.Context,
	cfg *config.Config,
	retryInterval time.Duration,
	log *slog.Logger,
	open func(context.Context, *config.Config) (*store.Store, error),
) (*store.Store, error) {
	if retryInterval <= 0 {
		retryInterval = desktopStoreRetryInterval
	}
	for {
		st, err := open(ctx, cfg)
		if err == nil {
			return st, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if log != nil {
			log.Warn("desktop database unavailable; retrying", "err", err, "retry_in", retryInterval)
		}
		timer := time.NewTimer(retryInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func (a *App) shutdown(ctx context.Context) {
	if a.cancel != nil {
		a.cancel()
	}
}

func openDesktopStore(ctx context.Context, cfg *config.Config) (*store.Store, error) {
	lifetime, err := time.ParseDuration(cfg.Database.ConnectionMaxLifetime)
	if err != nil {
		return nil, err
	}
	return store.OpenPostgres(ctx, store.DatabaseConfig{
		URL:                   postgressetup.ResolveURL(cfg.Database.URL),
		MaxOpenConnections:    cfg.Database.MaxOpenConnections,
		MaxIdleConnections:    cfg.Database.MaxIdleConnections,
		ConnectionMaxLifetime: lifetime,
	})
}

// SelectDirectory opens the native system directory picker for desktop users.
func (a *App) SelectDirectory(defaultDirectory string) (string, error) {
	return wailsruntime.OpenDirectoryDialog(a.ctx, wailsruntime.OpenDialogOptions{
		Title:                      "Select work directory",
		DefaultDirectory:           existingDirectoryForDialog(defaultDirectory),
		CanCreateDirectories:       true,
		ResolvesAliases:            true,
		TreatPackagesAsDirectories: true,
	})
}

func existingDirectoryForDialog(raw string) string {
	path := strings.TrimSpace(raw)
	if path == "" {
		return ""
	}
	if strings.HasPrefix(path, "~") {
		if path == "~" || strings.HasPrefix(path, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				if path == "~" {
					path = home
				} else {
					path = filepath.Join(home, strings.TrimPrefix(path, "~/"))
				}
			}
		}
	}
	if abs, err := filepath.Abs(os.ExpandEnv(path)); err == nil {
		path = abs
	}
	for {
		info, err := os.Stat(path)
		if err == nil {
			if info.IsDir() {
				return path
			}
			return filepath.Dir(path)
		}
		parent := filepath.Dir(path)
		if parent == path || parent == "." {
			return ""
		}
		path = parent
	}
}
