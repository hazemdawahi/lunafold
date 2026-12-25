package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// cleanupKey is the setting after how many days Claude Code deletes old conversations.
const cleanupKey = "cleanupPeriodDays"

// keepDays is as good as never, and a number that Claude Code takes.
const keepDays = contract.KeepSessionsDays

var (
	_ contract.SessionKeeper  = (*Adapter)(nil)
	_ contract.SessionSweeper = (*Adapter)(nil)
)

// defaultKeepDays is what Claude Code takes without the setting, or with a number that it refuses (below 1).
const defaultKeepDays = 30

// KeepsFor implements contract.SessionSweeper: cleanupPeriodDays of an administrator's settings, else of the user's.
func (a *Adapter) KeepsFor(ctx context.Context) (time.Duration, error) {
	if err := ctxErr(ctx); err != nil {
		return 0, err
	}
	days := float64(defaultKeepDays)
	paths := []string{a.hooks.settingsPath}
	if p := a.hooks.managedPath; p != "" {
		more, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "managed-settings.d", "*.json"))
		paths = append(append(paths, p), more...)
	}
	for _, p := range paths { // the last one that names it counts
		data, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, contract.Errorf(contract.CodeInternal, "read %s: %v", p, err)
		}
		root, err := parseJSON(data)
		if err != nil {
			continue // Claude Code takes nothing from it either
		}
		if v := root.get(cleanupKey); v != nil && v.kind == 'n' {
			if n, err := v.num.Float64(); err == nil && n >= 1 {
				days = min(n, keepDays)
			}
		}
	}
	return time.Duration(days * float64(24*time.Hour)), nil
}

// keepMark is <LunafoldDir>/state/keep-sessions.json: what KeepSessions did here.
type keepMark struct {
	// Before is the value that stood there, absent when there was none.
	Before json.RawMessage `json:"before,omitempty"`
	// Wrote: keepDays in the file is ours, to be taken back. Without it the file had enough already.
	Wrote bool `json:"wrote"`
	// Done: the file has it. A mark without it is from a run that was cut before or right after the write.
	Done bool `json:"done"`
}

func (a *Adapter) keepMarkPath() string {
	return filepath.Join(a.opts.LunafoldDir, "state", "keep-sessions.json")
}

// KeepSessions implements contract.SessionKeeper: cleanupPeriodDays goes up to keepDays in the user's settings, once
// (agents.md §4.7). Whoever sets another number later keeps it.
func (a *Adapter) KeepSessions(ctx context.Context) error {
	if err := ctxErr(ctx); err != nil || a.opts.Role != contract.DeviceLaptop {
		return err
	}
	h := a.hooks
	h.mu.Lock()
	defer h.mu.Unlock()
	mark, err := a.readKeepMark()
	if err != nil || mark != nil && mark.Done {
		return err
	}
	if named, err := managedNames(h.managedPath, cleanupKey); err != nil || named {
		return err
	}
	root, orig, mode, err := h.load()
	if err != nil {
		return err
	}
	cur := root.get(cleanupKey)
	if enoughDays(cur) {
		if mark == nil || !isKeepDays(cur) { // else the write of the run that was cut
			mark = &keepMark{}
		}
		mark.Done = true
		return a.writeKeepMark(mark)
	}
	mark = &keepMark{Wrote: true}
	if cur != nil {
		mark.Before = json.RawMessage(cur.encode())
	}
	if err := a.writeKeepMark(mark); err != nil {
		return err
	}
	root.set(cleanupKey, jnum(strconv.Itoa(keepDays)))
	if err := h.write(root, orig, mode); err != nil {
		return err
	}
	mark.Done = true
	return a.writeKeepMark(mark)
}

// ReleaseSessions implements contract.SessionKeeper: the value from before comes back while the file still says keepDays.
func (a *Adapter) ReleaseSessions(ctx context.Context) error {
	if err := ctxErr(ctx); err != nil || a.opts.Role != contract.DeviceLaptop {
		return err
	}
	h := a.hooks
	h.mu.Lock()
	defer h.mu.Unlock()
	mark, err := a.readKeepMark()
	if err != nil || mark == nil {
		return err
	}
	if mark.Wrote {
		root, orig, mode, err := h.load()
		if err != nil {
			return err
		}
		if isKeepDays(root.get(cleanupKey)) {
			if before, err := parseJSON(mark.Before); err == nil {
				root.set(cleanupKey, before)
			} else {
				root.del(cleanupKey)
			}
			if err := h.write(root, orig, mode); err != nil {
				return err
			}
		}
	}
	if err := os.Remove(a.keepMarkPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return contract.Errorf(contract.CodeInternal, "remove %s: %v", a.keepMarkPath(), err)
	}
	return nil
}

// readKeepMark is the mark, nil when there is none. One that cannot be read counts as done and not ours: nothing is
// written again, and nothing is put back.
func (a *Adapter) readKeepMark() (*keepMark, error) {
	data, err := os.ReadFile(a.keepMarkPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "read %s: %v", a.keepMarkPath(), err)
	}
	var m keepMark
	if json.Unmarshal(data, &m) != nil {
		return &keepMark{Done: true}, nil
	}
	return &m, nil
}

func (a *Adapter) writeKeepMark(m *keepMark) error {
	data, err := json.Marshal(m)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(a.keepMarkPath()), 0o700)
	}
	if err == nil {
		err = writeFileAtomic(a.keepMarkPath(), data, 0o600)
	}
	if err != nil {
		return contract.Errorf(contract.CodeInternal, "write %s: %v", a.keepMarkPath(), err)
	}
	return nil
}

// enoughDays: v is a number that keeps conversations as long as keepDays, or longer.
func enoughDays(v *jvalue) bool {
	if v == nil || v.kind != 'n' {
		return false
	}
	days, err := v.num.Float64()
	return err == nil && days >= keepDays
}

func isKeepDays(v *jvalue) bool {
	return v != nil && v.kind == 'n' && v.num.String() == strconv.Itoa(keepDays)
}

// managedNames reports whether an administrator's settings name key: in the managed file, or in a file of the folder
// managed-settings.d beside it. One that cannot be read is an error: nobody knows what it decides.
func managedNames(path, key string) (bool, error) {
	if path == "" {
		return false, nil
	}
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "managed-settings.d", "*.json"))
	for _, p := range append([]string{path}, files...) {
		data, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var root *jvalue
		if err == nil {
			root, err = parseJSON(data)
		}
		if err != nil {
			return false, contract.Errorf(contract.CodeInvalidState, "managed settings %s: %v", p, err)
		}
		if root.get(key) != nil {
			return true, nil
		}
	}
	return false, nil
}
