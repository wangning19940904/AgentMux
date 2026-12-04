//go:build !windows

package superagent

import (
	"os"
	"syscall"
)

// ownsConsole reports whether this user owns /dev/console, which on macOS
// means they are the one logged in at the screen.
func ownsConsole() bool {
	info, err := os.Stat("/dev/console")
	if err != nil {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid()
}
