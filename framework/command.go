package framework

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
)

// frameworkCommandContext gives child processes a durable working directory.
// A running daemon can outlive the release directory it was started from when
// a deployment replaces that directory. Inheriting the now-unlinked cwd makes
// Node-based CLIs fail in process.cwd() and can pollute otherwise successful
// version output with warnings that look like version numbers.
func frameworkCommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = durableFrameworkCommandDir()
	return cmd
}

// packageManagerStopGrace is how long an install, update or uninstall command
// may take to stop after its deadline passes before it is killed.
var packageManagerStopGrace = 2 * time.Minute

// packageManagerCommandContext is frameworkCommandContext for commands that
// change an installation. When the deadline passes they are asked to stop
// with SIGTERM rather than killed: npm then rolls back to the version it was
// replacing, while SIGKILL in the middle of unpacking leaves a package
// without its platform binary and no link on PATH.
func packageManagerCommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := frameworkCommandContext(ctx, name, args...)
	if runtime.GOOS != "windows" {
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	}
	cmd.WaitDelay = packageManagerStopGrace
	return cmd
}

func durableFrameworkCommandDir() string {
	candidates := make([]string, 0, 2)
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, home)
	}
	candidates = append(candidates, os.TempDir())
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	return ""
}
