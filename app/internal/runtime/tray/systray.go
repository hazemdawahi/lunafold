//go:build lunafold_tray

package tray

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/systray"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// Run shows the tray until Quit is clicked or ctx ends. systray needs the main thread on macOS,
// so Run must be called from the main goroutine. openYes opens the page of what waits for the person, and returns at once.
func Run(ctx context.Context, d Daemon, openYes func()) error {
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
	systray.Run(func() { shown.Store(true); ready(ctx, cancel, d, openYes) }, func() {})
	if late.Load() {
		return errors.New("Windows has no taskbar yet") // the supervisor starts the tray again
	}
	return nil
}

func ready(ctx context.Context, cancel context.CancelFunc, d Daemon, openYes func()) {
	systray.SetTitle("Lunafold")
	systray.SetTooltip("Lunafold")
	look(Menu{Status: "Starting..."})
	waits := systray.AddMenuItem("", "lunafold yes") // above all others
	waits.Hide()
	status := systray.AddMenuItem("Starting...", "")
	status.Disable()
	notes := make([]*systray.MenuItem, MaxNotes+1)
	for i := range notes {
		notes[i] = systray.AddMenuItem("", "")
		notes[i].Disable()
		notes[i].Hide()
	}
	systray.AddSeparator()
	addOpen(ctx, status)
	list := NewProjects(d)
	list.OpenYes = openYes
	projects := addProjects(ctx, list)
	pause := systray.AddMenuItem(Menu{}.PauseItem(), "lunafold sync pause/resume")
	quit := systray.AddMenuItem("Quit (lunafold tray brings it back)", "")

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
		if m.Yes != "" {
			waits.SetTitle(m.Yes)
			waits.Show()
		} else {
			waits.Hide()
		}
		status.SetTitle(m.Status)
		for i, it := range notes {
			if i < len(m.Notes) {
				it.SetTitle(m.Notes[i])
				it.Show()
			} else {
				it.Hide()
			}
		}
		pause.SetTitle(m.PauseItem())
		projects(m)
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
			status.SetTitle("Could not " + action + ": " + statustext.Why(err))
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
			case <-waits.ClickedCh:
				openYes()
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

// item is one entry of the menu that is touched only when it says something else: the system draws an open menu anew each time.
type item struct {
	*systray.MenuItem
	text string // "" hidden
}

func newItem(in *systray.MenuItem, clicks bool) *item {
	it := &item{MenuItem: in.AddSubMenuItem("", "")}
	if !clicks {
		it.Disable()
	}
	it.Hide()
	return it
}

func (it *item) say(text string) {
	if text == it.text {
		return
	}
	if text == "" {
		it.Hide()
	} else {
		it.SetTitle(text)
		if it.text == "" {
			it.Show()
		}
	}
	it.text = text
}

// addProjects adds the submenu with all its places, and returns what each new status is told to.
func addProjects(ctx context.Context, p *Projects) func(m Menu) {
	type place struct {
		row, line, keep, again, ask, yes *item
		notes                            [MaxRowNotes]*item
		shown                            Row
	}
	// On a Mac an item is off while one above it is, and stays off for good when it was made or told something in that time. So
	// "Projects" is on whenever something below it changes.
	top := systray.AddMenuItem("Projects", "")
	places := make([]*place, contract.TrayProjectsMax)
	for i := range places {
		at := &place{row: newItem(top, true)}
		at.line = newItem(at.row.MenuItem, false)
		for n := range at.notes {
			at.notes[n] = newItem(at.row.MenuItem, false)
		}
		at.keep, at.again = newItem(at.row.MenuItem, true), newItem(at.row.MenuItem, true)
		at.ask, at.yes = newItem(at.again.MenuItem, false), newItem(at.again.MenuItem, true)
		places[i] = at
	}
	more := newItem(top, false)
	top.Disable()
	var mu sync.Mutex
	show := func() {
		mu.Lock()
		defer mu.Unlock()
		rows := p.Rows()
		any := slices.ContainsFunc(rows, func(r Row) bool { return r.Title != "" })
		if any && top.Disabled() {
			top.Enable()
		}
		for i, r := range rows {
			at := places[i]
			at.shown = r
			at.line.say(r.Line)
			for n, it := range at.notes {
				if n < len(r.Notes) {
					it.say(r.Notes[n])
				} else {
					it.say("")
				}
			}
			keep, again, yes := "", "", ""
			if r.Keep {
				keep = statustext.KeepHere
			}
			if r.Ask != "" {
				again, yes = statustext.SyncAgain, statustext.SyncIt
			}
			at.keep.say(keep)
			at.ask.say(r.Ask)
			at.yes.say(yes)
			at.again.say(again)
			at.row.say(r.Title)
		}
		more.say(p.More())
		if !any && !top.Disabled() {
			top.Disable()
		}
	}
	click := func(at *place) {
		mu.Lock()
		r := at.shown
		mu.Unlock()
		cctx, done := context.WithTimeout(ctx, 30*time.Second)
		defer done()
		p.Click(cctx, r)
		show()
	}
	for _, at := range places {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-at.keep.ClickedCh:
					click(at)
				case <-at.yes.ClickedCh:
					click(at)
				}
			}
		}()
	}
	look := func() {
		p.Look(ctx)
		show()
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-systray.TrayOpenedCh:
				p.Opened()
				show()
			case <-time.After(projectsOrder): // Windows does not say when a menu opens, and no status may come for hours
				go look()
			}
		}
	}()
	return func(m Menu) {
		if m.CanAct {
			go look() // the status does not wait for it
		}
	}
}
