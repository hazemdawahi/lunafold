package codex

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Codex's own lock (agents.md §8.4, D-572). Every Codex that has a session open holds <session id>.lock, and
// .coordination.lock, shared, while it opens one.
const (
	lockFolder = "thread-writer-locks"
	lockFirst  = lockFolder + "/.coordination.lock"
)

func lockOf(sessionID string) string { return lockFolder + "/" + sessionID + ".lock" }

// SessionOpen reports whether a program that Lunafold did not start has the session open here, or could have it without a
// lock (agents.md §8.4). Codex's lock names no process, so there are no pids.
func (a *Adapter) SessionOpen(sessionID string) (bool, []int) {
	return a.locked(sessionID) || a.unlockable(sessionID), nil
}

func (a *Adapter) locked(sessionID string) bool {
	if a.runs.has(sessionID) {
		return false
	}
	home, err := os.OpenRoot(a.o.CodexHome)
	if err != nil {
		return false
	}
	defer home.Close()
	if _, err := home.Stat(lockOf(sessionID)); err != nil { // nobody has a session without its lock file
		return false
	}
	open, _ := a.lockWhile(sessionID, func() error { return nil })
	return open
}

// unlockable reports whether the Codex that made the session takes no lock and wrote to it a short while ago: it can be
// open in an editor that brought that version along (D-1105).
func (a *Adapter) unlockable(sessionID string) bool {
	if !a.o.BackgroundOnly || a.o.Role != contract.DeviceLaptop {
		return false
	}
	c, ok := a.look(sessionID, false, false)
	return ok && tooOld(c.Version) && a.o.Clock.Now().UnixMilli()-c.UpdatedAt < contract.CodexOldQuietMs
}

// Attachment is the terminal, app or IDE that has the session open. Only a lock shows one.
func (a *Adapter) Attachment(sessionID string) *contract.RegistrationAttached {
	if !a.locked(sessionID) {
		return nil
	}
	return &contract.RegistrationAttached{Kind: "tui"}
}

// WhileClosed runs write while no Codex can open the session (contract.SessionGuard). It waits for a Codex of its own
// that is just ending: that one is no terminal.
func (a *Adapter) WhileClosed(sessionID string, write func() error) error {
	if a.unlockable(sessionID) {
		return contract.Errorf(contract.CodeOpenInTerminal, "session %s can be open in an older Codex on this device", sessionID)
	}
	if a.o.BackgroundOnly && !a.homeHere() { // the locks' folder would make one
		return contract.NewError(contract.CodeUnavailable, "Codex has no home folder on this device")
	}
	for waited := false; ; waited = true {
		own := a.runs.of(sessionID)
		open, err := a.lockWhile(sessionID, write)
		if !open {
			return err
		}
		if own == nil || waited {
			return contract.Errorf(contract.CodeOpenInTerminal, "session %s is open in Codex on this device", sessionID)
		}
		select {
		case <-own.done:
		case <-time.After(a.exitWait):
		}
	}
}

// lockWhile runs write while it holds the first lock for itself alone, unless a Codex has the session open. A Codex that
// opens a session meanwhile waits, for up to 30 s, and does not fail. With the first lock only shared, the try of the
// session's lock could make it fail.
func (a *Adapter) lockWhile(sessionID string, write func() error) (open bool, err error) {
	unavailable := func(err error) error { return contract.Errorf(contract.CodeUnavailable, "Codex's lock: %v", err) }
	folder, err := lfsync.OpenConfinedDir(filepath.Join(a.o.CodexHome, lockFolder), a.o.Role == contract.DeviceMachine, a.o.Owner)
	if err != nil {
		return false, unavailable(err)
	}
	folder.Close() // it was only made, for the agent's user, when it was missing
	// On a machine that user can put anything into it: no link may lead the runner out.
	home, err := os.OpenRoot(a.o.CodexHome)
	if err != nil {
		return false, unavailable(err)
	}
	defer home.Close()
	first, err := a.lockOpen(home)
	if err != nil {
		return false, unavailable(err)
	}
	defer lockDrop(first)
	for until := time.Now().Add(a.lockWait); ; time.Sleep(25 * time.Millisecond) {
		free, err := lockTake(first)
		if free {
			break
		}
		if err == nil && time.Now().After(until) {
			err = errors.New("another Codex holds it for too long")
		}
		if err != nil {
			return false, unavailable(err)
		}
	}
	session, err := home.OpenFile(lockOf(sessionID), os.O_RDWR, 0)
	if err == nil {
		var free bool
		free, err = lockTake(session)
		lockDrop(session)
		if err == nil && !free {
			return true, nil
		}
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, unavailable(err)
	}
	return false, write()
}

// lockOpen opens the first lock, and makes it when it is missing.
func (a *Adapter) lockOpen(home *os.Root) (*os.File, error) {
	f, err := home.OpenFile(lockFirst, os.O_RDWR, 0)
	if !errors.Is(err, fs.ErrNotExist) {
		return f, err
	}
	f, err = home.OpenFile(lockFirst, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) { // a Codex made it meanwhile
		return home.OpenFile(lockFirst, os.O_RDWR, 0)
	}
	if err == nil && a.o.Owner != nil {
		if err = f.Chown(a.o.Owner.UID, a.o.Owner.GID); err != nil {
			f.Close()
		}
	}
	return f, err
}
