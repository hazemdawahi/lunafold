// Package tray is the menu bar item (README §6.3 SHOULD): connection, mode and sync state from the
// daemon's status stream, with mode and pause/resume actions over the control socket. The systray
// binding is behind the lunafold_tray build tag (systray.go); the rest is plain Go.
package tray

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// Daemon is the control-socket client the tray uses (*control.Client).
type Daemon interface {
	Status(ctx context.Context) (contract.DaemonStatus, error)
	Stream(ctx context.Context, path string, fn func(event string, data []byte) error) error
	SetMode(ctx context.Context, mode contract.Mode) (contract.ModeResponse, error)
	SyncControl(ctx context.Context, action string, spaceID *string) error
}

var _ Daemon = (*control.Client)(nil)

// MaxNotes is how many note lines the menu has.
const MaxNotes = 3

// Menu is what the tray shows.
type Menu struct {
	Title  string        // menu bar text
	Status string        // first line, not clickable
	Mode   contract.Mode // the checked mode; "" when unknown
	CanAct bool          // the daemon answers: mode and pause items are enabled
	Paused bool          // every space is paused: the item reads "Resume syncing"
	Notes  []string      // guards and space problems, at most MaxNotes
}

// MenuFor builds the menu for a status; with st nil, err says why there is none.
func MenuFor(st *contract.DaemonStatus, err error) Menu {
	if st == nil {
		m := Menu{Title: "Lunafold", Status: "Daemon not running"}
		if err != nil && !errors.Is(err, control.ErrDaemonDown) {
			m.Status = "Daemon not answering"
		}
		return m
	}
	m := Menu{Title: "Lunafold", Status: "Connected", CanAct: true}
	if st.Mode != nil {
		m.Mode = *st.Mode
	}
	if !st.Router.Connected {
		m.Title, m.Status = "Lunafold (offline)", "Offline"
		if st.Router.LastError != nil && st.Router.LastError.Message != "" {
			m.Status += ": " + st.Router.LastError.Message
		}
	}
	if m.Mode != "" {
		m.Status += " · " + string(m.Mode) + " mode"
	}
	if n := len(st.Leases); n > 0 {
		m.Status += fmt.Sprintf(" · %d running here", n)
	}
	paths := map[string]string{}
	paused := 0
	for _, sp := range st.Spaces {
		paths[sp.SpaceID] = sp.Path
		switch sp.State {
		case contract.SyncPaused:
			paused++
		case contract.SyncSyncing:
			if m.Title == "Lunafold" {
				m.Title = "Lunafold (syncing)"
			}
		case contract.SyncError:
			m.Notes = append(m.Notes, "Sync error in "+sp.Path)
		}
	}
	m.Paused = len(st.Spaces) > 0 && paused == len(st.Spaces)
	for _, g := range st.Guards {
		switch g.Reason {
		case "root_missing":
			m.Notes = append(m.Notes, "Folder missing: "+paths[g.SpaceID])
		default:
			m.Notes = append(m.Notes, fmt.Sprintf("Confirm %d deletions in %s (web page)", g.DeleteCount, paths[g.SpaceID]))
		}
	}
	if len(m.Notes) > MaxNotes {
		m.Notes = m.Notes[:MaxNotes]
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

// Act runs a menu action: auto, laptop or cloud sets the mode; pause and resume act on every
// space.
func Act(ctx context.Context, d Daemon, action string) error {
	switch action {
	case string(contract.ModeAuto), string(contract.ModeLaptop), string(contract.ModeCloud):
		_, err := d.SetMode(ctx, contract.Mode(action))
		return err
	case "pause", "resume":
		return d.SyncControl(ctx, action, nil)
	}
	return fmt.Errorf("tray: unknown action %q", action)
}
