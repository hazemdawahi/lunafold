//go:build lunafold_tray

package tray

import (
	"context"
	"sync"
	"time"

	"fyne.io/systray"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Run shows the tray until Quit is clicked or ctx ends. systray needs the main thread on macOS,
// so Run must be called from the main goroutine.
func Run(ctx context.Context, d Daemon) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	systray.Run(func() { ready(ctx, cancel, d) }, func() {})
	return nil
}

func ready(ctx context.Context, cancel context.CancelFunc, d Daemon) {
	systray.SetTitle("Lunafold")
	systray.SetTooltip("Lunafold")
	status := systray.AddMenuItem("Starting...", "")
	status.Disable()
	notes := make([]*systray.MenuItem, MaxNotes)
	for i := range notes {
		notes[i] = systray.AddMenuItem("", "")
		notes[i].Disable()
		notes[i].Hide()
	}
	systray.AddSeparator()
	modes := []contract.Mode{contract.ModeAuto, contract.ModeLaptop, contract.ModeCloud}
	modeItems := map[contract.Mode]*systray.MenuItem{}
	for _, m := range modes {
		modeItems[m] = systray.AddMenuItemCheckbox("Mode: "+string(m), "lunafold mode "+string(m), false)
	}
	systray.AddSeparator()
	pause := systray.AddMenuItem("Pause syncing", "lunafold sync pause/resume")
	quit := systray.AddMenuItem("Quit tray", "")

	var mu sync.Mutex
	var cur Menu
	show := func(m Menu) {
		mu.Lock()
		cur = m
		mu.Unlock()
		systray.SetTitle(m.Title)
		status.SetTitle(m.Status)
		for i, it := range notes {
			if i < len(m.Notes) {
				it.SetTitle(m.Notes[i])
				it.Show()
			} else {
				it.Hide()
			}
		}
		for mode, it := range modeItems {
			if mode == m.Mode {
				it.Check()
			} else {
				it.Uncheck()
			}
			if m.CanAct {
				it.Enable()
			} else {
				it.Disable()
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
			case <-modeItems[contract.ModeAuto].ClickedCh:
				act(string(contract.ModeAuto))
			case <-modeItems[contract.ModeLaptop].ClickedCh:
				act(string(contract.ModeLaptop))
			case <-modeItems[contract.ModeCloud].ClickedCh:
				act(string(contract.ModeCloud))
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
