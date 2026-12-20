//go:build linux

package power

import (
	"bufio"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// privateBus starts a dbus-daemon of its own for the test and returns its address.
func privateBus(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("dbus-daemon is not installed")
	}
	cmd := exec.Command("dbus-daemon", "--session", "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(addr)
}

func dialBus(t *testing.T, addr string) *dbus.Conn {
	t.Helper()
	c, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// standIn plays systemd-logind on a private bus: a delay limit, Inhibit returning the write end of
// a pipe as logind does, and released, which learns of the lock's end by end of file.
type standIn struct {
	conn     *dbus.Conn
	refuse   bool
	mu       sync.Mutex
	calls    [][]string
	released chan struct{}
}

func (s *standIn) Inhibit(what, who, why, mode string) (dbus.UnixFD, *dbus.Error) {
	if s.refuse {
		return 0, dbus.NewError("org.freedesktop.DBus.Error.AccessDenied", []any{"Permission denied"})
	}
	s.mu.Lock()
	s.calls = append(s.calls, []string{what, who, why, mode})
	s.mu.Unlock()
	r, w, err := os.Pipe()
	if err != nil {
		return 0, dbus.MakeFailedError(err)
	}
	go func() {
		_, _ = r.Read(make([]byte, 1)) // end of file: every copy of the write end is closed
		_ = r.Close()
		s.released <- struct{}{}
	}()
	fd := dbus.UnixFD(w.Fd())
	go func() { time.Sleep(200 * time.Millisecond); _ = w.Close() }() // our copy, once the reply is out
	return fd, nil
}

func (s *standIn) inhibits() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]string(nil), s.calls...)
}

func startStandIn(t *testing.T, addr string, delayMax time.Duration, refuse ...bool) *standIn {
	t.Helper()
	s := &standIn{conn: dialBus(t, addr), released: make(chan struct{}, 8), refuse: len(refuse) > 0 && refuse[0]}
	if err := s.conn.Export(s, login1Path, login1Manager); err != nil {
		t.Fatal(err)
	}
	if _, err := prop.Export(s.conn, login1Path, prop.Map{login1Manager: {
		"InhibitDelayMaxUSec": {Value: uint64(delayMax / time.Microsecond), Emit: prop.EmitConst},
	}}); err != nil {
		t.Fatal(err)
	}
	if rep, err := s.conn.RequestName(login1Name, dbus.NameFlagDoNotQueue); err != nil || rep != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("stand-in name: %v %v", rep, err)
	}
	return s
}

func (s *standIn) prepareForSleep(t *testing.T, start bool) {
	t.Helper()
	if err := s.conn.Emit(login1Path, login1Manager+".PrepareForSleep", start); err != nil {
		t.Fatal(err)
	}
}

func within[T any](ch <-chan T, d time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(d):
		return false
	}
}

// sourceRig is a logind source on the private bus with a hub on a fake clock; events receives what
// the hub delivers, conns every connection the source made.
type sourceRig struct {
	clock  *fakes.Clock
	hub    *Hub
	events chan contract.PowerEvent
	mu     sync.Mutex
	conns  []*dbus.Conn
	budget time.Duration
}

func startSource(t *testing.T, addr string) (*sourceRig, error) {
	t.Helper()
	r := &sourceRig{clock: fakes.NewClock(time.Unix(1_800_000_000, 0)), events: make(chan contract.PowerEvent, 16)}
	r.hub = NewHub(r.clock)
	r.hub.Subscribe(func(ev contract.PowerEvent) { r.events <- ev })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	dial := func() (*dbus.Conn, error) {
		c, err := dbus.Connect(addr)
		if err == nil {
			r.mu.Lock()
			r.conns = append(r.conns, c)
			r.mu.Unlock()
		}
		return c, err
	}
	b, err := startLogind(ctx, r.hub, time.Duration(contract.SleepFlushBudgetMs)*time.Millisecond, slog.New(slog.DiscardHandler), dial)
	r.budget = b
	return r, err
}

func (r *sourceRig) next(t *testing.T, kind contract.PowerEventKind) contract.PowerEvent {
	t.Helper()
	select {
	case ev := <-r.events:
		if ev.Kind != kind {
			t.Fatalf("event %s, want %s", ev.Kind, kind)
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatalf("no %s", kind)
	}
	return contract.PowerEvent{}
}

// D-184: the budget follows logind's limit; the delay lock is held from PrepareForSleep(true)
// until every subscriber allowed the sleep, and until the budget's end when one never does; it is
// taken again at the wake, which is a full wake.
func TestLogindHoldsTheDelayLock(t *testing.T) {
	addr := privateBus(t)
	logind := startStandIn(t, addr, 5*time.Second)
	r, err := startSource(t, addr)
	if err != nil {
		t.Fatal(err)
	}
	if r.budget != 4500*time.Millisecond {
		t.Fatalf("budget %v under logind's 5 s, want 4.5 s", r.budget)
	}
	if got := logind.inhibits(); len(got) != 1 || strings.Join(got[0], "|") != "sleep|Lunafold|Sync and hand off sessions before sleep|delay" {
		t.Fatalf("Inhibit calls %q", got)
	}
	logind.prepareForSleep(t, true)
	ev := r.next(t, contract.PowerWillSleep)
	if within(logind.released, 300*time.Millisecond) {
		t.Fatal("the lock went before the subscriber allowed the sleep")
	}
	ev.Allow()
	if !within(logind.released, 3*time.Second) {
		t.Fatal("the lock was kept after every subscriber allowed the sleep")
	}
	logind.prepareForSleep(t, false)
	if wake := r.next(t, contract.PowerDidWake); wake.Unannounced {
		t.Fatal("logind's wake marked unannounced")
	}
	if n := len(logind.inhibits()); n != 2 {
		t.Fatalf("%d Inhibit calls after the wake, want 2", n)
	}
	logind.prepareForSleep(t, true)
	r.next(t, contract.PowerWillSleep) // never allowed
	if within(logind.released, 300*time.Millisecond) {
		t.Fatal("the lock went before the budget ended")
	}
	for range 20 {
		r.clock.Advance(r.budget)
		if within(logind.released, 100*time.Millisecond) {
			return
		}
	}
	t.Fatal("the lock was kept after the budget ended")
}

// Only logind's own signal counts: a PrepareForSleep that another program sends is not delivered,
// whether it broadcasts it or sends it to this connection alone, which the bus delivers past every
// match. Such a signal would take the computer offline until the next real wake.
func TestLogindIgnoresAnotherSender(t *testing.T) {
	addr := privateBus(t)
	logind := startStandIn(t, addr, 5*time.Second)
	r, err := startSource(t, addr)
	if err != nil {
		t.Fatal(err)
	}
	other := dialBus(t, addr)
	if err := other.Emit(login1Path, login1Manager+".PrepareForSleep", true); err != nil {
		t.Fatal(err)
	}
	if within(r.events, 500*time.Millisecond) {
		t.Fatal("a PrepareForSleep from another sender was delivered")
	}
	r.mu.Lock()
	source := r.conns[0].Names()[0]
	r.mu.Unlock()
	unicast := &dbus.Message{Type: dbus.TypeSignal, Headers: map[dbus.HeaderField]dbus.Variant{
		dbus.FieldPath:        dbus.MakeVariant(login1Path),
		dbus.FieldInterface:   dbus.MakeVariant(login1Manager),
		dbus.FieldMember:      dbus.MakeVariant("PrepareForSleep"),
		dbus.FieldDestination: dbus.MakeVariant(source),
		dbus.FieldSignature:   dbus.MakeVariant(dbus.SignatureOf(true)),
	}, Body: []any{true}}
	if call := other.Send(unicast, nil); call.Err != nil {
		t.Fatal(call.Err)
	}
	if within(r.events, 500*time.Millisecond) {
		t.Fatal("a PrepareForSleep sent to this connection alone by another program was delivered")
	}
	logind.prepareForSleep(t, true)
	r.next(t, contract.PowerWillSleep).Allow()
}

// logind restarted under a new unique name (its delay locks outlive it): its signals still count.
func TestLogindFollowsARestartedLogind(t *testing.T) {
	addr := privateBus(t)
	first := startStandIn(t, addr, 5*time.Second)
	r, err := startSource(t, addr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.conn.ReleaseName(login1Name); err != nil {
		t.Fatal(err)
	}
	restarted := startStandIn(t, addr, 5*time.Second)
	time.Sleep(200 * time.Millisecond) // NameOwnerChanged reaches the source
	restarted.prepareForSleep(t, true)
	r.next(t, contract.PowerWillSleep).Allow()
}

// A lost connection is made again and the lock taken again; the next sleep is still held.
func TestLogindConnectsAgain(t *testing.T) {
	addr := privateBus(t)
	logind := startStandIn(t, addr, 5*time.Second)
	r, err := startSource(t, addr)
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	first := r.conns[0]
	r.mu.Unlock()
	_ = first.Close()
	if !within(logind.released, 3*time.Second) {
		t.Fatal("the old lock was kept after the connection was lost")
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(logind.inhibits()) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the lock was not taken again after the connection was lost")
		}
		time.Sleep(50 * time.Millisecond)
	}
	logind.prepareForSleep(t, true)
	r.next(t, contract.PowerWillSleep).Allow()
	if !within(logind.released, 3*time.Second) {
		t.Fatal("the new lock was not let go")
	}
}

// Without logind, or with the lock refused (no polkit), there is no source: sessions move by lease
// expiry (D-186).
func TestLogindAbsentOrRefused(t *testing.T) {
	addr := privateBus(t)
	if _, err := startSource(t, addr); err == nil {
		t.Fatal("a source without logind on the bus")
	}
	startStandIn(t, addr, 5*time.Second, true)
	if _, err := startSource(t, addr); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("a refused lock: %v", err)
	}
}
