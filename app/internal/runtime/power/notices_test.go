package power

import (
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// noticeRig is a PC's notices with a subscriber that is ready for every sleep at once.
type noticeRig struct {
	n      *notices
	events chan contract.PowerEventKind
}

func newNoticeRig(standby, lidActs bool) *noticeRig {
	r := &noticeRig{events: make(chan contract.PowerEventKind, 16)}
	hub := NewHub(nil)
	hub.Subscribe(func(ev contract.PowerEvent) {
		r.events <- ev.Kind
		if ev.Allow != nil {
			ev.Allow()
		}
	})
	r.n = &notices{hub: hub, log: slog.New(slog.DiscardHandler), standby: standby, budget: time.Minute,
		lidActs: func() bool { return lidActs }, told: map[setting]uint32{}}
	return r
}

func TestWindowsNotices(t *testing.T) {
	const (
		sleep, wake, dark = contract.PowerWillSleep, contract.PowerDidWake, contract.PowerDarkWake
		off, shutdown     = contract.PowerDisplayOff, contract.PowerWillShutdown
	)
	setTo := func(s setting, v uint32) func(*notices) bool {
		return func(n *notices) bool { return n.message(wmPowerBroadcast, pbtSettingChange, 0, s, v) }
	}
	send := func(msg, wparam uintptr) func(*notices) bool {
		return func(n *notices) bool { return n.message(msg, wparam, 0, "", 0) }
	}
	lidClosed, lidOpen := setTo(settingLid, 0), setTo(settingLid, 1)
	displayOff, displayOn, displayDimmed := setTo(settingDisplay, 0), setTo(settingDisplay, 1), setTo(settingDisplay, 2)
	suspend, resume, somebody := send(wmPowerBroadcast, pbtSuspend), send(wmPowerBroadcast, pbtResumeAutomatic), send(wmPowerBroadcast, pbtResumeSuspend)
	signOut, ends, calledOff := send(wmQueryEndSession, 0), send(wmEndSession, 1), send(wmEndSession, 0)

	type step struct {
		notice func(*notices) bool
		want   contract.PowerEventKind // "": none
	}
	for _, c := range []struct {
		name             string
		standby, lidActs bool
		steps            []step
	}{
		{"classic sleep, by the lid", false, true, []step{{lidOpen, ""}, {displayOn, ""}, {lidClosed, sleep}, {suspend, ""}, {displayOff, ""},
			{resume, dark}, {lidOpen, wake}, {displayOn, ""}, {somebody, ""}}},
		{"classic sleep, from the menu", false, true, []step{{lidOpen, ""}, {displayOn, ""}, {suspend, sleep}, {resume, dark}, {somebody, wake}, {displayOn, ""}}},
		{"Modern Standby, by the lid", true, true, []step{{lidOpen, ""}, {displayOn, ""}, {lidClosed, sleep}, {displayOff, ""}, {suspend, ""},
			{resume, dark}, {suspend, ""}, {resume, dark}, {displayOn, wake}, {lidOpen, ""}, {somebody, ""}}},
		{"Modern Standby, when idle", true, true, []step{{displayOn, ""}, {displayDimmed, ""}, {displayOff, off}, {suspend, sleep}, {resume, dark}, {displayOn, wake}, {somebody, ""}}},
		{"the display goes off and on, and the PC stays on", true, true, []step{{displayOn, ""}, {displayOff, off}, {displayOn, ""}, {displayOff, off}}},
		{"the display goes off on a PC with classic sleep", false, true, []step{{displayOn, ""}, {displayOff, ""}, {displayOn, ""}}},
		{"the lid does nothing", true, false, []step{{lidOpen, ""}, {displayOn, ""}, {lidClosed, ""}, {lidOpen, ""}, {lidClosed, ""}, {suspend, sleep}}},
		{"the lid opens again before the PC sleeps", false, true, []step{{lidOpen, ""}, {lidClosed, sleep}, {lidOpen, wake}, {lidClosed, sleep}}},
		{"started with the lid closed, at a desk", true, true, []step{{lidClosed, ""}, {displayOn, ""}, {lidClosed, ""}, {lidOpen, ""}, {lidClosed, sleep}}},
		{"started with the display off", true, true, []step{{displayOff, ""}, {displayOff, ""}, {displayOn, ""}, {displayOff, off}}},
		{"a sleep without a notice, as with an empty battery", false, true, []step{{displayOn, ""}, {resume, dark}, {somebody, wake}, {somebody, ""}}},
		{"sign-out", false, true, []step{{signOut, shutdown}, {ends, ""}}},
		{"a sign-out called off, then another", false, true, []step{{signOut, shutdown}, {calledOff, wake}, {signOut, shutdown}, {ends, ""}}},
		{"the end of a session nobody asked about", false, true, []step{{calledOff, ""}, {ends, ""}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newNoticeRig(c.standby, c.lidActs)
			for i, s := range c.steps {
				if !s.notice(r.n) {
					t.Fatalf("notice %d was not handled", i+1)
				}
				if s.want == "" {
					continue
				}
				select {
				case got := <-r.events:
					if got != s.want {
						t.Fatalf("notice %d: %s, want %s", i+1, got, s.want)
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("notice %d: no event, want %s", i+1, s.want)
				}
			}
			select {
			case got := <-r.events:
				t.Fatalf("one event too many: %s", got)
			case <-time.After(20 * time.Millisecond):
			}
		})
	}

	n := newNoticeRig(true, true).n
	const paint, powerStatusChange = 0x000f, 0x000a
	if n.message(paint, 0, 0, "", 0) || n.message(wmPowerBroadcast, powerStatusChange, 0, "", 0) {
		t.Fatal("a message of no interest was taken")
	}
}

// The window answers a notice of sleep, and the end of a session, once everybody is ready or the
// budget is over, and the question whether the session may end at once.
func TestWindowsWaitsForTheAnswer(t *testing.T) {
	budget := windowsSleepBudget(time.Duration(contract.SleepFlushBudgetMs)*time.Millisecond, false)
	for _, c := range []struct {
		name   string
		msg    uintptr
		wparam uintptr
		budget time.Duration
	}{
		{"sleep", wmPowerBroadcast, pbtSuspend, budget},
		{"sign-out", wmEndSession, 1, time.Duration(contract.WindowsShutdownBudgetMs) * time.Millisecond},
	} {
		for _, ready := range []bool{true, false} {
			clock := tellingClock{fakes.NewClock(time.Unix(1_800_000_000, 0)), make(chan struct{}, 1)}
			hub := NewHub(clock)
			events := make(chan contract.PowerEvent, 1)
			hub.Subscribe(func(ev contract.PowerEvent) { events <- ev })
			n := &notices{hub: hub, log: slog.New(slog.DiscardHandler), budget: budget, told: map[setting]uint32{}}
			if c.msg == wmEndSession {
				n.message(wmQueryEndSession, 0, 0, "", 0) // returns although nobody is ready
			}
			answered := make(chan struct{})
			go func() { n.message(c.msg, c.wparam, 0, "", 0); close(answered) }()
			ev := <-events
			<-clock.timers // the budget runs
			if clock.Advance(c.budget - time.Millisecond); isClosed(answered, 20*time.Millisecond) {
				t.Fatalf("%s: answered before anybody was ready", c.name)
			}
			if ready {
				ev.Allow()
			} else {
				clock.Advance(time.Millisecond)
			}
			if !isClosed(answered, 5*time.Second) {
				t.Fatalf("%s, ready %v: no answer", c.name, ready)
			}
		}
	}
}

// The engine goes offline at the end of what it does for a sleep. Its own budget starts later than the
// window's, so a lid that opens again just then must not wake it before that: the PC would stay offline.
func TestWindowsWakesNobodyBeforeTheSleepIsHandled(t *testing.T) {
	var online atomic.Bool
	budgetOver, woke := make(chan struct{}), make(chan struct{}, 1)
	hub := NewHub(nil)
	hub.Subscribe(func(ev contract.PowerEvent) {
		switch ev.Kind {
		case contract.PowerWillSleep:
			<-budgetOver
			ev.Allow()
			online.Store(false)
		case contract.PowerDidWake:
			online.Store(true)
			woke <- struct{}{}
		}
	})
	n := &notices{hub: hub, log: slog.New(slog.DiscardHandler), budget: time.Millisecond, lidActs: func() bool { return true },
		told: map[setting]uint32{settingLid: 1}}
	n.message(wmPowerBroadcast, pbtSettingChange, 0, settingLid, 0)
	go n.message(wmPowerBroadcast, pbtSettingChange, 0, settingLid, 1)
	if isClosed(woke, 50*time.Millisecond) {
		t.Fatal("a wake while the sleep is still handled")
	}
	close(budgetOver)
	if !isClosed(woke, 5*time.Second) || !online.Load() {
		t.Fatalf("online after the wake: %v", online.Load())
	}
}

// A lid closes and Windows does not suspend the PC, as while somebody uses it over Remote Desktop. After a
// while that counts as a wake, and a suspend that comes later is a sleep of its own.
func TestWindowsLidClosesAndThePCStaysOn(t *testing.T) {
	const sleep, wake, dark, shutdown = contract.PowerWillSleep, contract.PowerDidWake, contract.PowerDarkWake, contract.PowerWillShutdown
	wait := time.Duration(contract.WindowsLidSuspendWaitMs) * time.Millisecond
	type step struct {
		msg, wparam uintptr
		lid         uint32
		want        contract.PowerEventKind
	}
	closed, opened := step{wmPowerBroadcast, pbtSettingChange, 0, sleep}, step{wmPowerBroadcast, pbtSettingChange, 1, wake}
	for name, c := range map[string]struct {
		steps []step
		after contract.PowerEventKind // once the wait is over; "": nothing
	}{
		"nothing follows":           {[]step{closed}, wake},
		"it opened and closed":      {[]step{closed, opened, closed}, wake},
		"the PC sleeps":             {[]step{closed, {wmPowerBroadcast, pbtSuspend, 0, ""}}, ""},
		"it slept, and woke dark":   {[]step{closed, {wmPowerBroadcast, pbtResumeAutomatic, 0, dark}}, ""},
		"it opened":                 {[]step{closed, opened}, ""},
		"the PC is shut down":       {[]step{closed, {wmQueryEndSession, 0, 0, shutdown}}, ""},
		"the lid closed in a sleep": {[]step{{wmPowerBroadcast, pbtSuspend, 0, sleep}, {wmPowerBroadcast, pbtSettingChange, 0, ""}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := newNoticeRig(true, true)
			clock := fakes.NewClock(time.Unix(1_800_000_000, 0))
			r.n.hub.clock, r.n.told = clock, map[setting]uint32{settingLid: 1}
			expect := func(want contract.PowerEventKind) {
				t.Helper()
				select {
				case got := <-r.events:
					if got != want {
						t.Fatalf("%s, want %q", got, want)
					}
				case <-time.After(map[bool]time.Duration{true: 20 * time.Millisecond, false: 5 * time.Second}[want == ""]):
					if want != "" {
						t.Fatalf("no event, want %s", want)
					}
				}
			}
			for _, s := range c.steps {
				r.n.message(s.msg, s.wparam, 0, settingLid, s.lid)
				expect(s.want)
			}
			clock.Advance(wait - time.Millisecond)
			expect("")
			clock.Advance(time.Millisecond)
			expect(c.after)
			if name == "nothing follows" {
				r.n.message(wmPowerBroadcast, pbtSuspend, 0, "", 0)
				expect(sleep)
			}
			clock.Advance(2 * wait)
			expect("")
		})
	}
}

// An installer that wants a file the daemon has open asks its window to close, with the messages of a
// sign-out. Nobody signs out: the sessions go on, and so does the window.
func TestWindowsInstallerAsksToClose(t *testing.T) {
	const closeApp, logoff = 0x1, 0x80000000
	r := newNoticeRig(true, true)
	for _, m := range [][3]uintptr{{wmQueryEndSession, 0, closeApp}, {wmEndSession, 1, closeApp}, {wmClose, 0, 0}} {
		if !r.n.message(m[0], m[1], m[2], "", 0) {
			t.Fatalf("message %#x was left to Windows, which would close the window", m[0])
		}
	}
	select {
	case got := <-r.events:
		t.Fatalf("an installer's request became %s", got)
	case <-time.After(50 * time.Millisecond):
	}
	r.n.message(wmQueryEndSession, 0, logoff, "", 0)
	if got := <-r.events; got != contract.PowerWillShutdown {
		t.Fatalf("a sign-out became %s", got)
	}
}

// tellingClock tells when a timer was made.
type tellingClock struct {
	*fakes.Clock
	timers chan struct{}
}

func (c tellingClock) NewTimer(d time.Duration) contract.Timer {
	defer func() { c.timers <- struct{}{} }()
	return c.Clock.NewTimer(d)
}

func isClosed(ch <-chan struct{}, within time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(within):
		return false
	}
}

func TestWindowsSleepBudget(t *testing.T) {
	const ms = time.Millisecond
	for _, c := range []struct {
		limit   time.Duration
		standby bool
		want    time.Duration
	}{
		{20 * time.Second, false, 1500 * ms},
		{20 * time.Second, true, 3000 * ms},
		{2 * time.Second, true, 2000 * ms}, // a lower sleepFlushBudgetMs counts
	} {
		if got := windowsSleepBudget(c.limit, c.standby); got != c.want {
			t.Errorf("limit %s, Modern Standby %v: %s, want %s", c.limit, c.standby, got, c.want)
		}
	}
}

func TestLidActs(t *testing.T) {
	const battery, mains, unknown = 0, 1, 255
	const nothing, sleep, hibernate, shutDown = 0, 1, 2, 3
	for _, c := range []struct {
		line   byte
		ac, dc uint32
		want   bool
	}{
		{mains, nothing, sleep, false}, {battery, nothing, sleep, true}, {mains, sleep, nothing, true}, {battery, sleep, nothing, false},
		{mains, hibernate, nothing, true}, {battery, nothing, shutDown, true}, {unknown, sleep, nothing, true}, {unknown, nothing, sleep, false},
	} {
		if got := lidActs(c.line, c.ac, c.dc); got != c.want {
			t.Errorf("line %d, mains %d, battery %d: %v", c.line, c.ac, c.dc, got)
		}
	}
}
