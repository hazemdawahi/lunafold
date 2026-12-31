//go:build darwin || linux

package sync

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	gosync "sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// A lock of git's that this program takes says whose it is (state.md §12.2, D-709), so that one which a kill left behind is
// taken away again.

const (
	// lockWords is what stands in a lock: this program's process number, and when that process began (Unix ns).
	lockWords = "lunafold %d %d\n"
	// maxLockBytes is more than such a lock has.
	maxLockBytes = 200
	// startSlack is how far two readings of one start may lie apart: Linux counts it back from the present time.
	startSlack = contract.GitLockStartSlackMs * time.Millisecond
)

// began is when this process began.
var began = gosync.OnceValue(func() int64 {
	if t, ok := proc.Started(os.Getpid()); ok {
		return t.UnixNano()
	}
	return time.Now().UnixNano()
})

// linkEntry is Linkat inside of one directory (a variable so tests can have a disk without hard links).
var linkEntry = func(d dirHandle, from, to string) error { return unix.Linkat(d, from, d, to, 0) }

// takeGitLock takes the lock name in d, EEXIST when something is there that is not a dead lock of ours. unlock removes it.
func takeGitLock(d dirHandle, name string) (unlock func(), err error) {
	if err = putLock(d, name); errors.Is(err, unix.EEXIST) && dropDead(d, name) {
		err = putLock(d, name)
	}
	return func() { _ = removeAt(d, name, false) }, err
}

// putLock makes the lock with its words in one step: a kill or a power cut leaves none without them. A disk without hard links
// gets it under its name, and the words at once.
func putLock(d dirHandle, name string) error {
	tmp := tempName()
	if err := writeLock(d, tmp); err != nil {
		return err
	}
	err := linkEntry(d, tmp, name)
	_ = removeAt(d, tmp, false)
	if err == nil || errors.Is(err, unix.EEXIST) {
		return err
	}
	return writeLock(d, name)
}

func writeLock(d dirHandle, name string) error {
	fd, err := unix.Openat(d, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), name)
	_, err = fmt.Fprintf(f, lockWords, os.Getpid(), began())
	if err = cmp.Or(err, f.Sync(), f.Close()); err != nil {
		_ = removeAt(d, name, false)
	}
	return err
}

// deadLocks has one goroutine at a time look at a dead lock and remove it: the next one may hold a lock of that name by then.
var deadLocks gosync.Mutex

// dropDead removes the lock name in d when a process that is gone took it, and reports whether it did.
func dropDead(d dirHandle, name string) bool {
	f, st, err := openFileAt(d, name, name)
	if err != nil {
		return false
	}
	words, err := io.ReadAll(io.LimitReader(f, maxLockBytes+1))
	f.Close()
	if err != nil || !deadWords(string(words)) {
		return false
	}
	deadLocks.Lock()
	defer deadLocks.Unlock()
	now, err := statAt(d, name)
	return err == nil && now.Dev == st.Dev && now.Ino == st.Ino && now.CtimeNs == st.CtimeNs && removeAt(d, name, false) == nil
}

// deadWords reports whether words are exactly those of a lock of this program, by a process that does not run any more.
func deadWords(words string) bool {
	var pid int
	var start int64
	if n, _ := fmt.Sscanf(words, lockWords, &pid, &start); n != 2 || pid <= 0 || words != fmt.Sprintf(lockWords, pid, start) {
		return false
	}
	if pid == os.Getpid() {
		return start != began()
	}
	if !proc.Alive(pid) {
		return true
	}
	t, ok := proc.Started(pid)
	return ok && t.Sub(time.Unix(0, start)).Abs() > startSlack // the number belongs to another process now
}

// dropDeadLock removes the lock name in fd, rel in the space, when a Lunafold that does not run any more left it, and reports
// whether it was one. Every other lock is git's, or another program's, and stays.
func (e *engine) dropDeadLock(fd dirHandle, name, rel string, st localStat) bool {
	locked, isLock := strings.CutSuffix(rel, ".lock")
	return isLock && st.Kind == kindFile && st.Size > 0 && st.Size <= maxLockBytes && gitLocked(locked) && dropDead(fd, name)
}
