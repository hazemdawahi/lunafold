//go:build linux

package power

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	login1Name    = "org.freedesktop.login1"
	login1Path    = dbus.ObjectPath("/org/freedesktop/login1")
	login1Manager = "org.freedesktop.login1.Manager"
	// busName is the bus itself: the sender of NameOwnerChanged.
	busName = "org.freedesktop.DBus"
	// logindCallTimeout bounds each call to logind: the daemon never waits long for a bus that
	// does not answer.
	logindCallTimeout = 5 * time.Second
)

// logind is the Linux power source (D-184): a delay lock on sleep from systemd-logind (or
// elogind) on the system bus, and its PrepareForSleep signal. No root: polkit's
// org.freedesktop.login1.inhibit-delay-sleep is "yes" for every caller. Lid, menu, idle timer,
// `systemctl suspend` and hibernate all send the same signal.
type logind struct {
	hub      *Hub
	log      *slog.Logger
	dial     func() (*dbus.Conn, error)
	limit    time.Duration // sleepFlushBudgetMs
	retry    time.Duration // first wait before connecting again; doubles up to retryMax
	retryMax time.Duration

	conn   *dbus.Conn
	sig    chan *dbus.Signal
	lock   *os.File // the delay lock: held while open
	budget time.Duration
	// owner is the unique name that owns org.freedesktop.login1, kept by NameOwnerChanged. The
	// bus's match passes only logind's broadcasts, but any program on the bus may send a signal to
	// this connection alone: a PrepareForSleep(true) from it would take the computer offline until
	// the next real wake. Only the owner's signals count.
	owner string
}

// startLogind connects, reads logind's delay limit, subscribes to PrepareForSleep and takes the
// lock. It fails when logind does not answer or refuses the lock (no polkit); then nothing runs.
// Afterwards a lost connection is made again, with its lock, until ctx ends. It returns the sleep
// budget.
func startLogind(ctx context.Context, h *Hub, limit time.Duration, log *slog.Logger, dial func() (*dbus.Conn, error)) (time.Duration, error) {
	l := &logind{hub: h, log: log, dial: dial, limit: limit, retry: time.Second, retryMax: 30 * time.Second}
	if err := l.connect(ctx); err != nil {
		return 0, err
	}
	go l.run(ctx)
	return l.budget, nil
}

func (l *logind) connect(ctx context.Context) error {
	conn, err := l.dial()
	if err != nil {
		return fmt.Errorf("logind: system bus: %w", err)
	}
	fail := func(err error) error {
		_ = conn.Close()
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, logindCallTimeout)
	defer cancel()
	obj := conn.Object(login1Name, login1Path)
	var v dbus.Variant
	if err := obj.CallWithContext(cctx, "org.freedesktop.DBus.Properties.Get", 0, login1Manager, "InhibitDelayMaxUSec").Store(&v); err != nil {
		return fail(fmt.Errorf("logind: InhibitDelayMaxUSec: %w", err))
	}
	usec, ok := v.Value().(uint64)
	if !ok {
		return fail(fmt.Errorf("logind: InhibitDelayMaxUSec has type %s", v.Signature()))
	}
	// Subscribed before the lock is taken, so a sleep that starts at once is not missed. The bus
	// delivers only the broadcasts whose sender owns org.freedesktop.login1; serve also checks the
	// sender of each signal, which a signal sent to this connection alone escapes the match.
	sig := make(chan *dbus.Signal, 8)
	conn.Signal(sig)
	if err := conn.AddMatchSignalContext(cctx, dbus.WithMatchSender(busName), dbus.WithMatchInterface(busName),
		dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, login1Name)); err != nil {
		return fail(fmt.Errorf("logind: NameOwnerChanged: %w", err))
	}
	var owner string
	if err := conn.BusObject().CallWithContext(cctx, busName+".GetNameOwner", 0, login1Name).Store(&owner); err != nil {
		return fail(fmt.Errorf("logind: owner of %s: %w", login1Name, err))
	}
	if err := conn.AddMatchSignalContext(cctx, dbus.WithMatchSender(login1Name), dbus.WithMatchObjectPath(login1Path),
		dbus.WithMatchInterface(login1Manager), dbus.WithMatchMember("PrepareForSleep")); err != nil {
		return fail(fmt.Errorf("logind: PrepareForSleep: %w", err))
	}
	lock, err := takeLock(cctx, obj)
	if err != nil {
		return fail(err)
	}
	l.conn, l.sig, l.lock, l.owner = conn, sig, lock, owner
	l.budget = SleepBudget(l.limit, time.Duration(usec)*time.Microsecond)
	return nil
}

func takeLock(ctx context.Context, obj dbus.BusObject) (*os.File, error) {
	var fd dbus.UnixFD
	if err := obj.CallWithContext(ctx, login1Manager+".Inhibit", 0, "sleep", "Lunafold", "Sync and hand off sessions before sleep", "delay").Store(&fd); err != nil {
		return nil, fmt.Errorf("logind: the delay lock was refused: %w", err)
	}
	return os.NewFile(uintptr(fd), "logind-delay-lock"), nil
}

func (l *logind) run(ctx context.Context) {
	for {
		l.serve(ctx)
		l.drop()
		if ctx.Err() != nil {
			return
		}
		l.log.Warn("logind connection lost; connecting again")
		if !l.reconnect(ctx) {
			return
		}
		// A sleep announced before the connection was lost is over: this code runs.
		if sleeping, _ := l.hub.powerState(); sleeping {
			l.hub.Dispatch(contract.PowerDidWake, 0)
		}
	}
}

// serve handles PrepareForSleep until the connection is lost or ctx ends.
func (l *logind) serve(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-l.conn.Context().Done():
			return
		case s, ok := <-l.sig:
			if !ok {
				return
			}
			if s.Name == busName+".NameOwnerChanged" && s.Sender == busName && len(s.Body) == 3 {
				// logind restarted; its delay locks outlive it.
				if name, _ := s.Body[0].(string); name == login1Name {
					l.owner, _ = s.Body[2].(string)
				}
				continue
			}
			if s.Name != login1Manager+".PrepareForSleep" || s.Path != login1Path || len(s.Body) != 1 || s.Sender != l.owner {
				continue
			}
			if start, _ := s.Body[0].(bool); start {
				l.willSleep(ctx)
			} else {
				l.didWake(ctx)
			}
		}
	}
}

// willSleep holds the sleep until every subscriber allowed it or the budget passed, then lets the
// lock go; logind sleeps once no delay lock is left.
func (l *logind) willSleep(ctx context.Context) {
	l.log.Info("system will sleep", "budgetMs", l.budget.Milliseconds())
	select {
	case <-l.hub.Dispatch(contract.PowerWillSleep, l.budget):
	case <-ctx.Done():
	}
	if l.lock != nil {
		_ = l.lock.Close()
		l.lock = nil
	}
}

// didWake takes the lock again for the next sleep, then reports the wake. Linux has no dark wake:
// every resume is a full wake.
func (l *logind) didWake(ctx context.Context) {
	if l.lock == nil {
		cctx, cancel := context.WithTimeout(ctx, logindCallTimeout)
		lock, err := takeLock(cctx, l.conn.Object(login1Name, login1Path))
		cancel()
		if err != nil {
			l.log.Warn("the delay lock was not taken again; the next sleep is not held", "error", err.Error())
		} else {
			l.lock = lock
		}
	}
	l.log.Info("system woke")
	l.hub.Dispatch(contract.PowerDidWake, 0)
}

func (l *logind) drop() {
	if l.lock != nil {
		_ = l.lock.Close()
		l.lock = nil
	}
	if l.conn != nil {
		_ = l.conn.Close()
		l.conn = nil
	}
}

// reconnect connects again after retry, doubling the wait up to retryMax; false when ctx ended.
func (l *logind) reconnect(ctx context.Context) bool {
	wait := l.retry
	for {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-t.C:
		}
		if err := l.connect(ctx); err == nil {
			l.log.Info("logind connection made again", "budgetMs", l.budget.Milliseconds())
			return true
		}
		wait = min(wait*2, l.retryMax)
	}
}
