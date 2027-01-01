package engine

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// AttachPower subscribes to power transitions (handoff.md §3, modes.md §2).
func (e *Engine) AttachPower(p contract.PowerEvents) (cancel func()) {
	return p.Subscribe(func(ev contract.PowerEvent) {
		switch ev.Kind {
		case contract.PowerWillSleep:
			e.Sleep(contract.ContinuationSleep, "system_sleep", e.d.Timing.SleepBudget)
			// Offline before the sleep is allowed: a suspend that fails sends its wake at once (logind's
			// PrepareForSleep(false)), and a close that came after that wake's reconnect would keep the
			// device offline until its next sleep.
			e.setOnline(false)
			if ev.Allow != nil {
				ev.Allow()
			}
		case contract.PowerWillShutdown:
			e.Sleep(contract.ContinuationShutdown, "shutdown", e.d.Timing.ShutdownBudget)
			if ev.Allow != nil {
				ev.Allow()
			}
		case contract.PowerDidWake:
			if ev.Unannounced {
				// The freeze watch found a pause nobody announced (D-186): the socket is dead after it,
				// and a frame sent on it would wait for an ack that never comes.
				e.setOnline(false)
			}
			e.Wake(true)
		case contract.PowerDarkWake:
			e.Wake(false)
		case contract.PowerDisplayOff:
			e.uploadNow()
		}
	})
}

// uploadNow starts to send what waits to go up: the changes of the folders and the conversations whose lease this device
// holds. It gives nothing back, and it does not wait: the notice of a sleep comes only once this one is handled (D-867).
// The next call and a sleep end what still runs, since a release sends the same in its own order.
func (e *Engine) uploadNow() {
	ctx, cancel := context.WithCancel(e.runCtx())
	e.endUploads(cancel)
	up := func(what, id string, send func() error) {
		go func() {
			if err := send(); err != nil && ctx.Err() == nil {
				e.log.Info("an upload before a possible sleep failed", what, id, "code", string(contract.CodeOf(err)))
			}
		}()
	}
	if e.d.Syncer != nil {
		for _, sp := range e.spaces() {
			up("spaceId", sp.SpaceID, func() error {
				_, err := e.d.Syncer.Flush(contract.WithFlushChanges(ctx), sp.SpaceID)
				return err
			})
		}
	}
	for _, l := range e.d.Leases.Status() {
		up("sessionId", l.SessionID, func() error {
			ag := e.agentOf(l.SessionID)
			if ag.State == nil {
				return nil
			}
			return ag.State.Upload(ctx, l.SessionID, contract.UploadResume)
		})
	}
}

// endUploads ends what uploadNow started; next ends what starts now.
func (e *Engine) endUploads(next context.CancelFunc) {
	e.mu.Lock()
	last := e.stopUploads
	e.stopUploads = next
	e.mu.Unlock()
	if last != nil {
		last()
	}
}

func (e *Engine) setOnline(on bool) {
	if e.d.SetOnline != nil {
		e.d.SetOnline(on)
	}
}

// Sleep announces presence.sleeping and releases every lease within budget (handoff.md §3).
// reason is system_sleep, shutdown or user.
func (e *Engine) Sleep(cont contract.ContinuationReason, reason string, budget time.Duration) {
	e.mu.Lock()
	e.awake, e.ownerHere = false, false // the router forgets the owner with presence.sleeping (owner.go)
	e.mu.Unlock()
	e.endUploads(nil)
	// presence.sleeping is written before any frame of the releases and takes no in-flight slot: the
	// network can be gone a moment after the signal, and the router's sleep deadline needs only this
	// frame (D-185). Both must finish before the caller allows the sleep or closes the socket.
	var wg sync.WaitGroup
	if e.d.Role == contract.DeviceLaptop || reason == "shutdown" {
		ctx, cancel := e.withTimeout(context.WithoutCancel(e.runCtx()), budget)
		wait := e.announce(ctx, &contract.PresenceSleepingMsg{Reason: reason, FlushBudgetMs: budget.Milliseconds()})
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer cancel()
			if _, err := wait(); err != nil {
				e.log.Info("presence.sleeping not acked", "code", string(contract.CodeOf(err)))
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		e.releaseAll(cont, budget)
	}()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	t := e.d.Clock.NewTimer(budget)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C():
		e.log.Warn("sleep budget ended before every lease was released")
		// This device forgets them as after a release (handoff.md §2.1). Kept, they would self-fence at the wake: a
		// loss, though nobody else had the sessions.
		for _, h := range e.d.Leases.HeldForHello() {
			e.d.Leases.Released(h.SessionID, h.Epoch)
		}
	}
	e.kickStatus()
}

// Wake handles did-wake (full) and dark wakes: leases are suspended until welcome or an ok renew
// confirms them; only a full wake reconnects and claims presence (CR-36).
func (e *Engine) Wake(full bool) {
	e.d.Leases.SuspendAll()
	if !full {
		return
	}
	e.mu.Lock()
	e.awake, e.wokeAt = true, e.now()
	e.mu.Unlock()
	e.setOnline(true)
	if e.d.Router.State() == contract.ConnReady {
		// presence.awake goes out before the renew: until it arrives the router keeps the deadline
		// of the sleep this device announced, whatever a renew says (D-185).
		ctx, cancel := context.WithTimeout(context.WithoutCancel(e.runCtx()), time.Duration(contract.AckTimeoutMs)*time.Millisecond)
		wait := e.announce(ctx, &contract.PresenceAwakeMsg{})
		go func() {
			defer cancel()
			_, _ = wait()
		}()
		e.d.Leases.RenewNow()
	}
	e.kickStatus()
}

// announce writes msg ahead of every frame sent after it returns, where the client can
// (contract.Announcer); elsewhere it is an ordinary call. wait returns the ack.
func (e *Engine) announce(ctx context.Context, msg contract.Message) (wait func() (json.RawMessage, error)) {
	if a, ok := e.d.Router.(contract.Announcer); ok {
		w, err := a.Announce(ctx, msg)
		if err != nil {
			return func() (json.RawMessage, error) { return nil, err }
		}
		return w
	}
	done := make(chan struct{})
	var raw json.RawMessage
	var err error
	go func() {
		defer close(done)
		raw, err = e.d.Router.Call(ctx, msg)
	}()
	return func() (json.RawMessage, error) {
		<-done
		return raw, err
	}
}

// OnDisconnect suspends every lease when the socket drops (modes.md §5.5).
func (e *Engine) OnDisconnect() { e.d.Leases.SuspendAll() }

// OnReplaced runs when the router closed the socket with 4409: another process connected as this
// device and its hello ended every lease of this one (modes.md §2 Instances, CR-4). They are lost
// now rather than at the welcome after reconnectMaxMs: a suspended turn would keep its agent
// writing to the space meanwhile, and those edits would be committed as the holder's. The router
// cannot tell the two processes apart, so none of the sessions counts as kept.
func (e *Engine) OnReplaced() {
	e.d.Leases.LoseAll()
	e.settleReplaced()
}

// OnWelcome applies welcome.leases (handoff.md §9) and welcome.heads, then asks the terminals of
// sessions that stay on the cloud machine whether to switch them here (OfferSwitches: a wake or a
// reconnect moves them no more, D-129). It does not wait for replies.
func (e *Engine) OnWelcome(_ context.Context, w contract.DeviceWelcomeMsg) {
	e.partsWelcomed(&w)
	// Commits that landed while this device was away sent it no sync.head; the welcome's heads are
	// that hint, so the namespaces pull them now (state.md §6).
	if e.d.Hints != nil {
		e.d.Hints.Reconnected()
	}
	for ns, seq := range w.Heads {
		e.onHead(ns, seq)
	}
	res := e.d.Leases.Reconcile(w.Leases, w.ServerTime)
	for _, l := range w.Leases {
		e.d.Leases.SeenEpoch(l.SessionID, l.Epoch)
	}
	for _, l := range res.FencedListed {
		go e.releaseSelfFenced(l) // each waits for its own agent (D-402)
	}
	go func() {
		for _, l := range res.Unknown {
			if e.d.Leases.Grant(l) && !e.d.BackgroundOnly { // there the hook handler has it: for its reply, else it goes back
				e.releaseUnknown(l)
			}
		}
	}()
	go e.settleLosses()
	e.forgetTerminalReports()
	e.OnReady()
	e.ownerForgotten()
	e.LookForOwner()
	e.offerSwitchesLater()
}

// OnReady tells the router what this device knows of its sessions and of itself, once the connection takes messages. A
// welcome comes a moment before that, and a loop that woke for it would find no connection and wait for its next tick.
func (e *Engine) OnReady() {
	if e.d.Router.State() != contract.ConnReady {
		return
	}
	e.kickRegistrations()
	e.kickStatus()
}

// releaseUnknown gives back a lease that an earlier process of this device had: the next holder decides from the
// transcript tail (handoff.md §11 rule 1, turnState unknown).
func (e *Engine) releaseUnknown(l contract.Lease) {
	me := e.deviceID()
	cont := contract.Continuation{Needed: true, Reason: contract.ContinuationAgentRestarted, TurnState: contract.TurnUnknown, FromDeviceID: &me}
	e.nameUnsent(&cont, e.placeOf(l.SessionID).spaceID, true)
	e.releaseBare(l, cont, contract.ContinuationAgentRestarted, place{}, 0)
}

// releaseSelfFenced gives back a lease that this device fenced itself and the welcome still lists (IM-10),
// once what the fence stops is over: the session's agent, or the interrupted reply of its terminal.
func (e *Engine) releaseSelfFenced(l contract.Lease) {
	if s := e.session(l.SessionID); s != nil {
		s.releaseFenced()
		return
	}
	me := e.deviceID()
	cont := contract.Continuation{Needed: false, Reason: contract.ContinuationSelfFence, TurnState: contract.TurnIdle, FromDeviceID: &me}
	e.mu.Lock()
	t := e.terminals[l.SessionID]
	interrupted := t != nil && t.cut != nil
	switch {
	case interrupted:
		cont = *t.cut
	case t != nil && t.granted != nil:
		cont = *t.granted
	}
	e.mu.Unlock()
	if interrupted {
		e.replyEnds(l.SessionID)
	}
	e.nameUnsent(&cont, e.placeOf(l.SessionID).spaceID, true)
	e.releaseBare(l, cont, contract.ContinuationSelfFence, place{}, 0)
	e.forgetTUI(l.SessionID)
}

// ---- registrations ----

func (e *Engine) registrationLoop(ctx context.Context) {
	t := e.d.Clock.NewTicker(e.d.Timing.RegistrationEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		case <-e.kickReg:
		}
		e.syncRegistrations(ctx)
	}
}

// syncRegistrations sends session.register for sessions whose registration changed.
func (e *Engine) syncRegistrations(ctx context.Context) {
	if e.d.Router.State() != contract.ConnReady || e.noAgents() {
		return
	}
	e.regPass.Lock()
	defer e.regPass.Unlock()
	regs, err := e.registrations(ctx)
	if err != nil { // those of the other agents go out all the same
		e.log.Info("registrations unavailable", "code", string(contract.CodeOf(err)))
	}
	if len(regs) == 0 {
		return
	}
	send := func() {
		for _, r := range e.attachLists(regs) {
			e.sendRegistration(ctx, r, false)
		}
	}
	send() // before the folders are read, which can take a while
	if e.readLists(ctx, regs) {
		send()
	}
}

// registerSession sends sid's current registration now, so that the router sees its attachment
// before whatever this device sends next for it (CR-5: the unwrapped terminal, then the release). One that names an open
// terminal goes out again although nothing changed: the router clears the attachment when the session moves, and would
// send the session straight back here (D-606). It returns after the answer.
func (e *Engine) registerSession(ctx context.Context, sid string) { e.registerAgain(ctx, sid, true) }

// registerAgain is registerSession, without again only when the registration changed.
func (e *Engine) registerAgain(ctx context.Context, sid string, again bool) {
	regs, err := e.registrations(ctx)
	if err != nil {
		e.log.Info("registrations unavailable", "sessionId", sid, "code", string(contract.CodeOf(err)))
	}
	for _, r := range e.attachLists(regs) {
		if r.SessionID == sid {
			e.sendRegistration(ctx, r, again)
		}
	}
}

// terminalReport marks in regSent a registration that named an open terminal.
const terminalReport = "terminal:"

// forgetTerminalReports makes the sessions that a terminal has open here be registered again after a welcome, and only
// those (D-606): the router may have forgotten the terminals meanwhile, and all sessions would cost it a row each.
func (e *Engine) forgetTerminalReports() {
	e.mu.Lock()
	defer e.mu.Unlock()
	maps.DeleteFunc(e.regSent, func(_, key string) bool { return strings.HasPrefix(key, terminalReport) })
	e.regForgot++
}

// sendRegistration sends one session.register unless the same registration was acked before; with again, one that names
// an open terminal goes out all the same.
func (e *Engine) sendRegistration(ctx context.Context, r contract.SessionRegistration, again bool) {
	r.Attached = e.wrappers.attachment(r.SessionID, r.Attached)
	e.partsRegister(&r)
	raw, _ := json.Marshal(r)
	key := contract.SHA256Hex(raw)
	if r.Attached != nil {
		key = terminalReport + key
	}
	e.mu.Lock()
	same, forgot := e.regSent[r.SessionID] == key, e.regForgot
	e.mu.Unlock()
	if same && !(again && r.Attached != nil) {
		return
	}
	res, err := contract.CallResult[contract.SessionRegisterResult](ctx, e.d.Router, &contract.SessionRegisterMsg{Session: r})
	if err != nil {
		e.log.Info("session.register failed", "sessionId", r.SessionID, "code", string(contract.CodeOf(err)))
		return
	}
	e.mu.Lock()
	if e.regForgot == forgot { // else the router asked again while this one was on its way, and waits for one more
		e.regSent[r.SessionID] = key
	}
	e.mu.Unlock()
	if res.Created {
		e.d.Leases.SetRegistrar(r.SessionID)
	}
}

// ---- device.status and DaemonStatus ----

// statusLoop sends device.status when kicked, every StatusEvery, and when the last one sent is not true any more (reportDue):
// at once when the file sync says that something changed, else within deviceStatusMinIntervalMs. A machine without a lease
// has nothing to say in between and reports every deviceStatusIdleIntervalMs. A warning can come with no kick of its own: A1
// raises lease_lost_edits on its goroutine after the lease change kicked, and the kicks of a welcome can find the socket not
// ready yet (it is ready once OnWelcome returned).
func (e *Engine) statusLoop(ctx context.Context) {
	t := e.d.Clock.NewTicker(e.d.Timing.StatusEvery)
	defer t.Stop()
	check := e.d.Clock.NewTicker(time.Duration(contract.DeviceStatusMinIntervalMs) * time.Millisecond)
	defer check.Stop()
	for {
		due := func() bool { return true }
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			due = func() bool { return e.statusDue(ctx) }
		case <-e.kickStat:
		case <-e.kickSync:
			due = e.reportDue
		case <-check.C():
			due = e.reportDue
		}
		if !due() {
			continue
		}
		e.sendDeviceStatus(ctx, due)
		go e.sweepHandovers(ctx)
	}
}

// statusDue reports whether a tick of StatusEvery sends a device.status. On a machine without a lease most say nothing new
// (stream.md §7.6, D-612), but nothing else tells of a sign-out there.
func (e *Engine) statusDue(ctx context.Context) bool {
	if e.d.Role != contract.DeviceMachine || e.d.Leases.Count() > 0 {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.now().Sub(e.lastStat) >= contract.DeviceCountsIntervalMs*time.Millisecond // no second one right after another
	}
	signIns := signInKey(e.AgentAuth(ctx))
	e.mu.Lock()
	defer e.mu.Unlock()
	// Half a tick less, so that a tick that comes a moment early does not wait for the next one.
	idle := contract.DeviceStatusIdleIntervalMs*time.Millisecond - e.d.Timing.StatusEvery/2
	return signIns != e.sentAuth || e.now().Sub(e.lastStat) >= idle
}

// SyncChanged takes the word of the file sync, or of an agent's state sync, that its status changed (SyncDeps.OnStatus). It
// never blocks.
func (e *Engine) SyncChanged(string) {
	select {
	case e.kickSync <- struct{}{}:
	default:
	}
	e.tellWatchers()
}

// reportDue reports whether the router should hear now what changed since the last device.status that was sent: news at once,
// numbers alone at most every deviceCountsIntervalMs (stream.md §7.6, D-683). What did not go out stays due.
func (e *Engine) reportDue() bool {
	if e.d.Router.State() != contract.ConnReady {
		return false
	}
	news, counts := e.unsaid()
	e.mu.Lock()
	defer e.mu.Unlock()
	return news || counts && e.now().Sub(e.lastStat) >= contract.DeviceCountsIntervalMs*time.Millisecond
}

// unsaid reports whether there is news since the last device.status that was sent, and whether numbers moved.
func (e *Engine) unsaid() (news, counts bool) {
	warn := warningsKey(e.DeviceWarnings())
	n, c := syncKeys(e.syncStatus())
	e.mu.Lock()
	defer e.mu.Unlock()
	return warn != e.sentWarn || n != e.sentNews, c != e.sentCounts
}

// syncKeys identify what st says: without the numbers that only move, and with them. lastSyncAt is in neither, since it goes
// on while nothing happens. The position is news once the folder is level at another one, and so is the first file that waits.
func syncKeys(st contract.DeviceSyncStatus) (news, counts string) {
	st.Namespaces = slices.Clone(st.Namespaces)
	key := func(change func(ns *contract.NamespaceSyncStatus)) string {
		for i := range st.Namespaces {
			change(&st.Namespaces[i])
		}
		b, _ := json.Marshal(st)
		return string(b)
	}
	counts = key(func(ns *contract.NamespaceSyncStatus) { ns.LastSyncAt = nil })
	news = key(func(ns *contract.NamespaceSyncStatus) {
		ns.PendingUploads, ns.PendingDownloads, ns.OldestPendingAt = min(ns.PendingUploads, 1), min(ns.PendingDownloads, 1), nil
		if ns.State != contract.SyncIdle {
			ns.AppliedSeq = 0
		}
		if ns.LastError != nil { // its text can differ with each try
			ns.LastError = &contract.ErrorBody{Code: ns.LastError.Code}
		}
		if ns.Waiting != nil {
			ns.Waiting = &contract.SyncWaiting{For: ns.Waiting.For, Until: ns.Waiting.Until}
		}
	})
	return news, counts
}

// onRouterClock moves the times of a report to the router's clock, by which the web app shows them, when the clock here is off
// by minutes: since when a file waits, when it is tried again, until when a pause lasts. The end of the router's day is its own.
func onRouterClock(st *contract.DeviceSyncStatus, offset time.Duration) {
	by := offset.Round(time.Minute).Milliseconds()
	if by == 0 {
		return
	}
	move := func(at *int64) *int64 {
		if at == nil {
			return nil
		}
		t := *at + by
		return &t
	}
	for i := range st.Namespaces {
		ns := &st.Namespaces[i]
		ns.LastSyncAt, ns.OldestPendingAt, ns.PausedUntil = move(ns.LastSyncAt), move(ns.OldestPendingAt), move(ns.PausedUntil)
		ns.Problems = slices.Clone(ns.Problems)
		for j := range ns.Problems {
			p := &ns.Problems[j]
			p.Since, p.RetryAt = p.Since+by, move(p.RetryAt)
		}
	}
}

// fitReport keeps a report under the size that the router takes (stream.md §7.6). The names of the refused files go first, the
// oldest stay, and problemCount still says how many there are.
func fitReport(st *contract.DeviceRuntimeStatus) {
	fits := func() bool {
		b, err := json.Marshal(st)
		return err != nil || len(b) < contract.EventPayloadMaxBytes-1024 // the rest of the message
	}
	for n := contract.SyncProblemsMax; !fits() && n > 0; {
		n /= 2
		for i := range st.Sync.Namespaces {
			ns := &st.Sync.Namespaces[i]
			ns.Problems = ns.Problems[:min(n, len(ns.Problems))]
		}
	}
	for !fits() && len(st.Warnings) > 0 {
		st.Warnings = st.Warnings[:len(st.Warnings)/2]
	}
}

// signInKey identifies what the agents' sign-ins say, whenever that was looked at.
func signInKey(agents []contract.AgentAuthStatus) string {
	agents = slices.Clone(agents)
	for i := range agents {
		agents[i].CheckedAt = 0
	}
	b, _ := json.Marshal(agents)
	return string(b)
}

// warningsKey identifies a list of warnings whatever their order.
func warningsKey(ws []contract.Warning) string {
	keys := make([]string, 0, len(ws))
	for _, w := range ws {
		b, _ := json.Marshal(w)
		keys = append(keys, string(b))
	}
	slices.Sort(keys)
	return strings.Join(keys, "\n")
}

// markAuthFailed reports the auth of the agent of kind as failed after one that started at started (zero: unknown) could
// not sign in. One from before the credential changed says nothing about the new one: then only the status goes out, and
// its ok lets the router run the prompt again with a new agent. It reports whether the state is failed now.
func (e *Engine) markAuthFailed(kind string, started time.Time) bool {
	if e.d.BackgroundOnly {
		return false // his own terminal shows it, and no agent is asked (AgentAuth)
	}
	failed := e.now()
	e.mu.Lock()
	old := !started.IsZero() && started.Before(e.authSince[kind])
	e.mu.Unlock()
	if old {
		e.kickStatus()
		return false
	}
	st := contract.AgentAuthStatus{Agent: kind}
	if ad, ok := e.AdapterOf(kind); ok {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(e.runCtx()), 30*time.Second)
		st, _ = ad.AuthStatus(ctx)
		cancel()
		st.Agent = kind
	}
	st.OK = false
	if kind != e.first().Kind() {
		st.State = contract.AgentNeedsSignIn
	}
	st.Warnings = append(st.Warnings, contract.WarnAgentAuthFailed)
	st.CheckedAt = failed.UnixMilli() // the answer above came later: a reply can have begun since (AuthWorked)
	e.mu.Lock()
	e.authFail[kind] = &st
	delete(e.outAtStart, kind)
	e.mu.Unlock()
	e.kickStatus()
	return true
}

// noAgents: a machine without sessions of our own has nothing of an agent (machine.md §1.10). The state sync that it was
// built with never starts, so it must not be asked how far it is.
func (e *Engine) noAgents() bool { return e.d.BackgroundOnly && e.d.Role == contract.DeviceMachine }

// AgentAuth returns the auth status of every agent (hello.agents, device.status); one that gives no answer is left out.
// Without sessions of our own none is asked.
func (e *Engine) AgentAuth(ctx context.Context) []contract.AgentAuthStatus {
	out := []contract.AgentAuthStatus{}
	if e.d.BackgroundOnly {
		return out
	}
	for _, a := range e.Agents() {
		if a.Adapter == nil {
			continue
		}
		e.mu.Lock()
		failed := e.authFail[a.Kind()]
		// A start found nobody signed in, and the agent said the same: it is asked again, since he can sign in without Lunafold.
		again := failed != nil && failed.Kind == contract.AuthNone && e.outAtStart[a.Kind()]
		e.mu.Unlock()
		if failed != nil && !again {
			out = append(out, e.withAgentWarnings(*failed))
			continue
		}
		st, err := a.Adapter.AuthStatus(ctx)
		if again {
			if err != nil || !st.OK {
				out = append(out, e.withAgentWarnings(*failed))
				continue
			}
			e.ClearAuthFailureOf(a.Kind())
		}
		if err != nil {
			continue
		}
		if st.Agent == "" {
			st.Agent = a.Kind()
		}
		out = append(out, e.withAgentWarnings(st))
	}
	if e.d.AgentStates != nil {
		out = e.d.AgentStates(out)
	}
	return out
}

func (e *Engine) withAgentWarnings(st contract.AgentAuthStatus) contract.AgentAuthStatus {
	if e.d.AgentWarnings == nil || st.Agent != e.first().Kind() {
		return st
	}
	ws := append([]contract.WarningCode{}, st.Warnings...)
	for _, w := range e.d.AgentWarnings() {
		if !slices.Contains(ws, w) {
			ws = append(ws, w)
		}
	}
	st.Warnings = ws
	return st
}

// DeviceWarnings are device.status warnings: this device's own, A1's and A2's (stream.md §7.6).
func (e *Engine) DeviceWarnings() []contract.Warning {
	out := []contract.Warning{}
	if e.d.Warnings != nil {
		out = append(out, e.d.Warnings()...)
	}
	if e.d.Syncer != nil {
		out = append(out, e.d.Syncer.Warnings()...)
	}
	for _, a := range e.Agents() {
		if a.State != nil {
			out = append(out, a.State.Warnings()...)
		}
	}
	return out
}

// loginWarnings says for the device what agent_login_expiring says in its agents' status: the web page lists the
// device's warnings and shows no code of an agent (agents.md §3.6).
func loginWarnings(agents []contract.AgentAuthStatus, now time.Time) []contract.Warning {
	var out []contract.Warning
	for _, a := range agents {
		if a.LoginExpiresAt == nil || !slices.Contains(a.Warnings, contract.WarnAgentLoginExpiring) {
			continue
		}
		at := time.UnixMilli(*a.LoginExpiresAt).UTC()
		end := "ends on " + at.Format("Jan 2, 2006") + " at the latest"
		if at.Before(now) {
			end = "ended on " + at.Format("Jan 2, 2006")
		}
		out = append(out, contract.Warning{Code: contract.WarnAgentLoginExpiring,
			Message: contract.PickedName(a.Agent) + "'s sign-in on this server " + end + ". Sign in again from your computer: lunafold agent login " + a.Agent + " --on <server>",
			Details: map[string]any{"agent": a.Agent, "loginExpiresAt": *a.LoginExpiresAt}})
	}
	return out
}

// Guards are the sync guards of device.status and DaemonStatus (A1's local and router-held ones).
func (e *Engine) Guards() []contract.LocalGuard {
	out := []contract.LocalGuard{}
	if e.d.Syncer != nil {
		out = append(out, e.d.Syncer.Guards()...)
	}
	return out
}

// MarkAuthFailed reports the auth of the terminals' agent as failed (a terminal turn failed authenticating, CR-18).
func (e *Engine) MarkAuthFailed() { e.markAuthFailed(e.first().Kind(), time.Time{}) }

// AuthWorked is authWorked for a reply in a terminal.
func (e *Engine) AuthWorked(began time.Time) { e.authWorked(e.first().Kind(), began) }

// authWorked ends the state of a failed sign-in of the agent of kind after a reply that began since then (began) and
// ended by itself. The owner signed in again, which nothing else tells on a computer (agents.md §3.6). A reply from before says nothing, and neither
// does one without a prompt of ours (zero): what ran before, or what the agent went on with by itself, where a refusal
// ends the transcript's turn like an answer.
func (e *Engine) authWorked(kind string, began time.Time) {
	e.mu.Lock()
	failed := e.authFail[kind]
	over := failed != nil && began.UnixMilli() > failed.CheckedAt
	if over {
		delete(e.authFail, kind)
	}
	e.mu.Unlock()
	if over {
		e.kickStatus()
	}
}

// ClearAuthFailure is called when the credential of the terminals' agent changed: it signed in on this machine
// (agents.md §3.10).
func (e *Engine) ClearAuthFailure() { e.ClearAuthFailureOf(e.first().Kind()) }

// ClearAuthFailureOf is ClearAuthFailure for the agent of kind.
func (e *Engine) ClearAuthFailureOf(kind string) {
	e.mu.Lock()
	delete(e.authFail, kind)
	e.authSince[kind] = e.now()
	e.mu.Unlock()
}

// statusGapMargin is kept over deviceStatusMinIntervalMs between two device.status: a router of before D-683
// drops one it reads sooner than that after the last one it took, and it can read that one late
// (busy with the welcome it just sent), so two sent exactly that far apart lose the second.
const statusGapMargin = time.Second

// sendDeviceStatus sends device.status at most every deviceStatusMinIntervalMs plus the margin, and none when due says no
// more: the loop and TellRest can both have something to tell, and the first one tells it all.
func (e *Engine) sendDeviceStatus(ctx context.Context, due func() bool) {
	const minGap = contract.DeviceStatusMinIntervalMs*time.Millisecond + statusGapMargin
	e.statSend.Lock()
	defer e.statSend.Unlock()
	for {
		if e.d.Router.State() != contract.ConnReady || !due() {
			return
		}
		e.mu.Lock()
		wait := e.lastStat.Add(minGap).Sub(e.now())
		e.mu.Unlock()
		if wait <= 0 {
			break
		}
		e.statSend.Unlock()
		err := e.sleep(ctx, wait)
		e.statSend.Lock()
		if err != nil {
			return
		}
	}
	st := contract.DeviceRuntimeStatus{Agents: e.AgentAuth(ctx), UptimeS: int64(e.now().Sub(e.startedAt).Seconds()), Warnings: e.DeviceWarnings()}
	st.Sync = e.syncStatus()
	if e.d.Hardware != nil {
		st.Hardware = e.d.Hardware()
	}
	if e.d.DiskFree != nil {
		st.DiskFreeBytes = e.d.DiskFree()
	}
	if e.d.Power != nil {
		st.Power = e.d.Power()
	}
	if e.d.Powers != nil {
		st.Powers = e.d.Powers()
	}
	if e.d.Restore != nil {
		st.Restore = e.d.Restore()
	}
	if e.d.GPU != nil {
		st.GPU = e.d.GPU()
	}
	if e.d.Ports != nil {
		st.Ports = e.d.Ports()
	}
	if e.d.KeptHere != nil {
		st.KeptHere = e.d.KeptHere()
	}
	sent := warningsKey(st.Warnings)
	e.partsStatus(&st)
	news, counts := syncKeys(st.Sync)
	if e.d.Offset != nil {
		if by, ok := e.d.Offset(); ok {
			onRouterClock(&st.Sync, by)
		}
	}
	st.Warnings = append(st.Warnings, loginWarnings(st.Agents, e.now())...)
	signIns := signInKey(st.Agents)
	fitReport(&st)
	if err := e.d.Router.Send(&contract.DeviceStatusMsg{Status: st}); err == nil {
		e.mu.Lock()
		e.lastStat = e.now()
		e.sentWarn, e.sentAuth, e.sentNews, e.sentCounts = sent, signIns, news, counts
		e.mu.Unlock()
	}
}

// syncOrder is the order in which the states of several namespaces count for the device (config.md §3).
var syncOrder = []contract.SyncState{contract.SyncPausedRootMissing, contract.SyncPaused, contract.SyncGuardPending, contract.SyncError,
	contract.SyncSyncing, contract.SyncIdle}

// syncStatus passes on what the file sync and the agents' state syncs say of themselves; only they know their state (D-680).
func (e *Engine) syncStatus() contract.DeviceSyncStatus {
	out := contract.DeviceSyncStatus{State: contract.SyncIdle, Namespaces: []contract.NamespaceSyncStatus{}, Guards: e.Guards()}
	if e.d.Syncer != nil {
		out.Namespaces = append(out.Namespaces, e.d.Syncer.Status()...)
	}
	out.Namespaces = append(out.Namespaces, e.AgentFiles()...)
	first := len(syncOrder) - 1
	for i := range out.Namespaces {
		ns := &out.Namespaces[i]
		up, down := e.movingBig(ns.Namespace)
		ns.State = withBig(ns.State, up+down) // its counts are the file sync's alone: the router compares them with appliedSeq
		if n := slices.Index(syncOrder, ns.State); n >= 0 {
			first = min(first, n)
		}
	}
	out.State = syncOrder[first]
	sort.Slice(out.Namespaces, func(i, j int) bool { return out.Namespaces[i].Namespace < out.Namespaces[j].Namespace })
	return out
}

// AgentFiles is what the agents' state syncs say of the agents' own files.
func (e *Engine) AgentFiles() []contract.NamespaceSyncStatus {
	out := []contract.NamespaceSyncStatus{}
	if e.noAgents() {
		return out
	}
	for _, a := range e.Agents() {
		if a.State != nil {
			out = append(out, a.State.Status()...)
		}
	}
	return out
}

func (e *Engine) movingBig(spaceID string) (up, down int) {
	if e.d.MovingBig == nil {
		return 0, 0
	}
	return e.d.MovingBig(spaceID)
}

// withBig is the state of a folder of which so many big files are on their way: it is not level. Nor is one of which nobody said so.
func withBig(st contract.SyncState, moving int) contract.SyncState {
	if st == "" || st == contract.SyncIdle && moving > 0 {
		return contract.SyncSyncing
	}
	return st
}

// Awake reports the laptop's presence claim.
func (e *Engine) Awake() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.awake
}

// SpaceStatus maps sync status to DaemonStatus spaces. One that the file sync does not know yet is being looked through. Big files
// on their way count with the others.
func (e *Engine) SpaceStatus() []contract.DaemonSpaceStatus {
	byNS := map[string]contract.NamespaceSyncStatus{}
	if e.d.Syncer != nil {
		for _, ns := range e.d.Syncer.Status() {
			byNS[ns.Namespace] = ns
		}
	}
	home, _ := e.d.Syncer.(contract.SyncerHome)
	copies, _ := e.d.Syncer.(contract.SyncerCopies)
	comes, _ := e.d.Syncer.(contract.SyncerComing)
	out := []contract.DaemonSpaceStatus{}
	for _, sp := range e.spaces() {
		ns := byNS[sp.SpaceID]
		up, down := e.movingBig(sp.SpaceID)
		out = append(out, contract.DaemonSpaceStatus{SpaceID: sp.SpaceID, Path: sp.Path, State: withBig(ns.State, up+down),
			PendingUploads: ns.PendingUploads + int64(up), PendingDownloads: ns.PendingDownloads + int64(down), LastSyncAt: ns.LastSyncAt, Waiting: ns.Waiting,
			LastError: ns.LastError, SyncDetails: ns.SyncDetails, Counting: ns.Counting && down == 0})
		if home != nil {
			out[len(out)-1].Stays = slices.DeleteFunc(home.AtHome(sp.SpaceID, ""), func(h contract.HomeFiles) bool {
				return h.Why == contract.HomeIgnored || h.Why == contract.HomeElsewhere // the owner chose it, or a warning names it
			})
		}
		if comes != nil {
			out[len(out)-1].Coming = comes.ComesNow(sp.SpaceID)
		}
		if copies != nil {
			out[len(out)-1].Copies = copies.Copies(sp.SpaceID)
		}
	}
	return out
}
