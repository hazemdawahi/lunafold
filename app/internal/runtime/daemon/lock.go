package daemon

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ErrAlreadyRunning means another lunafold daemon holds run/daemon.lock (D-187). `lunafold daemon`
// then exits with its own status (config.md §7), which the systemd unit names in
// RestartPreventExitStatus= and `lunafold daemon start` reads as "already running".
var ErrAlreadyRunning = contract.NewError(contract.CodeAlreadyExists, "another lunafold daemon is running: it holds ~/.lunafold/run/daemon.lock")

// lockDaemon takes the daemon's lock for the life of the process: an exclusive flock on path,
// taken before the socket or the state is touched. The socket's dial, remove and listen do not keep
// out a second daemon started at the same moment (two terminals that run `lunafold daemon start`
// together); the lock does. The kernel lets it go when the process ends, however it ends.
func lockDaemon(path string) (release func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("daemon: %w", err)
	}
	if err := flock(f); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("daemon: lock %s: %w", path, err)
	}
	return func() { _ = f.Close() }, nil
}

// waitLock tries lock again while it is held elsewhere (EWOULDBLOCK), for at most wait (Windows,
// D-427).
func waitLock(lock func() error, wait time.Duration) error {
	for end := time.Now().Add(wait); ; time.Sleep(50 * time.Millisecond) {
		if err := lock(); !errors.Is(err, syscall.EWOULDBLOCK) || !time.Now().Before(end) {
			return err
		}
	}
}
