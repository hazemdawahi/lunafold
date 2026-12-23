package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// createRecord is stored before session/new so a repeated session.create never makes a second
// session (handoff.md §12, CR-37).
type createRecord struct {
	RequestID string `json:"requestId"`
	SessionID string `json:"sessionId,omitempty"`
	SpaceID   string `json:"spaceId"`
	Cwd       string `json:"cwd"`
}

func (e *Engine) createPath(requestID string) string {
	return filepath.Join(e.d.StateDir, "creates", filepath.Base(requestID)+".json")
}

func (e *Engine) loadCreate(requestID string) (*createRecord, error) {
	if e.d.StateDir == "" {
		return nil, nil
	}
	data, err := os.ReadFile(e.createPath(requestID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r createRecord
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func (e *Engine) saveCreate(r createRecord) error {
	if e.d.StateDir == "" {
		return nil
	}
	p := e.createPath(r.RequestID)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if f, err := os.Open(tmp); err == nil {
		_ = f.Sync()
		f.Close()
	}
	return os.Rename(tmp, p)
}

// onCreate acks session.create and creates the session in the background (stream.md §5).
func (e *Engine) onCreate(_ context.Context, m *contract.SessionCreateMsg) (any, error) {
	if e.d.Adapter == nil || m.Agent != e.d.Adapter.Kind() {
		go e.createFailed(m, contract.Errorf(contract.CodeNotSupported, "agent %q is not available on this device", m.Agent))
		return nil, nil
	}
	mode, ok := e.allowedMode(m.AgentModeID)
	if !ok {
		go e.createFailed(m, contract.NewError(contract.CodeModeNotAllowed, e.modeRefusal(mode)))
		return nil, nil
	}
	if !insideSpace(m.Cwd) {
		go e.createFailed(m, contract.Errorf(contract.CodeCreateFailed, "the folder %q is not in its space", m.Cwd))
		return nil, nil
	}
	if e.creatingNow(m.RequestID) {
		// A repeat (lost ack, reconnect) while this request is still being created, for example while the
		// machine installs its agent software: the first attempt's register or create_failed answers it.
		return nil, nil
	}
	rec, err := e.loadCreate(m.RequestID)
	if err != nil {
		return nil, contract.NewError(contract.CodeInternal, "state dir: "+err.Error())
	}
	if rec != nil && rec.SessionID != "" {
		go e.reRegister(m, rec)
		return nil, nil
	}
	e.mu.Lock()
	if _, busy := e.sessions[m.RequestID]; busy || e.creating[m.RequestID] {
		e.mu.Unlock()
		return nil, nil
	}
	if rec != nil {
		e.mu.Unlock()
		// Crashed between storing the request and session/new: the agent may have created a
		// session we cannot identify; refuse rather than risk a second one.
		go e.createFailed(m, contract.NewError(contract.CodeCreateFailed, "an earlier attempt of this request was interrupted"))
		return nil, nil
	}
	e.creating[m.RequestID] = true
	e.mu.Unlock()
	go func() {
		defer func() {
			e.mu.Lock()
			delete(e.creating, m.RequestID)
			e.mu.Unlock()
		}()
		e.create(m, mode)
	}()
	return nil, nil
}

// createStart is a session.create between startIn and its session's registration; done is closed at its end. moved:
// a move of the space's folder waits for it and releases its session (ReleaseSpaces).
type createStart struct {
	spaceID string
	done    chan struct{}
	moved   bool
}

// startIn waits out a move of the machine's space folders (SpaceCheck), reads the space's folder for a session.create
// and keeps the create known to ReleaseSpaces until started is called, once its session is registered (D-337); started
// reports whether a move waits to release that session. The folder is read again after the create became known: a
// folder that a move changed in between sends the create back to wait for that move, so it never starts its agent in a
// folder file sync left.
func (e *Engine) startIn(spaceID, requestID string) (root string, started func() (moved bool), err error) {
	for {
		if e.d.SpaceCheck != nil {
			if err := e.d.SpaceCheck(spaceID); err != nil {
				return "", nil, err
			}
		}
		root, ok := e.spaceRoot(spaceID)
		if !ok {
			return "", nil, contract.Errorf(contract.CodeCreateFailed, "space %s is not on this device", spaceID)
		}
		c := &createStart{spaceID: spaceID, done: make(chan struct{})}
		e.mu.Lock()
		if e.starting == nil {
			e.starting = map[string]*createStart{}
		}
		e.starting[requestID] = c
		e.mu.Unlock()
		var once sync.Once
		claimed := false
		started = func() bool {
			once.Do(func() {
				e.mu.Lock()
				claimed = c.moved
				if e.starting[requestID] == c {
					delete(e.starting, requestID)
				}
				e.mu.Unlock()
				close(c.done)
			})
			return claimed
		}
		if again, ok := e.spaceRoot(spaceID); ok && again == root {
			return root, started, nil
		}
		started()
	}
}

// creatingNow reports whether session.create requestID is being created by this process.
func (e *Engine) creatingNow(requestID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.creating[requestID]
}

func (e *Engine) createFailed(m *contract.SessionCreateMsg, err error) {
	ctx := context.WithoutCancel(e.runCtx())
	body := asContractError(err).Body()
	if _, cerr := e.d.Router.Call(ctx, &contract.SessionCreateFailedMsg{RequestID: m.RequestID, Error: body}); cerr != nil {
		e.log.Warn("session.create_failed not sent", "requestId", m.RequestID, "code", string(contract.CodeOf(cerr)))
	}
	e.d.Leases.Released(m.RequestID, m.Lease.Epoch)
}

func (e *Engine) reRegister(m *contract.SessionCreateMsg, rec *createRecord) {
	ctx := context.WithoutCancel(e.runCtx())
	now := e.now().UnixMilli()
	reg := contract.SessionRegistration{SessionID: rec.SessionID, Agent: m.Agent, SpaceID: rec.SpaceID, Cwd: rec.Cwd, CreatedAt: &now, UpdatedAt: now,
		Kind: contract.RunnerACP, StateSync: contract.StateSyncFull, RequestID: contract.Some(m.RequestID)}
	if _, err := e.d.Router.Call(ctx, &contract.SessionRegisterMsg{Session: reg}); err != nil {
		e.log.Warn("re-register failed", "requestId", m.RequestID, "code", string(contract.CodeOf(err)))
	}
}

// create starts the agent with session/new in mode, registers the session (re-keying the lease from
// the request id) and delivers the prompt.
func (e *Engine) create(m *contract.SessionCreateMsg, mode string) {
	ctx := e.runCtx()
	if _, ok := e.spaceRoot(m.SpaceID); !ok {
		e.createFailed(m, contract.Errorf(contract.CodeCreateFailed, "space %s is not on this device", m.SpaceID))
		return
	}
	if e.d.SpaceCheck != nil {
		if err := e.d.SpaceCheck(m.SpaceID); err != nil {
			e.createFailed(m, err)
			return
		}
	}
	lease := m.Lease
	lease.SessionID = m.RequestID
	if !e.d.Leases.Grant(lease) {
		return
	}
	// Step A4 on the machine: the agent software is installed before the adapter starts (machine.md §1.7).
	if e.d.Prepare != nil {
		if err := e.d.Prepare(ctx); err != nil {
			e.createFailed(m, err)
			return
		}
	}
	// The space's folder is read once the agent software is there (which can take minutes) and a move of the space
	// folders is over; until the session is registered a move waits for it (D-337).
	root, started, err := e.startIn(m.SpaceID, m.RequestID)
	if err != nil {
		e.createFailed(m, err)
		return
	}
	defer started()
	cwd := cwdAbs(root, m.Cwd)
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		e.createFailed(m, contract.Errorf(contract.CodeCreateFailed, "cwd: %v", err))
		return
	}
	// D-344: the folder's own files run in the session, so they start only with trust (agents.md §3.9). This device
	// lists them on its own disk; with none trusted no agent starts and the router shows the owner what they are.
	ft, err := e.d.Adapter.FolderTrust(ctx, root, cwd, mode)
	if err != nil {
		e.createFailed(m, err)
		return
	}
	if !e.trustStarts(ft, m.Trust) {
		e.createFailed(m, trustRequired(ft))
		return
	}
	rec := createRecord{RequestID: m.RequestID, SpaceID: m.SpaceID, Cwd: m.Cwd}
	if err := e.saveCreate(rec); err != nil {
		e.createFailed(m, contract.Errorf(contract.CodeCreateFailed, "state dir: %v", err))
		return
	}
	h := &acpHandler{}
	var bound *session
	onExit := func(ap *agentProc) {
		if s := h.s.Load(); s != nil {
			s.onAgentExit(ap)
		}
	}
	picked := ""
	if e.covers(mode) {
		picked = mode
	} else if !e.modeAllowed(mode) {
		mode = contract.DefaultSessionMode // the owner's yes ended while the create waited
	}
	ap, err := e.spawnAgent(ctx, m.RequestID, cwd, picked, h, onExit)
	if err != nil {
		e.createFailed(m, err)
		return
	}
	sid, created, err := ap.acp.NewSession(ctx, cwd)
	if err != nil {
		ap.stopping.Store(true)
		_ = ap.acp.Close()
		e.createFailed(m, contract.Errorf(contract.CodeAgentStartFailed, "session/new: %v", err))
		return
	}
	// The agent has read the folder's files now. One that came after the look above was loaded unseen, so the device looks once
	// more (agents.md §3.9): no prompt runs on what nobody trusted.
	ft, err = e.d.Adapter.FolderTrust(ctx, root, cwd, mode)
	if err == nil && !e.trustStarts(ft, m.Trust) {
		err = trustRequired(ft)
	}
	if err != nil {
		ap.stopping.Store(true)
		_ = ap.acp.Close()
		_ = os.Remove(e.createPath(m.RequestID)) // there is no session yet: after the tap this request starts again
		e.createFailed(m, err)
		return
	}
	rec.SessionID = sid
	if err := e.saveCreate(rec); err != nil {
		e.log.Warn("could not record the created session id", "requestId", m.RequestID)
	}
	// Always, the default mode too: with none the adapter starts in Auto, or in the mode a settings file names (D-341).
	h.mode.Store(nil)
	err = e.askMode(ctx, ap, sid, mode)
	inEffect := mode
	if named := h.mode.Load(); named != nil {
		inEffect = *named // the mode the agent named last during the call is the one it is in
	}
	if err != nil || !e.modeAllowed(inEffect) && inEffect != picked {
		e.log.Warn("session/set_mode failed", "requestId", m.RequestID, "mode", mode, "inEffect", inEffect, "code", string(contract.CodeOf(err)))
		ap.stopping.Store(true)
		_ = ap.acp.Close()
		e.createFailed(m, modeNotTaken(contract.CodeCreateFailed, mode))
		return
	}
	bound = e.newSession(sid, m.Lease.Epoch, m.SpaceID, m.Cwd, cwd)
	bound.agent, bound.unprompted = ap, true
	bound.noteModes(created)
	// The mode of this lease: an agent that restarts under it gets it again (mode.go ensureMode).
	bound.modeWanted = inEffect
	if inEffect == picked { // else the agent went elsewhere by itself (a model with no Auto mode), which ends the pick
		bound.picked = picked
	}
	bound.snapshot.AgentModes = contract.Some(withCurrentMode(bound.snapshot.AgentModes, inEffect))
	h.s.Store(bound)
	e.d.Leases.Rekey(m.RequestID, sid)
	e.addSession(bound)
	now := e.now().UnixMilli()
	reg := contract.SessionRegistration{SessionID: sid, Agent: m.Agent, SpaceID: m.SpaceID, Cwd: m.Cwd, CreatedAt: &now, UpdatedAt: now,
		Kind: contract.RunnerACP, StateSync: contract.StateSyncFull, RequestID: contract.Some(m.RequestID),
		Trust: &ft} // what the session started with, also nothing: the router's record of the folder (D-344)
	if _, err := e.d.Router.Call(ctx, &contract.SessionRegisterMsg{Session: reg}); err != nil {
		e.log.Warn("session.register after create failed", "requestId", m.RequestID, "code", string(contract.CodeOf(err)))
	}
	bound.mu.Lock()
	bound.phase = phaseReady
	ended := !bound.takesLocked(bound.modeWanted)
	bound.mu.Unlock()
	bound.takesWork()
	if ended { // the owner's yes, while the agent started: no prompt runs in its mode
		bound.leaveYes()
	}
	bound.sendState()
	// From here a move of the space's folder releases the session like the others there (ReleaseSpaces). A move that
	// waited for this create releases it now: its prompt does not run in the old folder but goes back to the queue,
	// for the session's next holder (modes.md §7).
	if started() {
		return
	}
	if m.Prompt != nil {
		if _, err := bound.deliver(*m.Prompt, "viewer"); err != nil {
			e.log.Warn("initial prompt not delivered", "sessionId", sid, "code", string(contract.CodeOf(err)))
		}
		return
	}
	bound.armIdle()
}
