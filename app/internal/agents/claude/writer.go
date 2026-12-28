package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// One local writer per session (CR-5, agents.md §4.4): Claude lists its running processes in
// <cfg>/sessions/<pid>.json; a session is open locally while such a file names it with a live pid.

var liveFileRe = regexp.MustCompile(`^[0-9]+\.json$`)

// liveFileMax bounds what is read of one registry file.
const liveFileMax = 1 << 20

// registrySlack allows for file systems that round modification times down: a machine ignores a
// registry file modified more than this before its adapter was built (D-141).
const registrySlack = 2 * time.Second

// writtenBy is the latest moment at which the process that wrote something at t can have started. Windows gives a pid out again soon,
// so only a time that a file system rounded down gets registrySlack; else the clocks differ by some milliseconds at most.
func writtenBy(t time.Time) time.Time {
	if t.Nanosecond() == 0 {
		return t.Add(registrySlack)
	}
	return t.Add(50 * time.Millisecond)
}

// LiveSession is a registry entry of a running Claude process.
type LiveSession struct {
	PID       int
	SessionID string
	Cwd       string
	// Entrypoint is the process's CLAUDE_CODE_ENTRYPOINT: cli for a terminal, sdk-* for a process
	// an SDK started (Lunafold's own ACP agent among them).
	Entrypoint string
	Version    string // Claude Code's; "" when the entry does not say
}

// LiveSessions lists the registry entries whose process is alive. On a machine a file from before
// this adapter was built does not count (state.md §13.3, D-141): the config dir survives a restart,
// and the pid a killed Claude left there can be alive again as another process. Every agent of this
// start writes its file after the adapter exists. A laptop's terminals outlive the daemon, so there
// every file counts.
func (a *Adapter) LiveSessions() []LiveSession {
	dir := filepath.Join(a.opts.ConfigDir, "sessions")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []LiveSession
	for _, e := range ents {
		if !e.Type().IsRegular() || !liveFileRe.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || info.Size() > liveFileMax {
			continue
		}
		if a.opts.Role == contract.DeviceMachine && info.ModTime().Before(a.built.Add(-registrySlack)) {
			continue
		}
		data, err := ownfile.Read(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var rec struct {
			PID        int64  `json:"pid"`
			SessionID  string `json:"sessionId"`
			Cwd        string `json:"cwd"`
			Entrypoint string `json:"entrypoint"`
			Version    string `json:"version"`
		}
		if json.Unmarshal(data, &rec) != nil {
			continue
		}
		pid := int(rec.PID)
		if pid == 0 {
			pid, _ = strconv.Atoi(strings.TrimSuffix(e.Name(), ".json"))
		}
		if rec.SessionID != "" && pid > 0 && proc.AliveSince(pid, writtenBy(info.ModTime())) {
			out = append(out, LiveSession{PID: pid, SessionID: rec.SessionID, Cwd: rec.Cwd, Entrypoint: rec.Entrypoint, Version: rec.Version})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out
}

// SessionOpen reports whether a live local Claude process has the session open, and their pids.
func (a *Adapter) SessionOpen(sessionID string) (bool, []int) {
	var pids []int
	for _, l := range a.LiveSessions() {
		if l.SessionID == sessionID {
			pids = append(pids, l.PID)
		}
	}
	return len(pids) > 0, pids
}

// terminalPID is the highest live pid outside Claude Code's SDK processes that has the session
// open: an unwrapped terminal unless a wrapper claims it (agents.md §3.1, modes.md §6 CR-5).
func (a *Adapter) terminalPID(sessionID string) (int64, bool) {
	var pid int64
	for _, l := range a.LiveSessions() {
		if l.SessionID == sessionID && !strings.HasPrefix(l.Entrypoint, "sdk-") {
			pid = int64(l.PID)
		}
	}
	return pid, pid > 0
}

// Terminals are the pids of the processes that have a session in one of spaces open in a terminal here (push.md §4).
func (a *Adapter) Terminals(spaces []contract.LocalSpace) []int64 {
	profile := agentstate.ProfileOf(spaces)
	var pids []int64
	for _, l := range a.LiveSessions() {
		if _, _, in := agentstate.SpaceOf(profile, l.Cwd); in && !strings.HasPrefix(l.Entrypoint, "sdk-") {
			pids = append(pids, int64(l.PID))
		}
	}
	return pids
}

// terminalStatus is what the registry says the process pid does, in the words of `claude agents --json`: busy, waiting
// (for its user) or idle; "" when it says nothing.
func (a *Adapter) terminalStatus(pid int64) string {
	status, _, _ := a.registered(pid)
	return status
}

// inWindow reports whether the process pid runs in a window that a person can close and open again: the registry lists it,
// and no program of an SDK started it (agents.md §4.4).
func (a *Adapter) inWindow(pid int64) bool {
	_, entrypoint, listed := a.registered(pid)
	return listed && !strings.HasPrefix(entrypoint, "sdk-")
}

// registered reads the registry's entry of the process pid; false: it has none.
func (a *Adapter) registered(pid int64) (status, entrypoint string, ok bool) {
	data, err := ownfile.Read(filepath.Join(a.opts.ConfigDir, "sessions", strconv.FormatInt(pid, 10)+".json"))
	if err != nil {
		return "", "", false
	}
	var rec struct {
		Status     string `json:"status"`
		Entrypoint string `json:"entrypoint"`
	}
	_ = json.Unmarshal(data, &rec)
	return rec.Status, rec.Entrypoint, true
}

// WrapperControl reaches wrapped TUIs (`lunafold claude`, A5).
type WrapperControl interface {
	// StopWrapped sends WrapperEvent stop {sessionId, reason} to the wrapped TUIs that have the
	// session open and returns how many it reached.
	StopWrapped(ctx context.Context, sessionID, reason string) (int, error)
}

// EnsureSingleWriter runs before a session is adopted or materialized here: wrapped TUIs that
// have it open get stop {sessionId, reason} (kind_switch, lease_lost or stale) and are waited for
// up to AgentExitWaitMs. When a process still has it open (an unwrapped TUI) it returns
// open_in_terminal with details {sessionId, pids, pausedReason: "open_in_stale_terminal"}: the
// caller releases with the granted continuation and the session stays paused until the pid exits.
func (a *Adapter) EnsureSingleWriter(ctx context.Context, sessionID, reason string, wrappers WrapperControl) error {
	open, pids := a.SessionOpen(sessionID)
	if !open {
		return nil
	}
	if wrappers != nil {
		if n, err := wrappers.StopWrapped(ctx, sessionID, reason); err == nil && n > 0 {
			deadline := time.Now().Add(contract.AgentExitWaitMs * time.Millisecond)
			for open && time.Now().Before(deadline) {
				select {
				case <-ctx.Done():
					return ctxErr(ctx)
				case <-time.After(50 * time.Millisecond):
				}
				open, pids = a.SessionOpen(sessionID)
			}
		}
	}
	if !open {
		return nil
	}
	return contract.Errorf(contract.CodeOpenInTerminal, "session %s is open in a terminal on this device (pid %v)",
		sessionID, pids).WithDetails(map[string]any{"sessionId": sessionID, "pids": pids,
		"pausedReason": string(contract.PausedOpenInStaleTerminal)})
}
