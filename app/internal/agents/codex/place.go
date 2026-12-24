package codex

import (
	"bytes"
	"path/filepath"
	"strconv"
	"time"
)

// placeName is the file that a device which never had the session gives it, below sessions/. The time is the one in the id,
// in UTC, so that Codex finds the day's folder by the name; an id of another version than 7 holds none.
func placeName(sid string) string {
	at := time.UnixMilli(0).UTC()
	if ms, err := strconv.ParseInt(sid[:8]+sid[9:13], 16, 64); err == nil && sid[14] == '7' {
		if t := time.UnixMilli(ms).UTC(); t.Year() <= 9999 {
			at = t
		}
	}
	return filepath.Join(at.Format("2006"), at.Format("01"), at.Format("02"), "rollout-"+at.Format("2006-01-02T15-04-05")+"-"+sid+".jsonl")
}

// SessionDevicePath places transcript.jsonl, the only file of a session: where it is on this device, else under the name made
// from the id (agents.md §8.5). Codex finds it by the id, so cwdAbs has no say. A session that was edited here has no place:
// its files lean on each other, and one that is written over takes the turns of the others with it. Nor has one that Codex
// has compressed: it reads the plain file first, so one beside it would hide the lines that only the compressed one has.
func (a *Adapter) SessionDevicePath(sessionID, _, rest string) (string, bool) {
	if rest != "transcript.jsonl" || !rolloutID.MatchString(sessionID) {
		return "", false
	}
	a.files.mu.Lock()
	defer a.files.mu.Unlock()
	err := a.lookThrough()
	at, here := a.files.last[sessionID]
	switch {
	case at.more || at.zst:
		return "", false
	case here:
		return at.path, true
	case err != nil: // it may be in the folder that cannot be read, and a second file of it would hide the first one's turns
		return "", false
	}
	return filepath.Join(a.DeviceRoots()[0], placeName(sessionID)), true
}

// TranscriptCwd is the cwd in the first line of a session file.
func (a *Adapter) TranscriptCwd(transcript []byte) string {
	line, _, _ := bytes.Cut(transcript, []byte("\n"))
	if m := rolloutMetaOf(line); m != nil {
		return m.Cwd
	}
	return ""
}

// DeviceRoots is the folder below which every path of StateMap and SessionDevicePath lies.
func (a *Adapter) DeviceRoots() []string { return []string{filepath.Join(a.o.CodexHome, "sessions")} }
