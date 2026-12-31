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
	"sync"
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

// MaxNotes is how many note lines the menu has. One more says how many there are beside them.
const MaxNotes = 3

// Others is what the servers and the hub have to say, which the daemon's status does not have (files-api.md §12); nil: nobody asks. Whoever
// calls Run sets it before.
var Others func(ctx context.Context) []string

// Menu is what the tray shows.
type Menu struct {
	Title  string   // menu bar text
	Yes    string   // the line above all others, "" when nothing waits for the person: a click opens the page of the yes
	Status string   // not clickable
	CanAct bool     // the daemon answers: the pause item is enabled
	Paused bool     // every folder is paused: the item reads "Resume syncing"
	Notes  []string // why something waits or is only here, at most MaxNotes and the line of how many more there are
}

// PauseItem is the text of the item that pauses or resumes.
func (m Menu) PauseItem() string {
	if m.Paused {
		return "Resume syncing"
	}
	return fmt.Sprintf("Pause syncing for %d hours", contract.SyncPauseMs/3600000)
}

// MenuFor builds the menu for a status; with st nil, err says why there is none.
func MenuFor(st *contract.DaemonStatus, err error, others ...string) Menu {
	home, _ := os.UserHomeDir()
	return menuFor(st, err, statustext.Words{Now: time.Now(), Home: home}, others...)
}

func menuFor(st *contract.DaemonStatus, err error, w statustext.Words, others ...string) Menu {
	if st == nil {
		m := Menu{Title: "Lunafold", Status: "Lunafold is not running", Notes: []string{"To start it, type: lunafold daemon start"}}
		if err != nil && !errors.Is(err, control.ErrDaemonDown) {
			m.Status, m.Notes = "Lunafold does not answer", []string{"It tries again. To see why, type: lunafold doctor"}
		}
		return m
	}
	w = w.Under(*st)
	m := Menu{Title: "Lunafold", Yes: statustext.Waits(st.Yes), Status: "Connected", CanAct: true}
	switch {
	case st.Router.Stopped:
		m.Title, m.Status = "Lunafold (offline)", "Not connected any more"
		if line := statustext.Ended(*st, "another computer"); line != "" {
			m.Notes = append(m.Notes, line)
		}
	case !st.Router.Connected:
		m.Title, m.Status = "Lunafold (offline)", cmp.Or(strings.TrimSuffix(w.RestsLine(st.Router.LastError), "."), "Not connected")
		if statustext.HubGone(st.Router.LastError) {
			m.Notes = append(m.Notes, "Your hub does not answer at its address any more. What to do: lunafold status")
		}
	}
	if n := len(st.Leases); n > 0 {
		m.Status += fmt.Sprintf(" · %d running here", n)
	}
	paths, syncing, nPaused := map[string]string{}, false, 0
	m.Notes = append(m.Notes, st.Unsigned...)
	var paused, files, full, keys, news []string
	var more int64 // refused files that the daemon only counts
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
			if why := statustext.Stopped(sp, st.Warnings, statustext.Safe); why != "" && st.Router.Connected && w.NoWay == "" {
				note := "Syncing stopped: " + why + "."
				if _, rests := w.Rests(sp.LastError); rests {
					note += " " + w.Again(sp.LastError)
				}
				m.Notes = append(m.Notes, note)
			}
		}
		if sp.ProblemCount != nil {
			more += max(*sp.ProblemCount-int64(len(sp.Problems)), 0)
		}
		if line := statustext.CopiesShort(sp.Copies, statustext.Safe); line != "" {
			news = append(news, line)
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
		if statustext.Secret(warn) {
			p, _ := warn.Details["path"].(string)
			if name := statustext.Safe(p); !slices.Contains(keys, name) {
				keys = append(keys, name)
			}
			continue
		}
		if line, held := statustext.Warning(warn, statustext.Safe); held {
			files = append(files, line)
		} else if line != "" {
			news = append(news, line)
		}
	}
	m.Notes = slices.Concat(m.Notes, paused, full, others, files, statustext.Keys(keys), news)
	if left := max(len(m.Notes)-MaxNotes, 0) + int(more); left > 0 {
		m.Notes = append(slices.Clip(m.Notes[:min(len(m.Notes), MaxNotes)]), statustext.MoreNotes(left))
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
	f := &follower{show: show}
	if Others != nil {
		go f.askOthers(ctx, contract.TrayLookIntervalMs*time.Millisecond, retry)
	}
	for ctx.Err() == nil {
		st, err := d.Status(ctx)
		if err != nil {
			f.status(nil, err)
		} else {
			f.status(&st, nil)
			_ = d.Stream(ctx, "/v1/events", func(event string, data []byte) error {
				var s contract.DaemonStatus
				if event == "status" && json.Unmarshal(data, &s) == nil {
					f.status(&s, nil)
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

// follower keeps the newest status and what the others said, and shows both together.
type follower struct {
	show func(Menu)

	mu     sync.Mutex
	st     *contract.DaemonStatus
	others []string
}

func (f *follower) status(st *contract.DaemonStatus, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.st = st; st == nil || !st.Router.Connected {
		f.others = nil // nobody knows it now
	}
	f.show(MenuFor(st, err, f.others...))
}

// askOthers asks the others every so often while the computer is connected, and looks each soon whether it is.
func (f *follower) askOthers(ctx context.Context, every, soon time.Duration) {
	var asked time.Time
	for {
		f.mu.Lock()
		on := f.st != nil && f.st.Router.Connected
		f.mu.Unlock()
		switch {
		case !on:
			asked = time.Time{}
		case asked.IsZero() || time.Since(asked) >= every:
			said := Others(ctx)
			asked = time.Now()
			f.mu.Lock()
			if f.st != nil && f.st.Router.Connected && !slices.Equal(said, f.others) {
				f.others = said
				f.show(MenuFor(f.st, nil, said...))
			}
			f.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(soon):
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
