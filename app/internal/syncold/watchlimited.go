package sync

import (
	"errors"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A watch that does not see every folder (state.md §8.1, D-700): Linux gives all programs of a user a limited number of watches.
// What it sees is told at once, and a quiet look at the whole folder finds the rest.

// Variables so tests can use up the system's watches and watchers.
var (
	addWatch   = (*fsnotify.Watcher).Add
	watchAfter = startWatcher
)

// usedUp reports whether err says that the system has no watch left for one more folder, and notes it. EMFILE is not one of
// these: it stands for a system without another watcher, or on a Mac for a program that could open no other file any more.
func (fw *fsnotifyWatcher) usedUp(err error) bool {
	if !errors.Is(err, syscall.ENOSPC) {
		return false
	}
	fw.short.Store(true)
	return true
}

// limited reports whether some folder has no watch. Any goroutine may ask.
func (fw *fsnotifyWatcher) limited() bool { return fw.short.Load() }

// watchLimited reports whether something can change in the folder that no watch tells.
func (e *engine) watchLimited() bool {
	if e.watch == nil {
		return !e.s.opts.NoWatcher
	}
	w, ok := e.watch.(interface{ limited() bool })
	return ok && w.limited()
}

// quietDue reports whether such a look is due.
func (e *engine) quietDue(now time.Time) bool { return e.watchLimited() && !now.Before(e.quietAt) }

// quietWake is when the next one is due, zero without one. A folder that is away is not looked at.
func (e *engine) quietWake() time.Time {
	if e.fs == nil || e.rootIssue != "" || !e.watchLimited() {
		return time.Time{}
	}
	return e.quietAt
}

// lookedAtAll sets the time of the next quiet look, after one at everything.
func (e *engine) lookedAtAll() {
	e.quietAt = e.clock().Now().Add(contract.WatchLimitedRescanS * time.Second)
}

// beforeQuiet runs ahead of a quiet look: it tries to start the watcher that did not start, or says once in the log why the
// folder is looked at so often (startWatch did for the former).
func (e *engine) beforeQuiet() {
	if e.watch != nil {
		if !e.quietTold {
			e.quietTold = true
			e.log.Info("the system has no watch left for some folders; all of them are looked at now and then", "root", e.root, "every", contract.WatchLimitedRescanS*time.Second)
		}
		return
	}
	if w, err := watchAfter(e.fs.root, func(rel string) bool { return !e.takesIn.Load() && skipWatch(rel) }, e.notify); err == nil {
		e.watch = w
		e.log.Info("the file watcher started", "root", e.root)
	}
}
