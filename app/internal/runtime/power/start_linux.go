//go:build linux

package power

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Start starts the Linux power sources (D-184, D-186): the freeze watch always, and logind's delay
// lock with PrepareForSleep where logind answers and grants the lock, except in WSL 2, where
// Windows pauses this Linux without a signal. Without logind the source is none: sessions move by
// lease expiry (handoff.md §4), and the log says so once. limit is sleepFlushBudgetMs.
func Start(h *Hub, limit time.Duration, log *slog.Logger) (Source, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	ctx := context.Background()
	startFreezeWatch(ctx, h, log)
	osRelease, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	_, interopErr := os.Stat("/proc/sys/fs/binfmt_misc/WSLInterop")
	if isWSL(os.Getenv("WSL_DISTRO_NAME"), string(osRelease), interopErr == nil) {
		log.Info("WSL 2: Windows gives this Linux no warning before sleep; sessions move by lease expiry")
		return Source{Name: "none"}, nil
	}
	budget, err := startLogind(ctx, h, limit, log, func() (*dbus.Conn, error) { return dbus.ConnectSystemBus() })
	if err != nil {
		log.Info("no warning before sleep: sessions move by lease expiry", "error", err.Error())
		return Source{Name: "none"}, nil
	}
	return Source{Name: "logind", Announces: true, Budget: budget}, nil
}

// startFreezeWatch reads the three clocks every freezeTick until ctx ends.
func startFreezeWatch(ctx context.Context, h *Hub, log *slog.Logger) {
	w := &freezeWatch{hub: h, limit: time.Duration(contract.FreezeDetectMs) * time.Millisecond, tick: freezeTick, log: log}
	go func() {
		t := time.NewTicker(freezeTick)
		defer t.Stop()
		w.step(readClocks())
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				w.step(readClocks())
			}
		}
	}()
}

func readClocks() clockReading {
	return clockReading{mono: clockNow(unix.CLOCK_MONOTONIC), boot: clockNow(unix.CLOCK_BOOTTIME), wall: clockNow(unix.CLOCK_REALTIME)}
}

func clockNow(id int32) time.Duration {
	var ts unix.Timespec
	if err := unix.ClockGettime(id, &ts); err != nil {
		return 0
	}
	return time.Duration(ts.Nano())
}
