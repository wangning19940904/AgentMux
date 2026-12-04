//go:build windows

package superagent

// ownsConsole has no /dev/console to look at on Windows; desktopSession only
// asks it on macOS, so this keeps the package building for the release.
func ownsConsole() bool { return false }
