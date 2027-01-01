package node

import (
	"context"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hardware"
)

const (
	// helloAuthTimeout bounds how long a hello waits for the agent auth check; the check itself goes on (D-357).
	helloAuthTimeout = 5 * time.Second
	// devicesRefresh is how long the device-name cache (guard texts, banners) is trusted.
	devicesRefresh = time.Minute
	// syncStopTimeout bounds Syncer.Stop at shutdown.
	syncStopTimeout = 10 * time.Second
	// moveReleaseBudget bounds the releases of the sessions in moved space folders (revokeDeadlineMs),
	// moveFlushTimeout the commit of what is left there (handoffSyncStallMs), D-337.
	moveReleaseBudget = time.Duration(contract.RevokeDeadlineMs) * time.Millisecond
	moveFlushTimeout  = time.Duration(contract.HandoffSyncStallMs) * time.Millisecond
)

// Run serves until ctx ends (nil) or the router stops this device for good (*wsclient.StopError): then
// every session here ends first, while the lease clock and the file sync still run (D-406).
func (n *Node) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	runs := []func(context.Context){n.Leases.Run, n.Events.Run, n.Engine.Run}
	if n.keeps != nil {
		runs = append(runs, n.keeps.run)
	}
	for _, run := range runs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run(ctx)
		}()
	}
	go n.readHardware(ctx) // nothing waits for it, a stop neither
	err := n.WS.Run(ctx)
	if err != nil {
		n.Engine.RefreshStatus() // whoever watches the status hears it now
		n.Engine.StopForGood()
	}
	cancel()
	wg.Wait()
	n.stopSync()
	if c, ok := n.Hooks.(interface{ Close() error }); ok {
		_ = c.Close()
	}
	return err
}

// readHardware finds out once what this device is made of, and says it (stream.md §7.6, D-610).
func (n *Node) readHardware(ctx context.Context) {
	h := hardware.Read(ctx, hardware.Options{Folder: n.diskFolder()})
	if !reflect.DeepEqual(h, contract.Hardware{}) {
		n.hardware.Store(&h)
		n.Engine.RefreshStatus()
	}
}

// diskFolder is a folder on the disk of the linked one; "" when no disk answers. On a machine the linked one comes with the
// first sync, and until then its data folder stands for it.
func (n *Node) diskFolder() string {
	for _, sp := range n.cfg.Spaces() {
		if hardware.FreeDisk(sp.Path) != nil {
			return sp.Path
		}
	}
	return n.cfg.DataDir
}

// StartSync starts A1's Syncer and A2's AgentStateSync (laptop: at start; machine: after the first
// welcome). Both keep working until Run returns. A machine without sessions of our own has nothing of an agent
// (machine.md §1.10): there no agent's state sync ever starts, also not that of one that AddAgent brings later.
func (n *Node) StartSync(ctx context.Context) error {
	n.syncMu.Lock()
	defer n.syncMu.Unlock()
	n.mu.Lock()
	if n.syncing {
		n.mu.Unlock()
		return nil
	}
	n.syncing = true
	actx, stop := context.WithCancel(ctx)
	n.agentStop = stop
	n.mu.Unlock()
	spaces, profile := n.syncSpaces(), n.Profile()
	if err := n.Syncer.Start(ctx, spaces, profile); err != nil {
		return wrap("file sync", err)
	}
	n.mu.Lock()
	n.syncRoots = rootsOf(spaces, profile)
	n.mu.Unlock()
	n.startData()
	n.Engine.SyncStarted()
	if n.cfg.BackgroundOnly && n.cfg.Role == contract.DeviceMachine {
		return nil
	}
	// Start returns at once (its loop runs until actx ends).
	if err := n.Agent.Start(actx, n.Adapter, n.Tokenizer, n.Leases, n.Events); err != nil {
		n.log.Error("agent state sync did not start", "code", string(contract.CodeOf(err)))
	}
	n.syncCtx = actx
	for _, a := range n.more {
		n.startAgentLocked(a)
	}
	return nil
}

// syncSpaces are the spaces A1 materializes.
func (n *Node) syncSpaces() []contract.LocalSpace {
	if n.cfg.SyncSpaces != nil {
		return n.cfg.SyncSpaces()
	}
	return n.cfg.Spaces()
}

// rootsOf are the space roots Syncer.Start syncs: a space's path, or its path in profile.
func rootsOf(spaces []contract.LocalSpace, profile contract.PathProfile) map[string]string {
	roots := make(map[string]string, len(spaces))
	for _, sp := range spaces {
		roots[sp.SpaceID] = sp.Path
		if p := profile.Spaces[sp.SpaceID]; p != "" {
			roots[sp.SpaceID] = p
		}
	}
	return roots
}

// stopSync stops A1 and ends A2's loop, waiting until its last pass saved its state.
func (n *Node) stopSync() {
	n.syncMu.Lock()
	defer n.syncMu.Unlock()
	n.mu.Lock()
	on, stopAgent := n.syncing, n.agentStop
	n.syncing, n.agentStop = false, nil
	n.mu.Unlock()
	if !on {
		return
	}
	if stopAgent != nil {
		stopAgent()
	}
	ctx, cancel := context.WithTimeout(context.Background(), syncStopTimeout)
	defer cancel()
	n.StopData(ctx)
	if err := n.Syncer.Stop(ctx); err != nil {
		n.log.Warn("file sync did not stop cleanly", "code", string(contract.CodeOf(err)))
	}
	n.syncCtx = nil
	n.awaitStopped(ctx, n.Agent)
	for _, a := range n.more {
		n.stopAgent(ctx, a)
	}
}

// HasWholeFolder reports whether this server has the owner's yes to the whole folder (whole-folder.md §2).
func (n *Node) HasWholeFolder() bool { return n.wholeFolder.Load() }

// Welcomed is closed after the first accepted welcome; on a server, after the first one that says the owner's yes.
func (n *Node) Welcomed() <-chan struct{} { return n.welcomed }

// hello builds the hello of each connection (stream.md §5).
func (n *Node) hello(ctx context.Context) (*contract.DeviceHelloMsg, error) {
	actx, cancel := context.WithTimeout(ctx, helloAuthTimeout)
	agents := n.Engine.AgentAuth(actx)
	cancel()
	// A computer merges the setup of the others, and every device reads the lists of each (state.md §13.7, D-875).
	// It stands first: a router from before D-995 keeps the first 16 and drops the rest without a word.
	caps := append([]contract.Capability{contract.CapabilitySetupSync}, n.cfg.Capabilities...)
	h := &contract.DeviceHelloMsg{InstanceID: n.instance, BootID: BootID(n.cfg.Role), Role: n.cfg.Role, AppVersion: n.cfg.Version, OS: contract.HostOS(), Arch: hostArch(),
		Agents: agents, Paths: n.Profile(), PathMode: n.PathMode(), Capabilities: n.cfg.Sleeping.Capabilities(caps), Held: n.Leases.HeldForHello(), Heads: n.heads()}
	if n.cfg.Setup != nil {
		h.Setup = n.cfg.Setup()
	}
	if n.cfg.SealKey != nil {
		h.SealKey = n.cfg.SealKey()
	}
	if n.cfg.ValuesApart != nil {
		actx, cancel := context.WithTimeout(ctx, helloAuthTimeout)
		h.ValuesApart = n.cfg.ValuesApart(actx)
		cancel()
	}
	if n.keeps != nil {
		n.keeps.hello()
	}
	n.mu.Lock()
	n.helloAt = n.clockNow().Round(0)
	n.mu.Unlock()
	return h, nil
}

// heads are the applied seqs of every namespace this device syncs.
func (n *Node) heads() contract.SeqMap {
	out := contract.SeqMap{}
	for _, ns := range n.Syncer.Status() {
		out[ns.Namespace] = ns.AppliedSeq
	}
	for _, ns := range n.Engine.AgentFiles() {
		out[ns.Namespace] = ns.AppliedSeq
	}
	return out
}

func (n *Node) onWelcome(ctx context.Context, w contract.DeviceWelcomeMsg) {
	if n.cfg.AcceptWelcome != nil && !n.cfg.AcceptWelcome(w) {
		n.log.Info("welcome not accepted; reconnecting")
		n.WS.Reconnect()
		return
	}
	n.mu.Lock()
	n.deviceID, n.deployment = w.DeviceID, w.DeploymentID
	n.settings, n.caps, n.hasSet = w.Settings, w.Caps, true
	clock := time.UnixMilli(w.ServerTime).Sub(n.helloAt)
	n.clock = &clock
	n.mu.Unlock()
	n.applyOwner(w.DeploymentID, w.Owner)
	n.wholeFolder.Store(w.WholeFolder)
	if n.cfg.Role == contract.DeviceMachine && !w.WholeFolder {
		// It says how it is, and nothing else happens here: no file, no value and no command, until a welcome says the yes.
		n.log.Info("this server waits for the owner's yes to the whole folder")
		n.Engine.OnWelcome(ctx, w)
		return
	}
	if n.keeps != nil && w.Kept != nil { // before anything goes out on this connection
		n.keeps.welcome(ctx, *w.Kept)
	}
	if n.cfg.Data != nil {
		n.cfg.Data.Welcome(w)
	}
	n.Redactor.SetSpaces(n.cfg.Spaces())
	n.Engine.OnWelcome(ctx, w)
	if n.cfg.OnSettings != nil {
		n.cfg.OnSettings(w.Settings, w.Caps)
	}
	n.wantAgents(w.Settings, false)
	n.welcOnce.Do(func() { close(n.welcomed) })
	go n.refreshDevices(context.WithoutCancel(ctx))
}

func (n *Node) onSettingsChanged(_ context.Context, msg contract.Message) (any, error) {
	m, ok := msg.(*contract.SettingsChangedMsg)
	if !ok {
		return nil, contract.NewError(contract.CodeInvalidMessage, "unexpected message shape")
	}
	n.mu.Lock()
	n.settings, n.caps, n.hasSet = m.Settings, m.Caps, true
	deployment := n.deployment
	n.mu.Unlock()
	n.applyOwner(deployment, m.Owner)
	if n.cfg.OnSettings != nil {
		n.cfg.OnSettings(m.Settings, m.Caps)
	}
	n.wantAgents(m.Settings, true)
	n.Syncer.SettingsChanged() // with a raised limit, what was refused goes up now
	return nil, nil
}

// applyOwner checks the owner's passkeys and yes of a welcome or a settings.changed before the engine handles anything
// the router sent after it (stream.md §5): a grant or a session.set_mode finds the new yes, and no session stays in
// the modes of one that ended.
func (n *Node) applyOwner(deployment string, p *contract.OwnerProof) {
	if n.owner.Apply(deployment, p) {
		n.log.Info("the owner's yes ended: the sessions leave Auto mode and Bypass permissions")
		n.Engine.EndYes()
	}
}

// covers and yesUnknown are engine.Deps.Covers and YesUnknown.
func (n *Node) covers(mode string) bool {
	return n.takesOwnerMode(mode) && n.owner.Covers(n.Adapter.Kind(), mode)
}

func (n *Node) yesUnknown(mode string) bool {
	return n.takesOwnerMode(mode) && n.owner.Unknown()
}

func (n *Node) takesOwnerMode(mode string) bool {
	return n.cfg.OwnerModes != nil && slices.Contains(n.cfg.OwnerModes(), mode)
}

// Settings are the deployment settings from the last welcome or settings.changed.
func (n *Node) Settings() contract.Settings {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.settings
}

// Caps are the plan caps from the last welcome or settings.changed.
func (n *Node) Caps() contract.Caps {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.caps
}

// Profile is this device's current path profile.
func (n *Node) Profile() contract.PathProfile {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.profile
}

// SetProfile replaces the path profile (machine mirror paths); the next hello carries it.
func (n *Node) SetProfile(p contract.PathProfile) error {
	if err := n.Tokenizer.SetProfile(p); err != nil {
		return err
	}
	n.mu.Lock()
	n.profile = p
	n.mu.Unlock()
	return nil
}

// PathMode is the machine's path mode in hello (nil on laptops).
func (n *Node) PathMode() *contract.PathMode {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.pathMode
}

// SetPathMode replaces the machine's path mode; the next hello carries it.
func (n *Node) SetPathMode(m *contract.PathMode) {
	n.mu.Lock()
	n.pathMode = m
	n.mu.Unlock()
}

// RestartSync moves A1's Syncer to the current spaces and to profile, the machine's new path
// profile (space folders that moved, stream.md §4.1, D-337), and puts profile and mode into effect.
// Before the old folders are left, with the old profile still in effect, the sessions this device
// runs in a space whose folder moved or that is gone are released as at a handoff (their agents
// stop, what they wrote and their transcripts are committed; a session still being created there
// is waited for and released too), and every change still pending in those spaces is committed. A
// transcript laid out for an old folder is not used again: A2 materializes the committed one for
// the new folder at the session's next grant. The Syncer then starts again: a moved
// space is materialized in its new folder from the index, a space whose folder stays goes on with
// its pending work. After an error file sync is not running, and the caller must not go on as if it
// were.
func (n *Node) RestartSync(ctx context.Context, profile contract.PathProfile, mode *contract.PathMode) error {
	n.syncMu.Lock()
	defer n.syncMu.Unlock()
	n.mu.Lock()
	on, before := n.syncing, n.syncRoots
	n.mu.Unlock()
	spaces := n.syncSpaces()
	after := rootsOf(spaces, profile)
	var moved []string
	for id, root := range before {
		if after[id] != root {
			moved = append(moved, id)
		}
	}
	slices.Sort(moved)
	if on && len(moved) > 0 {
		n.Engine.ReleaseSpaces(moved, contract.ContinuationAgentRestarted, moveReleaseBudget)
		fctx, cancel := context.WithTimeout(ctx, moveFlushTimeout)
		for _, id := range moved {
			if _, err := n.Syncer.Flush(fctx, id); err != nil {
				n.log.Error("changes left in a space folder that moved were not committed", "spaceId", id,
					"code", string(contract.CodeOf(err)), "pendingPaths", len(n.Syncer.PendingPaths(id)))
			}
		}
		cancel()
	}
	if err := n.SetProfile(profile); err != nil {
		return wrap("path profile", err)
	}
	n.SetPathMode(mode)
	if !on {
		return nil
	}
	sctx, cancel := context.WithTimeout(ctx, syncStopTimeout)
	n.StopData(sctx) // with the folders that it has open
	err := n.Syncer.Stop(sctx)
	cancel()
	if err != nil {
		return wrap("file sync", err)
	}
	if err := n.Syncer.Start(ctx, spaces, profile); err != nil {
		return wrap("file sync", err)
	}
	n.mu.Lock()
	n.syncRoots = after
	n.mu.Unlock()
	n.startData()
	n.Engine.SyncStarted()
	return nil
}

// Offset is the router's time less this computer's wall clock, from the last welcome; false before the first one. The wall
// clock is that of before the hello left, so an answer that took long makes the router's time later, never earlier: an
// order for a server is then too late, and never carried out too late (power.md §10.2).
func (n *Node) Offset() (time.Duration, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.clock == nil {
		return 0, false
	}
	return *n.clock, true
}

// DeviceID is the id from the last welcome, else the configured one.
func (n *Node) DeviceID() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.deviceID
}

// DeviceName is a device's display name for guard texts ("" when unknown). While there are no sessions of our own, one that
// is on no list yet, such as a computer that was added a moment ago, is asked for first, for at most hookFastPathMs. With
// them a hook has only that long in all, and one that answers late lets its prompt through.
func (n *Node) DeviceName(id string) string {
	n.mu.Lock()
	d, ok := n.names[id]
	stale := n.clockNow().Sub(n.namesAt) > devicesRefresh
	n.mu.Unlock()
	waits := !ok && n.cfg.BackgroundOnly
	if !stale && !waits {
		return d.Name
	}
	asked := n.askDevices()
	if !waits {
		return d.Name
	}
	select {
	case <-asked:
	case <-time.After(contract.HookFastPathMs * time.Millisecond):
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.names[id].Name
}

// askDevices asks for the device list in the background, at most once a second. What it returns is closed at the end of
// the last question.
func (n *Node) askDevices() <-chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	if now := n.clockNow(); n.asked == nil || now.Sub(n.askedAt) >= time.Second {
		asked := make(chan struct{})
		n.asked, n.askedAt = asked, now
		go func() {
			defer close(asked)
			n.refreshDevices(context.Background())
		}()
	}
	return n.asked
}

func (n *Node) clockNow() time.Time { return n.cfg.Clock.Now() }

func (n *Node) refreshDevices(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	devs, err := n.API.Devices(ctx)
	if err != nil {
		n.log.Info("device list unavailable", "code", string(contract.CodeOf(err)))
		return
	}
	m := make(map[string]contract.Device, len(devs))
	for _, d := range devs {
		m[d.DeviceID] = d
	}
	n.mu.Lock()
	n.names, n.namesAt = m, n.clockNow()
	n.mu.Unlock()
}

// Devices returns the cached device list, refreshing it when stale.
func (n *Node) Devices(ctx context.Context) []contract.Device {
	n.mu.Lock()
	stale := n.names == nil || n.clockNow().Sub(n.namesAt) > devicesRefresh
	n.mu.Unlock()
	if stale {
		n.refreshDevices(ctx)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]contract.Device, 0, len(n.names))
	for _, d := range n.names {
		out = append(out, d)
	}
	return out
}

// holderOf names the other device that has a session now (wrapper lease_lost banner, D-454): the one
// that runs it, or with none running it the cloud machine when the session's place is there. Kind ""
// when no other device has it, or when the router cannot be asked.
func (n *Node) holderOf(ctx context.Context, sid string) (contract.DeviceKind, string) {
	sessions, err := n.API.ListSessions(ctx)
	if err != nil {
		return "", ""
	}
	for _, s := range sessions {
		if s.SessionID != sid {
			continue
		}
		devices, has := n.Devices(ctx), ""
		if s.RunnerDeviceID != nil {
			has = *s.RunnerDeviceID
		} else if s.Where == contract.WhereCloud {
			has = theMachine(devices)
		}
		for _, d := range devices {
			if d.DeviceID == has && has != n.DeviceID() {
				return d.Kind, d.Name
			}
		}
	}
	return "", ""
}

// theMachine is the id of the server that runs the sessions (modes.md §8): the oldest one that ever connected. A copy of
// it that enrolled later (D-403) is not. "" with no server.
func theMachine(devices []contract.Device) string {
	var m *contract.Device
	for i := range devices {
		d := &devices[i]
		if d.Kind != contract.DeviceMachine || d.RevokedAt != nil {
			continue
		}
		if m == nil || (d.LastSeenAt != nil) != (m.LastSeenAt != nil) && d.LastSeenAt != nil ||
			(d.LastSeenAt != nil) == (m.LastSeenAt != nil) && d.CreatedAt < m.CreatedAt {
			m = d
		}
	}
	if m == nil {
		return ""
	}
	return m.DeviceID
}

// registration is this device's registration of a session (A2's hook handler).
func (n *Node) registration(ctx context.Context, sid string) (*contract.SessionRegistration, error) {
	regs, err := n.Agent.Registrations(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range regs {
		if r.SessionID == sid {
			return &r, nil
		}
	}
	return nil, nil
}

// onTUIAuthFailed marks the agent's auth as failed after a terminal turn failed (CR-18).
func (n *Node) onTUIAuthFailed(string) { n.Engine.MarkAuthFailed() }

// Status is GET /v1/status of the control socket (config.md §3).
func (n *Node) Status() contract.DaemonStatus {
	ws := n.WS.Status()
	st := contract.DaemonStatus{Version: n.cfg.Version, DeviceID: n.DeviceID(), Awake: n.Engine.Awake(),
		Router: contract.DaemonRouterStatus{Connected: n.WS.State() == contract.ConnReady, LastError: ws.LastError, Stopped: ws.Stopped != ""},
		Spaces: n.Engine.SpaceStatus(), Leases: n.Leases.Status(), Guards: n.Engine.Guards(), Warnings: n.Engine.DeviceWarnings(),
		AgentFiles: n.Engine.AgentFiles()}
	if ws.LastConnectedAt != nil {
		ms := ws.LastConnectedAt.UnixMilli()
		st.Router.LastConnectedAt = &ms
	}
	if n.cfg.Unsigned != nil {
		st.Unsigned = n.cfg.Unsigned()
	}
	n.mu.Lock()
	if n.hasSet {
		m := n.settings.Mode
		st.Mode = &m
	}
	n.mu.Unlock()
	if st.Leases == nil {
		st.Leases = []contract.DaemonLease{}
	}
	return st
}
