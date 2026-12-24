package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var modeNames = map[string]string{"default": "Default", "acceptEdits": "Accept Edits", "plan": "Plan Mode", "auto": "Auto", "bypassPermissions": "Bypass permissions"}

func modes(current string, offered []string) map[string]any {
	list := make([]map[string]any, 0, len(offered))
	for _, id := range offered {
		list = append(list, map[string]any{"id": id, "name": modeNames[id]})
	}
	return map[string]any{"currentModeId": current, "availableModes": list}
}

type sessionParams struct {
	SessionID string  `json:"sessionId"`
	Cwd       *string `json:"cwd"`
	ModeID    string  `json:"modeId"`
	Meta      struct {
		ClaudeCode struct {
			Options *struct {
				Bypass   bool `json:"allowDangerouslySkipPermissions"`
				Settings struct {
					DisableAutoMode string `json:"disableAutoMode"`
				} `json:"settings"`
			} `json:"options"`
		} `json:"claudeCode"`
	} `json:"_meta"`
}

// offered are the modes of a session opened with p, for the life of this process (agents.md §2.4): Auto mode and Bypass
// permissions only when `_meta` opens them.
func (p sessionParams) offered() []string {
	list := []string{"default", "acceptEdits", "plan"}
	o := p.Meta.ClaudeCode.Options
	if o != nil && o.Settings.DisableAutoMode != "disable" {
		list = append(list, "auto")
	}
	if o != nil && o.Bypass {
		list = append(list, "bypassPermissions")
	}
	return list
}

func (a *agent) call(m rpcMessage) (any, *rpcError) {
	if a.other != nil {
		return a.other.call(m)
	}
	var p sessionParams
	if len(m.Params) > 0 {
		if err := errors.Join(json.Unmarshal(m.Params, &p), a.takeOptions(m.Params)); err != nil {
			return nil, errorf(codeInvalidParams, "%v", err)
		}
	}
	switch m.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": contract.AcpProtocolVersion,
			"agentCapabilities": map[string]any{
				"loadSession":         true,
				"sessionCapabilities": map[string]any{"resume": map[string]any{}, "list": map[string]any{}, "close": map[string]any{}},
				"promptCapabilities":  map[string]any{"image": true, "embeddedContext": true},
			},
			"agentInfo": map[string]any{"name": "fake-acp-agent", "version": version},
		}, nil
	case "session/new":
		if p.Cwd == nil || !filepath.IsAbs(*p.Cwd) {
			return nil, errorf(codeInvalidParams, "cwd must be an absolute path")
		}
		id := uuidV4()
		a.mu.Lock()
		a.sessions[id] = &session{id: id, cwd: *p.Cwd, mode: "default", modes: p.offered(), live: true,
			tr: openTranscript(a.transcriptPath(id, *p.Cwd), id, *p.Cwd)}
		a.mu.Unlock()
		a.afterReply = func() { a.sendCommands(id) }
		return map[string]any{"sessionId": id, "modes": modes("default", p.offered())}, nil
	case "session/resume", "session/load":
		return a.resume(m.Method, p)
	case "session/list":
		cwd := ""
		if p.Cwd != nil {
			cwd = *p.Cwd
		}
		return map[string]any{"sessions": a.listSessions(cwd)}, nil
	case "session/set_mode":
		a.mu.Lock()
		defer a.mu.Unlock()
		s := a.sessions[p.SessionID]
		if s == nil || !s.live {
			return nil, errorf(codeNotFound, "Resource not found: %s", p.SessionID)
		}
		if !slices.Contains(s.modes, p.ModeID) {
			return nil, errorf(codeInvalidParams, "Mode %s is not available in this session", p.ModeID)
		}
		s.mode = p.ModeID
		return map[string]any{}, nil
	case "session/close":
		a.mu.Lock()
		defer a.mu.Unlock()
		s := a.sessions[p.SessionID]
		if s == nil {
			return nil, errorf(codeNotFound, "Resource not found: %s", p.SessionID)
		}
		if s.cancel != nil {
			s.cancel()
		}
		s.live = false
		return map[string]any{}, nil
	}
	return nil, errorf(codeMethodNotFound, "Method not found: %s", m.Method)
}

// sendCommands sends the slash commands of a session a moment after the answer that opened it, as claude-agent-acp 0.118.1
// does after every session/new, resume and load (dist/v1/acp-agent.js, afterSetupResponse). There is no switch for it: an
// agent speaks before its first reply, and whoever takes that for "nothing to do" loses a cut reply (handoff.md §11).
func (a *agent) sendCommands(sid string) {
	time.AfterFunc(30*time.Millisecond, func() {
		a.mu.Lock()
		s := a.sessions[sid]
		live := s != nil && s.live
		a.mu.Unlock()
		if !live {
			return
		}
		a.notify(sid, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []map[string]any{
			{"name": "compact", "description": "Free up context by summarizing the conversation so far", "input": nil}}})
	})
}

// resume opens an existing transcript; session/load replays it first. With
// CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1 an interrupted last turn continues without a prompt.
func (a *agent) resume(method string, p sessionParams) (any, *rpcError) {
	if p.Cwd == nil || !filepath.IsAbs(*p.Cwd) {
		return nil, errorf(codeInvalidParams, "cwd must be an absolute path")
	}
	if !sessionIDRe.MatchString(p.SessionID) {
		return nil, errorf(codeNotFound, "Resource not found: %s", p.SessionID)
	}
	path := a.transcriptPath(p.SessionID, *p.Cwd)
	if !exists(path) {
		return nil, errorf(codeNotFound, "Resource not found: %s", p.SessionID)
	}
	a.mu.Lock()
	s := a.sessions[p.SessionID]
	if s != nil && s.cancel != nil {
		a.mu.Unlock()
		return nil, errorf(codeInternalError, "session %s has a running turn", p.SessionID)
	}
	if s == nil {
		s = &session{id: p.SessionID, mode: "default"}
		if mode := lastMode(path); slices.Contains(p.offered(), mode) {
			s.mode = mode // as the adapter: a new process goes on in the last prompt's mode, where the session offers it
		}
		a.sessions[p.SessionID] = s
	}
	s.cwd, s.live, s.modes = *p.Cwd, true, p.offered()
	s.tr = openTranscript(path, p.SessionID, *p.Cwd)
	a.mu.Unlock()
	if method == "session/load" {
		if err := a.replay(p.SessionID, path); err != nil {
			return nil, errorf(codeInternalError, "replay: %v", err)
		}
	}
	a.afterReply = func() { a.sendCommands(s.id) }
	if method == "session/resume" && a.getenv("CLAUDE_CODE_RESUME_INTERRUPTED_TURN") == "1" &&
		a.getenv("FAKE_ACP_NO_AUTO_CONTINUE") != "1" {
		if ended, err := turnEnded(path); err == nil && !ended {
			a.afterReply = func() {
				a.startContinuation(s)
				a.sendCommands(s.id)
			}
		}
	}
	return map[string]any{"modes": modes(s.mode, p.offered())}, nil
}

// replay sends the transcript as session/update notifications with the live ids (agents.md §3.3).
func (a *agent) replay(sid, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	res, err := claude.TailTranscript(f, st.Size(), contract.TailCheckpoint{})
	if err != nil {
		return err
	}
	for _, ev := range res.Events {
		var d struct {
			Update map[string]any `json:"update"`
		}
		if ev.Type == contract.EventACPUpdate && json.Unmarshal(ev.Data, &d) == nil && d.Update != nil {
			a.notify(sid, d.Update)
		}
	}
	return nil
}

func (a *agent) cancelTurn(sid string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sessions[sid]; s != nil && s.cancel != nil {
		s.cancel()
	}
}

// prompt starts a turn; the response is sent when the turn ends.
func (a *agent) prompt(m rpcMessage) *rpcError {
	if a.other != nil {
		return a.other.prompt(m)
	}
	var p struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		return errorf(codeInvalidParams, "%v", err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[p.SessionID]
	if s == nil || !s.live {
		return errorf(codeNotFound, "Resource not found: %s", p.SessionID)
	}
	if s.cancel != nil {
		return errorf(codeInternalError, "a turn is already running")
	}
	var texts []string
	for _, b := range p.Prompt {
		if b.Type == "text" {
			texts = append(texts, b.Text)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	a.turns.Add(1)
	go a.turn(ctx, cancel, m.ID, s, texts, true)
	return nil
}

// startContinuation runs a continuation turn without a prompt (no response is sent).
func (a *agent) startContinuation(s *session) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	a.turns.Add(1)
	go a.turn(ctx, cancel, nil, s, nil, false)
}
