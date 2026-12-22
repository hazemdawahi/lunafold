//go:build darwin && cgo

package power

/*
#cgo LDFLAGS: -framework IOKit -framework CoreFoundation -framework CoreGraphics
#include <IOKit/pwr_mgt/IOPMLib.h>
#include <IOKit/IOMessage.h>
#include <CoreGraphics/CoreGraphics.h>
#include <dispatch/dispatch.h>

extern void lunafoldPowerMessage(unsigned int type, long arg);

static io_connect_t lf_root = 0;
static IONotificationPortRef lf_port = NULL;
static io_object_t lf_notifier = 0;

static void lf_callback(void *refcon, io_service_t service, natural_t type, void *arg) {
	lunafoldPowerMessage((unsigned int)type, (long)arg);
}

static int lf_start(void) {
	lf_root = IORegisterForSystemPower(NULL, &lf_port, lf_callback, &lf_notifier);
	if (lf_root == 0) {
		return -1;
	}
	IONotificationPortSetDispatchQueue(lf_port, dispatch_get_global_queue(DISPATCH_QUEUE_PRIORITY_DEFAULT, 0));
	return 0;
}

static void lf_allow(long arg) {
	IOAllowPowerChange(lf_root, arg);
}

static int lf_display_asleep(void) {
	return CGDisplayIsAsleep(CGMainDisplayID()) ? 1 : 0;
}

static double lf_idle_seconds(void) {
	return CGEventSourceSecondsSinceLastEventType(kCGEventSourceStateHIDSystemState, kCGAnyInputEventType);
}
*/
import "C"

import (
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// IOKit message types (IOKit/IOMessage.h).
const (
	msgCanSystemSleep     = 0xe0000270
	msgSystemWillSleep    = 0xe0000280
	msgSystemHasPoweredOn = 0xe0000300
)

type iokitSource struct {
	hub    *Hub
	budget time.Duration
	log    *slog.Logger

	mu     sync.Mutex
	asleep bool
	waking chan struct{} // closed to stop the wake classifier
}

var (
	active   *iokitSource
	activeMu sync.Mutex
)

// Start starts the IOKit source: macOS announces every sleep, and the budget is the whole
// sleepFlushBudgetMs.
func Start(h *Hub, budget time.Duration, log *slog.Logger) (Source, error) {
	if err := StartIOKit(h, budget, log); err != nil {
		return Source{Name: "none"}, err
	}
	return Source{Name: "iokit", Announces: true, Budget: budget}, nil
}

// StartIOKit registers for system power notifications (one per process). will-sleep is answered
// with IOAllowPowerChange once every subscriber allowed it or budget passed; a wake is a full
// wake (did_wake) when the main display is on, else dark_wake until the display comes on.
func StartIOKit(h *Hub, budget time.Duration, log *slog.Logger) error {
	activeMu.Lock()
	defer activeMu.Unlock()
	if active != nil {
		return errors.New("power: IOKit source already started")
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	active = &iokitSource{hub: h, budget: budget, log: log}
	if C.lf_start() != 0 {
		active = nil
		return errors.New("power: IORegisterForSystemPower failed")
	}
	return nil
}

// systemIdle is the time since the last event of a keyboard, a mouse or a trackpad; reading it needs no permission.
func systemIdle() (time.Duration, bool) {
	return time.Duration(float64(C.lf_idle_seconds()) * float64(time.Second)), true
}

//export lunafoldPowerMessage
func lunafoldPowerMessage(typ C.uint, arg C.long) {
	activeMu.Lock()
	s := active
	activeMu.Unlock()
	if s == nil {
		return
	}
	switch uint32(typ) {
	case msgCanSystemSleep:
		C.lf_allow(arg)
	case msgSystemWillSleep:
		s.willSleep(int64(arg))
	case msgSystemHasPoweredOn:
		s.poweredOn()
	}
}

func (s *iokitSource) willSleep(arg int64) {
	s.mu.Lock()
	s.asleep = true
	if s.waking != nil {
		close(s.waking)
		s.waking = nil
	}
	s.mu.Unlock()
	s.log.Info("system will sleep")
	done := s.hub.Dispatch(contract.PowerWillSleep, s.budget)
	go func() {
		<-done
		C.lf_allow(C.long(arg))
	}()
}

// poweredOn classifies the wake: display on → did_wake; else dark wake, polled until the display
// comes on or the system sleeps again.
func (s *iokitSource) poweredOn() {
	s.mu.Lock()
	s.asleep = false
	stop := make(chan struct{})
	s.waking = stop
	s.mu.Unlock()
	go func() {
		dark := false
		for {
			if C.lf_display_asleep() == 0 {
				s.log.Info("system woke (full wake)")
				s.hub.Dispatch(contract.PowerDidWake, 0)
				return
			}
			if !dark {
				dark = true
				s.log.Info("system woke (dark wake)")
				s.hub.Dispatch(contract.PowerDarkWake, 0)
			}
			select {
			case <-stop:
				return
			case <-time.After(time.Second):
			}
		}
	}()
}
