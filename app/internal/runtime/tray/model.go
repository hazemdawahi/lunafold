// Package tray is the menu bar item (README §6.3 SHOULD): connection and sync state from the daemon's
// status stream, with pause/resume over the control socket. The systray binding is behind the
// lunafold_tray build tag (systray.go); the rest is plain Go.
package tray

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// Daemon is the control-socket client the tray uses (*control.Client).
type Daemon interface {
	Status(ctx context.Context) (contract.DaemonStatus, error)
	Stream(ctx context.Context, path string, fn func(event string, data []byte) error) error
	SyncControl(ctx context.Context, action string, spaceID *string) error
	Projects(ctx context.Context) ([]contract.LocalProject, error)
	KeepProject(ctx context.Context, r contract.LocalProjectRequest) (contract.KeepAnswer, error)
	SyncAgain(ctx context.Context, r contract.LocalProjectRequest) error
	AskHere(ctx context.Context, a contract.HereAsk) (text string, err error)
}

var _ Daemon = (*control.Client)(nil)

// MaxNotes is how many note lines the menu has.
const MaxNotes = 3

// Menu is what the tray shows.
type Menu struct {
	Title  string   // menu bar text
	Yes    string   // the line above all others, "" when nothing waits for the person: a click opens the page of the yes
	Status string   // not clickable
	CanAct bool     // the daemon answers: the pause item is enabled
	Paused bool     // every folder is paused: the item reads "Resume syncing"
	Notes  []string // why something waits or is only here, at most MaxNotes
}

// PauseItem is the text of the item that pauses or resumes.
func (m Menu) PauseItem() string {
	if m.Paused {
		return "Resume syncing"
	}
	return fmt.Sprintf("Pause syncing for %d hours", contract.SyncPauseMs/3600000)
}

// MenuFor builds the menu for a status; with st nil, err says why there is none.
func MenuFor(st *contract.DaemonStatus, err error) Menu {
	home, _ := os.UserHomeDir()
	return menuFor(st, err, statustext.Words{Now: time.Now(), Home: home})
}

func menuFor(st *contract.DaemonStatus, err error, w statustext.Words) Menu {
	if st == nil {
		m := Menu{Title: "Lunafold", Status: "Daemon not running"}
		if err != nil && !errors.Is(err, control.ErrDaemonDown) {
			m.Status = "Daemon not answering"
		}
		return m
	}
	m := Menu{Title: "Lunafold", Yes: statustext.Waits(st.Yes), Status: "Connected", CanAct: true}
	switch {
	case st.Router.Stopped:
		m.Title, m.Status = "Lunafold (offline)", "Not connected any more"
		if e := st.Router.LastError; e != nil && e.Code == contract.ErrorCode(contract.WarnDuplicateInstance) {
			m.Notes = append(m.Notes, "This computer is a copy of another one. To add it: "+contract.SetupCommand(""))
		}
	case !st.Router.Connected:
		m.Title, m.Status = "Lunafold (offline)", cmp.Or(strings.TrimSuffix(w.RestsLine(st.Router.LastError), "."), "Offline")
		if statustext.HubGone(st.Router.LastError) {
			m.Notes = append(m.Notes, "Your hub does not answer at its address any more. What to do: lunafold status")
		}
	}
	if n := len(st.Leases); n > 0 {
		m.Status += fmt.Sprintf(" · %d running here", n)
	}
	paths, syncing, nPaused := map[string]string{}, false, 0
	var paused, files, full []string
	for _, sp := range st.Spaces {
		f := w.Folder(sp.Path)
		paths[sp.SpaceID] = sp.Path
		switch sp.State {
		case contract.SyncPausedRootMissing:
			m.Notes = append(m.Notes, w.NoFolder(sp))
		case contract.SyncPaused:
			if !statustext.Paused(sp) {
				m.Notes = append(m.Notes, "The folder "+f+" is too big for this disk.")
				break
			}
			nPaused++
			what := "Paused"
			if len(st.Spaces) > 1 {
				what = f + " is paused"
			}
			paused = append(paused, w.Pause(what, sp))
		case contract.SyncSyncing:
			syncing = true
		case contract.SyncError:
			if why := statustext.Stopped(sp, st.Warnings, statustext.Safe); why != "" && st.Router.Connected {
				note := "Syncing stopped: " + why + "."
				if _, rests := w.Rests(sp.LastError); rests {
					note += " " + w.Again(sp.LastError)
				}
				m.Notes = append(m.Notes, note)
			}
		}
		for _, p := range sp.Problems {
			files = append(files, w.Problem(statustext.Safe(p.Path), p))
		}
		if wait := sp.Waiting; wait != nil {
			note := "Your hub is full."
			if day := statustext.DayError(wait); day != nil {
				note = "Today's free limit is used up. " + w.Again(day)
			}
			if !slices.Contains(full, note) {
				full = append(full, note)
			}
		}
	}
	m.Paused = nPaused > 0 && nPaused == len(st.Spaces)
	for _, g := range st.Guards {
		if g.Reason != contract.LocalGuardRootMissing {
			m.Notes = append(m.Notes, w.Folder(paths[g.SpaceID])+": "+statustext.GuardLine(g))
		}
	}
	for _, warn := range st.Warnings {
		if statustext.Asked(st.Yes, warn) {
			continue // the line at the top has it
		}
		if line, held := statustext.Warning(warn, statustext.Safe); held && !statustext.Secret(warn) {
			files = append(files, line)
		}
	}
	m.Notes = slices.Concat(m.Notes, paused, full, files)
	if len(m.Notes) > MaxNotes {
		m.Notes = m.Notes[:MaxNotes]
	}
	if m.Title == "Lunafold" {
		if m.Paused {
			m.Title = "Lunafold (paused)"
		} else if syncing {
			m.Title = "Lunafold (syncing)"
		}
	}
	return m
}

// Follow shows the daemon's status until ctx ends: a snapshot, then every pushed status; while
// the daemon is down it tries again every retry.
func Follow(ctx context.Context, d Daemon, show func(Menu), retry time.Duration) {
	for ctx.Err() == nil {
		st, err := d.Status(ctx)
		if err != nil {
			show(MenuFor(nil, err))
		} else {
			show(MenuFor(&st, nil))
			_ = d.Stream(ctx, "/v1/events", func(event string, data []byte) error {
				var s contract.DaemonStatus
				if event == "status" && json.Unmarshal(data, &s) == nil {
					show(MenuFor(&s, nil))
				}
				return nil
			})
		}
		t := time.NewTimer(retry)
		select {
		case <-ctx.Done():
			t.Stop()
		case <-t.C:
		}
	}
}

// Act runs a menu action: pause and resume act on every space.
func Act(ctx context.Context, d Daemon, action string) error {
	if action != "pause" && action != "resume" {
		return fmt.Errorf("tray: unknown action %q", action)
	}
	return d.SyncControl(ctx, action, nil)
}
