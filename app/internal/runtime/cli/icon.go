package cli

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
)

// iconFile is state/icon (config.md §1): empty, and locked by the program that shows Lunafold's icon for as long as it runs.
func (e *Env) iconFile() string { return filepath.Join(e.paths().StateDir, "icon") }

// holdIcon says to the other programs that the icon is there. Without the lock they name only the command, which works too.
// there: another program shows the icon, and goes on with it after lockWait too. So there are never two.
func (e *Env) holdIcon() (end func(), there bool) {
	f, err := os.OpenFile(e.iconFile(), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return func() {}, false
	}
	for end := time.Now().Add(lockWait); errors.Is(flock(f, true), syscall.EWOULDBLOCK); { // hasIcon looks just now, or an icon ends
		if time.Now().After(end) {
			_ = f.Close()
			return func() {}, true
		}
		time.Sleep(time.Millisecond)
	}
	return func() { _ = f.Close() }, false
}

// hasIcon reports whether the person can click Lunafold's icon on this computer now: it runs, and he is not here over SSH.
func (e *Env) hasIcon() bool { return e.iconRuns() && yes.HasScreen(e.getenv) }

func (e *Env) iconRuns() bool {
	f, err := ownfile.Open(e.iconFile(), 0)
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(flock(f, false), syscall.EWOULDBLOCK)
}
