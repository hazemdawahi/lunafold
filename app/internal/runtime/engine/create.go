package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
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
	return ownfile.Replace(tmp, p)
}

// onCreate acks session.create and creates the session in the background (stream.md §5).
func (e *Engine) onCreate(_ context.Context, m *contract.SessionCreateMsg) (any, error) {
	ag, ok := e.agentToStart(m.Agent)
	if !ok {
		go e.refuseCreate(m, contract.Errorf(contract.CodeNotSupported, "agent %q is not available on this device", m.Agent))
		return nil, nil
	}
	mode, ok := e.allowedMode(ag, m.AgentModeID)
	if !ok {
		go e.refuseCreate(m, contract.NewError(contract.CodeModeNotAllowed, e.modeRefusal(ag, mode)))
		return nil, nil
	}
	if !insideSpace(m.Cwd) {
		go e.refuseCreate(m, contract.Errorf(contract.CodeCreateFailed, "the folder %q is not in its space", m.Cwd))
		return nil, nil
	}
	e.createMu.Lock()
	defer e.createMu.Unlock()
	if e.creatingNow(m.RequestID) {
		// A repeat (lost ack, reconnect) while this request is still being created, for example while the
		// machine installs its agent software: the attempt goes on under the newest lease (D-405), and its
		// register or create_failed answers the repeat.
		if e.takeNewer(m, "") {
			e.newer[m.RequestID] = m
		}
		return nil, nil
	}
	rec, err := e.loadCreate(m.RequestID)
	if err != nil {
		return nil, contract.NewError(contract.CodeInternal, "state dir: "+err.Error())
	}
	if rec != nil && rec.SessionID != "" {
		go e.reRegister(m, rec, e.takeNewer(m, rec.SessionID))
		return nil, nil
	}
	if rec != nil {
		// Crashed between storing the request and session/new: the agent may have created a
		// session we cannot identify; refuse rather than risk a second one.
		go e.refuseCreate(m, contract.NewError(contract.CodeCreateFailed, "an earlier attempt of this request was interrupted"))
		return nil, nil
	}
	if !e.takeNewer(m, "") {
		return nil, e.endedLease(m.RequestID)
	}
	if l, _ := e.d.Leases.Lease(m.RequestID); !e.takesSessions() { // as in onGranted
		me := e.deviceID()
		go e.releaseBare(l, contract.Continuation{Needed: false, Reason: contract.ContinuationSleep, TurnState: contract.TurnIdle, FromDeviceID: &me}, contract.ContinuationSleep, place{}, 0)
		return nil, nil
	}
	e.mu.Lock()
	e.creating[m.RequestID] = creation{m.SpaceID, m.Agent}
	e.mu.Unlock()
	go e.runCreate(ag, m, mode)
	return nil, nil
}

// runCreate runs create, and again when a repeat brought a newer lease just as the attempt found that
// its own was gone.
func (e *Engine) runCreate(ag Agent, m *contract.SessionCreateMsg, mode string) {
	for {
		before, _ := e.d.Leases.Lease(m.RequestID)
		e.create(ag, m, mode)
		e.createMu.Lock()
		l, left := e.d.Leases.Lease(m.RequestID)
		again := left && l.Epoch > before.Epoch && !e.d.Leases.Fenced(m.RequestID)
		if n := e.newer[m.RequestID]; n != nil {
			m = n // with what the owner allowed since
		}
		delete(e.newer, m.RequestID)
		if !again {
			e.mu.Lock()
			delete(e.creating, m.RequestID)
			e.mu.Unlock()
		}
		e.createMu.Unlock()
		if !again {
			return
		}
	}
}

// takeNewer takes the lease of a session.create when it is newer than what this device has for the request
// (D-405). A session of the request that runs here goes on under it: made is the one an earlier attempt
// made, "" while an attempt runs, whose session can be there already. The caller holds createMu.
func (e *Engine) takeNewer(m *contract.SessionCreateMsg, made string) bool {
	cur, held := e.d.Leases.Lease(cmp.Or(made, m.RequestID))
	if held && cur.Epoch >= m.Lease.Epoch {
		return false
	}
	l := m.Lease
	l.SessionID = m.RequestID
	if !e.d.Leases.Grant(l) {
		return false
	}
	sid := cmp.Or(made, cur.SessionID)
	e.settleBy(m.RequestID, l.Epoch, false)
	e.settleBy(sid, l.Epoch, false)
	live := false
	if s := e.session(sid); s != nil {
		s.mu.Lock()
		if live = s.phase == phaseAcquiring || s.phase == phaseReady; live {
			s.epoch = l.Epoch
		}
		s.mu.Unlock()
	}
	if live || made != "" {
		e.d.Leases.Rekey(m.RequestID, sid)
	}
	return true
}

// leased waits until the router has confirmed the lease of a session.create, or of the session it made,
// under the newest epoch (D-404, D-405). False: this device has none any more, since the router has given
// the request on, so nothing of it runs here and nothing is answered.
func (e *Engine) leased(ctx context.Context, id string) bool {
	for {
		l, ok := e.d.Leases.Lease(id)
		if !ok {
			return false
		}
		if e.confirmed(ctx, l.SessionID, l.Epoch) {
			return true
		}
		if now, ok := e.d.Leases.Lease(id); !ok || now.Epoch == l.Epoch {
			return false
		}
	}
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
	_, creating := e.creating[requestID]
	return creating
}

// createFailed answers an attempt that failed. One that lost its lease (leased), or whose lease goes back
// right now, which stops its agent, is over without an answer: the request goes to the next machine.
func (e *Engine) createFailed(m *contract.SessionCreateMsg, err error) {
	if l, ok := e.d.Leases.Lease(m.RequestID); !ok || l.Status == contract.LeaseRevoking || contract.IsCode(err, contract.CodeNotLeaseHolder) {
		e.forgetCreate(m.RequestID)
		return
	}
	e.refuseCreate(m, err)
}

func (e *Engine) refuseCreate(m *contract.SessionCreateMsg, err error) {
	ctx := context.WithoutCancel(e.runCtx())
	body := asContractError(err).Body()
	refused, _ := e.d.Leases.Lease(m.RequestID) // the owner's yes can bring a newer one before this is answered
	if _, cerr := e.d.Router.Call(ctx, &contract.SessionCreateFailedMsg{RequestID: m.RequestID, Error: body}); cerr != nil {
		e.log.Warn("session.create_failed not sent", "requestId", m.RequestID, "code", string(contract.CodeOf(cerr)))
	}
	e.d.Leases.Released(m.RequestID, refused.Epoch)
}

// forgetCreate drops the record of an attempt that ended before its prompt reached the agent: when the
// request comes back, it starts anew.
func (e *Engine) forgetCreate(requestID string) {
	if e.d.StateDir != "" {
		_ = os.Remove(e.createPath(requestID))
	}
}

// holdBack keeps a session that a session.create just made out of what this device says of its sessions by itself, until the
// returned func is called. The router hears of it first as the answer to the request: a connection that comes back in
// between has the device name all its sessions, and this one would look like one that began here (D-986).
func (e *Engine) holdBack(sid string) (named func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.unnamed[sid] = true
	return func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.unnamed, sid)
	}
}

// registerCreated registers the session of a session.create until the router answered: only then does the
// router know the session and name its lease by it, and a dropped connection can take the message with it.
// not_lease_holder: the lease is gone.
func (e *Engine) registerCreated(ctx context.Context, reg contract.SessionRegistration) error {
	for {
		_, err := e.d.Router.Call(ctx, &contract.SessionRegisterMsg{Session: reg})
		if err == nil {
			e.d.Leases.Registered(reg.SessionID)
			return nil
		}
		e.log.Warn("session.register of a created session failed", "sessionId", reg.SessionID, "code", string(contract.CodeOf(err)))
		if !sendAgain(err) {
			return err
		}
		if e.sleep(ctx, e.d.Timing.ReleaseRetry) != nil || !e.leased(ctx, reg.SessionID) {
			return contract.NewError(contract.CodeNotLeaseHolder, "the lease of the created session is gone")
		}
	}
}

// reRegister answers a repeat of a request whose session was made before: the session is registered again.
// newer: the repeat brought a newer lease, which that moves to the session (D-405). When the session does
// not run here any more (another process made it, or it lost its lease) it is given back as a lease unknown
// after a restart is (OnWelcome): its next grant resumes it and reads in the transcript whether the prompt ran.
func (e *Engine) reRegister(m *contract.SessionCreateMsg, rec *createRecord, newer bool) {
	ctx := context.WithoutCancel(e.runCtx())
	now := e.now().UnixMilli()
	reg := contract.SessionRegistration{SessionID: rec.SessionID, Agent: m.Agent, SpaceID: rec.SpaceID, Cwd: rec.Cwd, CreatedAt: &now, UpdatedAt: now,
		Kind: contract.RunnerACP, StateSync: contract.StateSyncFull, RequestID: contract.Some(m.RequestID)}
	if !newer {
		if _, err := e.d.Router.Call(ctx, &contract.SessionRegisterMsg{Session: reg}); err != nil {
			e.log.Warn("re-register failed", "requestId", m.RequestID, "code", string(contract.CodeOf(err)))
		}
		return
	}
	if e.registerCreated(ctx, reg) != nil {
		return
	}
	l, ok := e.d.Leases.Lease(rec.SessionID)
	if s := e.session(rec.SessionID); s != nil {
		if s.currentEpoch() == l.Epoch {
			return
		}
		<-s.done // it still ends under its earlier lease
	}
	if ok {
		e.releaseUnknown(l)
	}
}

// create starts the agent with session/new in mode, registers the session (re-keying the lease from
// the request id) and delivers the prompt, all under the request's newest lease (D-405): without one it
// starts nothing and answers nothing.
func (e *Engine) create(ag Agent, m *contract.SessionCreateMsg, mode string) {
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
	// Step A4 on the machine: the agent software is installed before the adapter starts (machine.md §1.7).
	if err := e.prepare(ctx, ag, m.SpaceID, m.Cwd); err != nil {
		e.createFailed(m, err)
		return
	}
	// In a first copy a project's files come over a long time, the address of its repository last. The owner is asked about all
	// of them, once: a yes to half of them would not cover the rest (environment.md §10.4).
	e.catchUp(ctx, ag, m.SpaceID, func() bool { return !e.agentTrusts(ctx, ag, m, mode) })
	// The new agent of a change starts on the files that the last one left, as after a move, on a computer too (D-980).
	if from := m.HandoverFrom; from != nil {
		if err := e.syncTo(ctx, ag, contract.ResumeFrom{SpaceSeqs: from.SpaceSeqs}); err != nil {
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
	ft, err := ag.Adapter.FolderTrust(ctx, root, cwd, mode)
	if err != nil {
		e.createFailed(m, err)
		return
	}
	if !e.trustStarts(ft, m.Trust) {
		e.createFailed(m, trustRequired(ft))
		return
	}
	e.takeSetup(ctx, ag)
	// Another agent had the conversation: it is read before this one starts, so that a conversation that cannot be read
	// changes nothing (handoff.md §13).
	var stints []handover.Stint
	if m.HandoverFrom != nil {
		if stints, err = e.readStints(ctx, m.RequestID, stintsOf(m.HandoverFrom), func() bool {
			_, ok := e.d.Leases.Lease(m.RequestID)
			return ok
		}); err != nil {
			e.createFailed(m, handoverFailed(err))
			return
		}
	}
	if !e.leased(ctx, m.RequestID) {
		return // the install can take minutes: the router has given the request on meanwhile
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
	if e.covers(ag, mode) {
		picked = mode
	} else if !e.modeAllowed(ag, mode) {
		mode, _ = e.allowedMode(ag, nil) // the owner's yes ended while the create waited
	}
	ap, err := e.spawnAgent(ctx, ag, m.RequestID, cwd, picked, h, onExit)
	if err != nil {
		e.createFailed(m, err)
		return
	}
	nctx, done, late := e.startLimit(ctx, ag)
	sid, created, err := ap.acp.NewSession(nctx, cwd)
	if err != nil {
		if late() {
			err = e.notAnswering(ag, false)
		} else {
			err = e.startError(ag, contract.CodeAgentStartFailed, "session/new", ap.started, err)
		}
	}
	done()
	if err != nil {
		go e.stopAgent(ap)
		e.createFailed(m, err)
		return
	}
	named := e.holdBack(sid)
	defer named()
	e.startWorked(ag.Kind())
	// The agent has read the folder's files now. One that came after the look above was loaded unseen, so the device looks once
	// more (agents.md §3.9): no prompt runs on what nobody trusted.
	ft, err = ag.Adapter.FolderTrust(ctx, root, cwd, mode)
	if err == nil && !e.trustStarts(ft, m.Trust) {
		err = trustRequired(ft)
	}
	if err != nil {
		go e.stopAgent(ap)
		e.forgetCreate(m.RequestID) // there is no session yet: after the tap this request starts again
		e.createFailed(m, err)
		return
	}
	rec.SessionID = sid
	if err := e.saveCreate(rec); err != nil {
		e.log.Warn("could not record the created session id", "requestId", m.RequestID)
	}
	// Always, the default mode too: with none the adapter starts in Auto, or in the mode a settings file names (D-341).
	h.mode.Store(nil)
	inEffect := mode
	if mode == "" { // the agent has no modes, or names them only now: its adapter let it start in no other than one it offers
		inEffect = currentMode(created)
	} else {
		err = e.askMode(ctx, ap, sid, mode)
		if named := h.mode.Load(); named != nil {
			inEffect = *named // the mode the agent named last during the call is the one it is in
		}
	}
	if err != nil || mode != "" && !e.modeAllowed(ag, inEffect) && inEffect != picked {
		e.log.Warn("session/set_mode failed", "requestId", m.RequestID, "mode", mode, "inEffect", inEffect, "code", string(contract.CodeOf(err)))
		go e.stopAgent(ap)
		e.createFailed(m, modeNotTaken(ag, contract.CodeCreateFailed, mode))
		return
	}
	bound = e.newSession(ag, sid, 0, m.SpaceID, m.Cwd, cwd)
	if from := m.HandoverFrom; from != nil {
		h := &handing{Before: stintsOf(from), Cut: from.Cut != nil && *from.Cut, Old: from.PendingPaths}
		if h.block, err = e.handOver(ag, sid, stints, h); err == nil && h.block != nil {
			err = bound.keepHanding(h)
		}
		if err != nil {
			go e.stopAgent(ap)
			e.createFailed(m, handoverFailed(err))
			return
		}
	}
	bound.agent, bound.unprompted, bound.grantTrust = ap, true, m.Trust
	bound.noteStart(created)
	// The mode of this lease: an agent that restarts under it gets it again (mode.go ensureMode).
	bound.modeWanted = inEffect
	if inEffect == picked && picked != "" { // else the agent went elsewhere by itself (a model with no Auto mode), which ends the pick
		bound.picked = picked
	}
	if inEffect != "" {
		bound.snapshot.AgentModes = contract.Some(withCurrentMode(bound.snapshot.AgentModes, inEffect))
	}
	if !e.bindCreated(m.RequestID, bound, ap) {
		bound.finish()
		go e.stopAgent(ap)
		e.forgetCreate(m.RequestID)
		return
	}
	h.s.Store(bound)
	now := e.now().UnixMilli()
	reg := contract.SessionRegistration{SessionID: sid, Agent: m.Agent, SpaceID: m.SpaceID, Cwd: m.Cwd, CreatedAt: &now, UpdatedAt: now,
		Kind: contract.RunnerACP, StateSync: contract.StateSyncFull, RequestID: contract.Some(m.RequestID),
		Trust: &ft} // what the session started with, also nothing: the router's record of the folder (D-344)
	if err := e.registerCreated(ctx, reg); err != nil {
		bound.finish()
		go e.stopAgent(ap)
		e.createFailed(m, err)
		return
	}
	named()
	bound.mu.Lock()
	if bound.phase == phaseAcquiring {
		bound.phase = phaseReady
	}
	ended := bound.phase == phaseReady && !bound.takesLocked(bound.modeWanted)
	bound.mu.Unlock()
	bound.takesWork()
	if ended { // the owner's yes, while the agent started: no prompt runs in its mode
		bound.leaveYes()
	}
	go bound.noteMissing(ctx)
	bound.sendState()
	// From here a move of the space's folder releases the session like the others there (ReleaseSpaces). A move that
	// waited for this create releases it now: its prompt does not run in the old folder but goes back to the queue,
	// for the session's next holder (modes.md §7).
	if started() {
		return
	}
	if m.Prompt != nil {
		if !e.leased(ctx, sid) {
			return // the prompt goes to the session's next holder
		}
		if _, err := bound.deliver(*m.Prompt, "viewer"); err != nil {
			e.log.Warn("initial prompt not delivered", "sessionId", sid, "code", string(contract.CodeOf(err)))
		}
		return
	}
	if from := m.HandoverFrom; from != nil && len(stintsOf(from)) > 0 { // the owner wrote nothing: the agent is told to go on
		if e.leased(ctx, sid) {
			bound.goOn()
		}
		return
	}
	bound.armIdle()
}

// bindCreated makes s, with its agent ap, the session of a session.create and moves the request's lease to
// it; false when that is gone or fenced.
func (e *Engine) bindCreated(requestID string, s *session, ap *agentProc) bool {
	e.createMu.Lock()
	defer e.createMu.Unlock()
	l, ok := e.d.Leases.Lease(requestID)
	if !ok {
		return false
	}
	s.epoch = l.Epoch // nobody else knows s yet
	e.mu.Lock()
	ap.id, ap.s = s.id, s
	e.mu.Unlock()
	e.addSession(s)
	_, ok = e.d.Leases.Rekey(requestID, s.id)
	return ok
}
