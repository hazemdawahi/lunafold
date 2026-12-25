package engine

import (
	"strings"
	"time"
)

// AgentIn is an agent that runs in a folder. Told is when it got its first message, in Unix milliseconds (0: none yet):
// what it started before is a part of it, and what it started since can be the project's own program.
type AgentIn struct {
	SessionID string
	PID       int
	Told      int64
}

// AgentsIn are the agents of the sessions in folder or below it, also of one that rests: what it started may still use the
// folder's files. folder is relative to the space's folder, "" for that one.
func (e *Engine) AgentsIn(spaceID, folder string) (in []AgentIn) {
	e.mu.Lock()
	all := make([]*session, 0, len(e.sessions))
	for _, s := range e.sessions {
		all = append(all, s)
	}
	e.mu.Unlock()
	for _, s := range all {
		s.mu.Lock()
		if ap := s.agent; ap != nil && s.spaceID == spaceID && (folder == "" || strings.HasPrefix(s.cwdRel+"/", folder+"/")) {
			in = append(in, AgentIn{SessionID: s.id, PID: ap.proc.Pid(), Told: ap.told.Load()})
		}
		s.mu.Unlock()
	}
	return in
}

// Told has when each agent that runs here got its first message, by its process, and the zero time for one that has none.
func (e *Engine) Told() map[int]time.Time {
	out := map[int]time.Time{}
	e.mu.Lock()
	defer e.mu.Unlock()
	for ap := range e.agents {
		var at time.Time
		if ms := ap.told.Load(); ms != 0 {
			at = time.UnixMilli(ms)
		}
		out[ap.proc.Pid()] = at
	}
	return out
}
