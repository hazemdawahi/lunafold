//go:build lunafold_tray

package tray

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/systray"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Run shows the tray until Quit is clicked or ctx ends. systray needs the main thread on macOS,
// so Run must be called from the main goroutine.
func Run(ctx context.Context, d Daemon) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var shown, late atomic.Bool
	if runtime.GOOS == "windows" { // at sign-in the taskbar can be missing for a moment, and systray does not try again
		defer time.AfterFunc(contract.WindowsTaskbarWaitMs*time.Millisecond, func() {
			if !shown.Load() {
				late.Store(true)
				systray.Quit()
			}
		}).Stop()
	}
	systray.Run(func() { shown.Store(true); ready(ctx, cancel, d) }, func() {})
	if late.Load() {
		return errors.New("Windows has no taskbar yet") // the supervisor starts the tray again
	}
	return nil
}

func ready(ctx context.Context, cancel context.CancelFunc, d Daemon) {
	systray.SetTitle("Lunafold")
	systray.SetTooltip("Lunafold")
	look(Menu{Status: "Starting..."})
	status := systray.AddMenuItem("Starting...", "")
	status.Disable()
	notes := make([]*systray.MenuItem, MaxNotes)
	for i := range notes {
		notes[i] = systray.AddMenuItem("", "")
		notes[i].Disable()
		notes[i].Hide()
	}
	systray.AddSeparator()
	pause := systray.AddMenuItem("Pause syncing", "lunafold sync pause/resume")
	quit := systray.AddMenuItem("Quit tray", "")

	var mu sync.Mutex
	var cur Menu
	begun, answered := time.Now(), false
	show := func(m Menu) {
		if answered = answered || m.CanAct; !answered && time.Since(begun) < contract.DaemonStartingMs*time.Millisecond {
			return // at sign-in the daemon starts with the tray
		}
		mu.Lock()
		cur = m
		mu.Unlock()
		systray.SetTitle(m.Title)
		look(m)
		status.SetTitle(m.Status)
		for i, it := range notes {
			if i < len(m.Notes) {
				it.SetTitle(m.Notes[i])
				it.Show()
			} else {
				it.Hide()
			}
		}
		if m.Paused {
			pause.SetTitle("Resume syncing")
		} else {
			pause.SetTitle("Pause syncing")
		}
		if m.CanAct {
			pause.Enable()
		} else {
			pause.Disable()
		}
	}
	act := func(action string) {
		actx, done := context.WithTimeout(ctx, 30*time.Second)
		defer done()
		if err := Act(actx, d, action); err != nil {
			status.SetTitle("Could not " + action + ": " + err.Error())
		}
	}
	go Follow(ctx, d, show, 2*time.Second)
	go func() {
		for {
			select {
			case <-ctx.Done():
				systray.Quit()
				return
			case <-quit.ClickedCh:
				cancel()
			case <-pause.ClickedCh:
				mu.Lock()
				paused := cur.Paused
				mu.Unlock()
				if paused {
					act("resume")
				} else {
					act("pause")
				}
			}
		}
	}()
}
