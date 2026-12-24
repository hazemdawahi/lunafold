//go:build !windows

package daemon

// sessionEnding: launchd and systemd run the daemon here, not the supervisor.
func sessionEnding() bool { return false }
