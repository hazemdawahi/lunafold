package power

import (
	"log/slog"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Windows tells a program of sleep, the lid and sign-out in messages to a window. The numbers are
// winuser.h's.
const (
	wmClose            = 0x0010
	wmQueryEndSession  = 0x0011
	wmEndSession       = 0x0016
	wmPowerBroadcast   = 0x0218
	pbtSuspend         = 0x0004 // PBT_APMSUSPEND
	pbtResumeSuspend   = 0x0007 // PBT_APMRESUMESUSPEND: somebody is at the PC
	pbtResumeAutomatic = 0x0012 // PBT_APMRESUMEAUTOMATIC: every resume, first
	pbtSettingChange   = 0x8013 // PBT_POWERSETTINGCHANGE

	endSessionCloseApp = 0x1 // ENDSESSION_CLOSEAPP: an installer wants a file that this program has open
)

// setting is a power setting whose value Windows tells.
type setting string

const (
	settingLid     setting = "lid"     // GUID_LIDSWITCH_STATE_CHANGE: 0 closed, 1 open
	settingDisplay setting = "display" // GUID_SESSION_DISPLAY_STATUS: 0 off, 1 on, 2 dimmed
)

// notices turns the messages of a PC's hidden window into power events (D-429), one after another. It
// asks Windows nothing itself, so every system can test it.
type notices struct {
	hub     *Hub
	log     *slog.Logger
	standby bool          // Modern Standby, not classic sleep
	budget  time.Duration // of a will_sleep (windowsSleepBudget)
	lidActs func() bool   // whether the PC does anything now when its lid closes

	mu      sync.Mutex         // the end of the wait for a suspend comes from a goroutine of its own
	told    map[setting]uint32 // the value of each setting as told last
	dark    bool               // the PC resumed and nobody was seen at it since
	ending  <-chan struct{}    // closes when a sign-out may go on
	handled <-chan struct{}    // closes once everybody handled the event before
	settled chan struct{}      // ends the wait for a suspend (expectSuspend); nil: none runs
}

// message handles one message; changed and value belong to pbtSettingChange. false: the message is
// none of these. The window answers when this returns.
func (n *notices) message(msg, wparam, lparam uintptr, changed setting, value uint32) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	switch {
	case msg == wmClose: // Windows' own answer would close the window, and the daemon would run on without notices
	case msg == wmQueryEndSession && lparam&endSessionCloseApp != 0:
		// Nobody signs out. When the installer insists, it ends the daemon, and the supervisor starts it again.
		// https://learn.microsoft.com/en-us/windows/win32/rstmgr/guidelines-for-applications
		n.log.Info("an installer asked Lunafold to close; it goes on")
	case msg == wmQueryEndSession: // to be answered at once; wmEndSession is what waits
		n.settle()
		n.log.Info("Windows signs out or shuts down")
		n.ending = n.dispatch(contract.PowerWillShutdown, time.Duration(contract.WindowsShutdownBudgetMs)*time.Millisecond)
	case msg == wmEndSession:
		if n.ending == nil {
			break
		}
		<-n.ending
		n.ending = nil
		if wparam == 0 {
			n.log.Info("the sign-out was called off")
			n.dispatch(contract.PowerDidWake, 0)
		}
	case msg != wmPowerBroadcast:
		return false
	case wparam == pbtSuspend:
		n.settle()
		n.sleep("suspend")
	case wparam == pbtResumeAutomatic:
		n.settle()
		n.dark = true
		n.log.Info("system woke (dark wake)")
		n.dispatch(contract.PowerDarkWake, 0)
	case wparam == pbtResumeSuspend:
		n.wake("resume")
	case wparam == pbtSettingChange:
		n.changed(changed, value)
	default:
		return false
	}
	return true
}

// changed handles the value of a setting. Windows tells each one's value right after the
// registration, which is no change: a laptop at a desk can start with its lid closed.
// https://learn.microsoft.com/en-us/windows/win32/api/powersetting/nf-powersetting-powersettingregisternotification#remarks
func (n *notices) changed(s setting, value uint32) {
	old, known := n.told[s]
	n.told[s] = value
	if !known || old == value {
		return
	}
	switch {
	case s == settingLid && value == 0 && n.lidActs():
		if n.sleep("lid") {
			n.expectSuspend()
		}
	case value == 1:
		n.wake(string(s))
	case s == settingDisplay && value == 0 && n.standby:
		if sleeping, _ := n.hub.powerState(); !sleeping {
			n.dispatch(contract.PowerDisplayOff, 0)
		}
	}
}

// dispatch gives out an event once everybody handled the one before. The handlers of two events run
// side by side, and the engine goes offline at the end of a sleep's, which may outlast the budget: a
// wake that overtook it would leave the PC offline until its next sleep.
func (n *notices) dispatch(kind contract.PowerEventKind, budget time.Duration) (done <-chan struct{}) {
	if n.handled != nil {
		<-n.handled
	}
	done, n.handled = n.hub.dispatch(kind, budget, false)
	return done
}

// sleep announces a sleep that was not announced yet and returns when everybody is ready for it or
// the budget is over: classic sleep begins once every window answered pbtSuspend, or after about two
// seconds. Modern Standby pauses the daemon after its own few seconds, whatever the window does.
// https://learn.microsoft.com/en-us/windows/win32/power/pbt-apmsuspend#remarks
func (n *notices) sleep(notice string) (announced bool) {
	if sleeping, _ := n.hub.powerState(); sleeping {
		return false
	}
	n.log.Info("system will sleep", "notice", notice, "budgetMs", n.budget.Milliseconds())
	<-n.dispatch(contract.PowerWillSleep, n.budget)
	return true
}

// expectSuspend waits for the suspend that a closed lid announces. When none comes the PC stays on, and
// that counts as a wake: Modern Standby goes no further while somebody uses the PC over Remote Desktop,
// or while a program asks it to stay on.
// https://learn.microsoft.com/en-us/windows-hardware/design/device-experiences/prepare-software-for-modern-standby
func (n *notices) expectSuspend() {
	settled := make(chan struct{})
	n.settled = settled
	t := n.hub.clock.NewTimer(time.Duration(contract.WindowsLidSuspendWaitMs) * time.Millisecond)
	go func() {
		defer t.Stop()
		select {
		case <-settled:
			return
		case <-t.C():
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.settled == settled {
			n.wake("no suspend")
		}
	}()
}

// settle ends that wait: what follows says how the PC is.
func (n *notices) settle() {
	if n.settled != nil {
		close(n.settled)
		n.settled = nil
	}
}

// wake reports a full wake, once: several notices tell of the same one.
func (n *notices) wake(notice string) {
	n.settle()
	if sleeping, _ := n.hub.powerState(); !sleeping && !n.dark {
		return
	}
	n.dark = false
	n.log.Info("system woke (full wake)", "notice", notice)
	n.dispatch(contract.PowerDidWake, 0)
}

// windowsSleepBudget is SleepBudget under the notice Windows gives (D-429).
func windowsSleepBudget(limit time.Duration, standby bool) time.Duration {
	notice := contract.WindowsSuspendNoticeMs
	if standby {
		notice = contract.WindowsStandbyNoticeMs
	}
	return SleepBudget(limit, time.Duration(notice)*time.Millisecond)
}

// lidActs tells whether a PC does anything when its lid closes. The action is set apart for mains
// (ac) and battery (dc), and 0 is "do nothing"; line is SYSTEM_POWER_STATUS.ACLineStatus, 0 on battery.
func lidActs(line byte, ac, dc uint32) bool {
	if line == 0 {
		return dc != 0
	}
	return ac != 0
}
