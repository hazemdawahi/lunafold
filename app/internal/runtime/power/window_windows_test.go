package power

import (
	"log/slog"
	"os/exec"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var procSendMessage = user32.NewProc("SendMessageW")

// The hidden window gives what Windows sends it to the notices, and answers as Windows expects.
func TestWindowHearsTheNotices(t *testing.T) {
	r := newNoticeRig(true, true)
	window, err := openWindow(r.n)
	if err != nil {
		t.Fatal(err)
	}
	send := func(msg, wparam uintptr, s setting, value uint32) uintptr {
		var told *broadcastSetting
		if s != "" {
			told = &broadcastSetting{Setting: *toldSettings[s], Length: 4, Data: value}
		}
		answer, _, _ := procSendMessage.Call(window, msg, wparam, uintptr(unsafe.Pointer(told)))
		return answer
	}
	expect := func(what string, want contract.PowerEventKind) {
		t.Helper()
		select {
		case got := <-r.events:
			if got != want {
				t.Fatalf("%s: %s, want %s", what, got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: no event, want %s", what, want)
		}
	}
	send(wmPowerBroadcast, pbtSettingChange, settingLid, 1)
	if answer := send(wmPowerBroadcast, pbtSettingChange, settingLid, 0); answer != 1 {
		t.Fatalf("the lid's notice was answered with %d", answer)
	}
	expect("lid closed", contract.PowerWillSleep)
	if answer := send(wmPowerBroadcast, pbtSuspend, "", 0); answer != 1 {
		t.Fatalf("the suspend was answered with %d", answer)
	}
	send(wmPowerBroadcast, pbtResumeAutomatic, "", 0)
	expect("resume", contract.PowerDarkWake)
	send(wmPowerBroadcast, pbtResumeSuspend, "", 0)
	expect("somebody is there", contract.PowerDidWake)
	if answer := send(wmQueryEndSession, 0, "", 0); answer != 1 {
		t.Fatalf("the session may not end: %d", answer)
	}
	expect("sign-out", contract.PowerWillShutdown)
	if answer := send(wmEndSession, 1, "", 0); answer != 0 {
		t.Fatalf("WM_ENDSESSION was answered with %d", answer)
	}
	const null = 0
	if answer := send(null, 0, "", 0); answer != 0 {
		t.Fatalf("WM_NULL was answered with %d", answer)
	}
	// An installer asks the daemon to close: the window stays and still hears of sleep.
	if answer, _, _ := procSendMessage.Call(window, wmQueryEndSession, 0, endSessionCloseApp); answer != 1 {
		t.Fatalf("an installer was answered with %d", answer)
	}
	if answer := send(wmClose, 0, "", 0); answer != 0 {
		t.Fatalf("WM_CLOSE was answered with %d", answer)
	}
	send(wmPowerBroadcast, pbtSuspend, "", 0)
	expect("a sleep after the installer", contract.PowerWillSleep)
}

func TestStartOnWindows(t *testing.T) {
	limit := time.Duration(contract.SleepFlushBudgetMs) * time.Millisecond
	src, err := Start(NewHub(nil), limit, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Source{Name: "windows", Announces: true, Budget: windowsSleepBudget(limit, modernStandby())}); src != want {
		t.Fatalf("%+v, want %+v", src, want)
	}
	if err := runAtFullSpeed(); err != nil {
		t.Fatal(err)
	}
}

// Windows fills SYSTEM_POWER_CAPABILITIES only into a buffer that is large enough, which shows that
// the 76 bytes read here are the struct of winnt.h.
func TestPowerCapabilitiesHaveTheHeadersSize(t *testing.T) {
	ask := func(size uintptr) uintptr {
		var caps powerCapabilities
		status, _, _ := procCallNtPowerInformation.Call(4, 0, 0, uintptr(unsafe.Pointer(&caps)), size)
		return uintptr(uint32(status))
	}
	size := unsafe.Sizeof(powerCapabilities{})
	const bufferTooSmall = 0xc0000023
	if size != 76 || unsafe.Offsetof(powerCapabilities{}.AoAc) != 20 || ask(size) != 0 || ask(size-1) != bufferTooSmall {
		t.Fatalf("size %d: status %#x; one byte less: %#x", size, ask(size), ask(size-1))
	}
}

// The lid's action is what powercfg shows for the active power scheme; it ends with the two values,
// for mains and for battery, in every language.
func TestLidActionIsPowercfgs(t *testing.T) {
	out, err := exec.Command("powercfg", "/qh", "SCHEME_CURRENT", "SUB_BUTTONS", "LIDACTION").Output()
	if err != nil {
		t.Skipf("powercfg does not show the lid's action: %v", err)
	}
	values := regexp.MustCompile(`0x[0-9a-fA-F]{8}`).FindAllString(string(out), -1)
	if len(values) < 2 {
		t.Skipf("powercfg shows no lid action: %s", out)
	}
	ac, _ := strconv.ParseUint(values[len(values)-2], 0, 32)
	dc, _ := strconv.ParseUint(values[len(values)-1], 0, 32)
	got := lidActsNow()
	if onMains, onBattery := ac != 0, dc != 0; got != onMains && got != onBattery {
		t.Fatalf("the lid acts: %v; powercfg: mains %d, battery %d", got, ac, dc)
	}
}

// All three clocks run, and at the pace of the time of day.
func TestReadClocks(t *testing.T) {
	a := readClocks()
	time.Sleep(200 * time.Millisecond)
	b := readClocks()
	for name, ran := range map[string]time.Duration{"awake": b.mono - a.mono, "since the start": b.boot - a.boot, "time of day": b.wall - a.wall} {
		if ran < 150*time.Millisecond || ran > 5*time.Second {
			t.Errorf("%s: %s in 200 ms", name, ran)
		}
	}
	if b.mono > b.boot+time.Second {
		t.Errorf("awake for %s of %s", b.mono, b.boot)
	}
}

// The real window, with a daemon that takes its time over every event, as a flush does: whatever order the messages of a
// lid, a suspend and a wake come in, and however close together, the last thing the daemon hears is how the PC is.
func TestLastStateIsRightWithASlowHandler(t *testing.T) {
	const resumeCritical, statusChange = 0x0006, 0x000A // PBT_APMRESUMECRITICAL, no longer sent; PBT_APMPOWERSTATUSCHANGE, the charger
	type step struct {
		msg, wparam uintptr
		s           setting
		value       uint32
	}
	set := func(s setting, value uint32) step { return step{wmPowerBroadcast, pbtSettingChange, s, value} }
	power := func(wparam uintptr) step { return step{wmPowerBroadcast, wparam, "", 0} }
	closed, open, off, on := set(settingLid, 0), set(settingLid, 1), set(settingDisplay, 0), set(settingDisplay, 1)
	suspend, resume, somebody := power(pbtSuspend), power(pbtResumeAutomatic), power(pbtResumeSuspend)
	for _, c := range []struct {
		name  string
		steps []step
		last  contract.PowerEventKind
	}{
		{"the lid closes and opens", []step{closed, open}, contract.PowerDidWake},
		{"the lid closes, opens and closes", []step{closed, open, closed}, contract.PowerWillSleep},
		{"a sleep and the user's wake", []step{closed, off, suspend, resume, somebody, open, on}, contract.PowerDidWake},
		{"a sleep and a wake with the display first", []step{suspend, on, resume, somebody}, contract.PowerDidWake},
		{"a sleep, a wake by itself, a sleep", []step{suspend, resume, suspend}, contract.PowerDarkWake}, // it slept on for the user
		{"messages that say nothing", []step{suspend, power(statusChange), power(resumeCritical)}, contract.PowerWillSleep},
		{"a wake with the charger", []step{suspend, resume, power(statusChange), somebody}, contract.PowerDidWake},
		{"the display goes off", []step{off}, contract.PowerDisplayOff},
		{"the display goes off, then the PC sleeps", []step{off, suspend}, contract.PowerWillSleep},
	} {
		t.Run(c.name, func(t *testing.T) {
			var mu sync.Mutex
			var ended []contract.PowerEventKind
			hub := NewHub(nil)
			hub.Subscribe(func(ev contract.PowerEvent) {
				time.Sleep(5 * time.Millisecond) // longer than the budget below: the next message comes in the middle
				mu.Lock()
				ended = append(ended, ev.Kind)
				mu.Unlock()
				if ev.Allow != nil {
					ev.Allow()
				}
			})
			n := &notices{hub: hub, log: slog.New(slog.DiscardHandler), standby: true, budget: time.Millisecond,
				lidActs: func() bool { return true }, told: map[setting]uint32{}}
			window, err := openWindow(n)
			if err != nil {
				t.Fatal(err)
			}
			send := func(s step) {
				var told *broadcastSetting
				if s.s != "" {
					told = &broadcastSetting{Setting: *toldSettings[s.s], Length: 4, Data: s.value}
				}
				_, _, _ = procSendMessage.Call(window, s.msg, s.wparam, uintptr(unsafe.Pointer(told)))
			}
			for round := range 40 {
				for _, s := range append([]step{open, on, resume, somebody}, c.steps...) {
					send(s)
				}
				n.mu.Lock()
				handled := n.handled
				n.mu.Unlock()
				<-handled
				mu.Lock()
				last := ended[len(ended)-1]
				mu.Unlock()
				sleeping, _ := hub.powerState()
				if last != c.last || sleeping != (c.last == contract.PowerWillSleep || c.last == contract.PowerDarkWake) {
					t.Fatalf("round %d: the last event is %s, want %s; sleeping: %v; all: %v", round, last, c.last, sleeping, ended)
				}
			}
		})
	}
}

// A lid that closed without a suspend after it: the PC stays on, and says so after windowsLidSuspendWaitMs.
func TestLidWithoutASuspendEnds(t *testing.T) {
	r := newNoticeRig(true, true)
	window, err := openWindow(r.n)
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	for _, value := range []uint32{1, 0} {
		told := &broadcastSetting{Setting: *toldSettings[settingLid], Length: 4, Data: value}
		_, _, _ = procSendMessage.Call(window, wmPowerBroadcast, pbtSettingChange, uintptr(unsafe.Pointer(told)))
	}
	const wait = contract.WindowsLidSuspendWaitMs * time.Millisecond
	for _, want := range []contract.PowerEventKind{contract.PowerWillSleep, contract.PowerDidWake} {
		select {
		case got := <-r.events:
			if got != want {
				t.Fatalf("%s, want %s", got, want)
			}
		case <-time.After(wait + 5*time.Second):
			t.Fatalf("no %s", want)
		}
	}
	if took := time.Since(began); took < wait {
		t.Fatalf("awake again after %s, before %s", took, wait)
	}
}
