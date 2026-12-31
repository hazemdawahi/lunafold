package fakes

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ---------------------------------------------------------------------------------------------
// Syncer
// ---------------------------------------------------------------------------------------------

// Syncer is a contract.Syncer recorder. SetApplied moves AppliedSeq and wakes WaitApplied; Flush
// returns FlushSeqs[ns] (or FlushErr) and records its first paths; SetDownloaded and SetPending
// drive DownloadedBytes and PendingPaths. Set the exported values before use.
type Syncer struct {
	mu            sync.Mutex
	changed       chan struct{}
	started       bool
	Spaces        []contract.LocalSpace
	Profile       contract.PathProfile
	FlushSeqs     map[string]int64
	FlushErr      error
	StatusValue   []contract.NamespaceSyncStatus
	WarningsValue []contract.Warning
	GuardsValue   []contract.LocalGuard
	applied       map[string]int64
	downloaded    map[string]int64
	pending       map[string][]string
	unsent        map[string][]string
	databases     map[string][]contract.UnsentFile
	heads         map[string]int64
	flushed       []string
	// FlushFirst records the first paths of every Flush call, in call order.
	FlushFirst [][]string
	// RestFlushed records the namespaces of the FlushRest calls, in call order.
	RestFlushed []string
	guards      []contract.GuardResolvedMsg
	lockChanges []contract.LockChangedMsg
	paused      map[string]string
	rescans     []string
	seen        int
	// LeaseLost records the OnLeaseLost calls (Losses), settled the SettleLoss calls (Settles). left are the losses of an
	// earlier process (Leave).
	LeaseLost []contract.LostLease
	settled   []SettledLoss
	left      []contract.LostLease
	// Folders is what the five of a kept folder answer (keephere.go).
	Folders KeepRecord
}

var _ contract.Syncer = (*Syncer)(nil)

// NewSyncer returns a stopped recorder.
func NewSyncer() *Syncer {
	return &Syncer{changed: make(chan struct{}), FlushSeqs: map[string]int64{}, applied: map[string]int64{},
		downloaded: map[string]int64{}, pending: map[string][]string{}, unsent: map[string][]string{}, databases: map[string][]contract.UnsentFile{},
		heads: map[string]int64{}}
}

// Start records the spaces and profile.
func (s *Syncer) Start(_ context.Context, spaces []contract.LocalSpace, profile contract.PathProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return contract.NewError(contract.CodeInvalidState, "already started")
	}
	s.started, s.Spaces, s.Profile = true, spaces, profile
	return nil
}

// Started is the spaces of a file sync that runs; nil for one that does not.
func (s *Syncer) Started() []contract.LocalSpace {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		return nil
	}
	return append([]contract.LocalSpace{}, s.Spaces...)
}

// Stop stops the recorder.
func (s *Syncer) Stop(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = false
	return nil
}

// OnHead records the hint.
func (s *Syncer) OnHead(ns string, seq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.heads[ns] = max(s.heads[ns], seq)
}

// Use returns at once: this device has everything.
func (s *Syncer) Use(ctx context.Context, _, _ string) error { return ctx.Err() }

// Flush returns FlushSeqs[ns] and records first.
func (s *Syncer) Flush(_ context.Context, ns string, first ...string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushed = append(s.flushed, ns)
	s.FlushFirst = append(s.FlushFirst, append([]string{}, first...))
	return s.FlushSeqs[ns], s.FlushErr
}

// FlushRest records ns in RestFlushed and returns what Flush would.
func (s *Syncer) FlushRest(_ context.Context, ns string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.RestFlushed = append(s.RestFlushed, ns)
	return s.FlushSeqs[ns], s.FlushErr
}

// SetUnsent sets UnsentPaths(ns); PendingPaths(ns) names them too.
func (s *Syncer) SetUnsent(ns string, paths ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unsent[ns] = append([]string{}, paths...)
}

// UnsentPaths returns the SetUnsent value of ns, sorted.
func (s *Syncer) UnsentPaths(ns string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]string{}, s.unsent[ns]...)
	slices.Sort(out)
	return out
}

// SetPending sets PendingPaths(ns).
func (s *Syncer) SetPending(ns string, paths ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending[ns] = append([]string{}, paths...)
}

// PendingPaths returns the SetPending and SetUnsent values of ns, sorted.
func (s *Syncer) PendingPaths(ns string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append(append([]string{}, s.pending[ns]...), s.unsent[ns]...)
	slices.Sort(out)
	return slices.Compact(out)
}

// SetDatabases sets the databases of Unsent(ns), such as {Path: "shop/dev.db", Moving: true, Database: true}.
func (s *Syncer) SetDatabases(ns string, files ...contract.UnsentFile) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.databases[ns] = slices.Clone(files)
}

// Unsent returns PendingPaths(ns) as files, and the SetDatabases value of ns.
func (s *Syncer) Unsent(ns string) ([]contract.UnsentFile, bool) {
	var out []contract.UnsentFile
	for _, p := range s.PendingPaths(ns) {
		out = append(out, contract.UnsentFile{Path: p})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append(out, s.databases[ns]...), true
}

// SetDownloaded sets DownloadedBytes(ns).
func (s *Syncer) SetDownloaded(ns string, n int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.downloaded[ns] = n
}

// DownloadedBytes returns the SetDownloaded value of ns.
func (s *Syncer) DownloadedBytes(ns string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.downloaded[ns]
}

// Warnings returns WarningsValue.
func (s *Syncer) Warnings() []contract.Warning {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.WarningsValue
}

// Guards returns GuardsValue.
func (s *Syncer) Guards() []contract.LocalGuard {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.GuardsValue
}

// SetApplied sets AppliedSeq(ns) and wakes waiters.
func (s *Syncer) SetApplied(ns string, seq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.applied[ns] = seq
	close(s.changed)
	s.changed = make(chan struct{})
}

// WaitApplied waits until SetApplied reaches seq or ctx ends.
func (s *Syncer) WaitApplied(ctx context.Context, ns string, seq int64) error {
	for {
		s.mu.Lock()
		done, ch := s.applied[ns] >= seq, s.changed
		s.mu.Unlock()
		if done {
			return nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return contract.NewError(contract.CodeSyncTimeout, ctx.Err().Error())
		}
	}
}

// AppliedSeq returns the last SetApplied value.
func (s *Syncer) AppliedSeq(ns string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applied[ns]
}

// Status returns StatusValue.
func (s *Syncer) Status() []contract.NamespaceSyncStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.StatusValue
}

// OnGuardResolved records msg.
func (s *Syncer) OnGuardResolved(msg contract.GuardResolvedMsg) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.guards = append(s.guards, msg)
}

// OnLockChanged records msg.
func (s *Syncer) OnLockChanged(msg contract.LockChangedMsg) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lockChanges = append(s.lockChanges, msg)
}

// SettingsChanged does nothing.
func (s *Syncer) SettingsChanged() {}

// Pause records ns as paused with reason.
func (s *Syncer) Pause(ns, reason string, _ time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paused == nil {
		s.paused = map[string]string{}
	}
	s.paused[ns] = reason
}

// Resume clears a pause.
func (s *Syncer) Resume(ns string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.paused, ns)
}

// Paused returns the pause reason of ns ("" when not paused).
func (s *Syncer) Paused(ns string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.paused[ns]
}

// Rescan records the namespace.
// Seen counts how often a person saw the status; Saw says it.
func (s *Syncer) Seen() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen++
}

func (s *Syncer) Saw() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen
}

func (s *Syncer) Rescan(_ context.Context, ns string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rescans = append(s.rescans, ns)
	return nil
}

// Apply returns AppliedSeq(ns); tests move it with SetApplied.
func (s *Syncer) Apply(_ context.Context, ns string) (int64, error) {
	return s.AppliedSeq(ns), nil
}

// OnLeaseLost records the call.
func (s *Syncer) OnLeaseLost(l contract.LostLease) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.LeaseLost = append(s.LeaseLost, l)
}

// Leave adds a loss that an earlier process left.
func (s *Syncer) Leave(l contract.LostLease) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.left = append(s.left, l)
}

// OpenLosses are the left and the recorded losses that no SettleLoss has named yet.
func (s *Syncer) OpenLosses() []contract.LostLease {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []contract.LostLease
	for _, l := range append(slices.Clone(s.left), s.LeaseLost...) {
		same := func(o contract.LostLease) bool { return o.SessionID == l.SessionID && o.Epoch == l.Epoch }
		if len(s.settledLocked(l)) == 0 && !slices.ContainsFunc(out, same) {
			out = append(out, l)
		}
	}
	return out
}

// SettleLoss records the call.
func (s *Syncer) SettleLoss(sessionID string, epoch int64, kept bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settled = append(s.settled, SettledLoss{SessionID: sessionID, Epoch: epoch, Kept: kept})
}

// Settles are the SettleLoss calls so far.
func (s *Syncer) Settles() []SettledLoss {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.settled)
}

func (s *Syncer) settledLocked(l contract.LostLease) (kept []bool) {
	for _, c := range s.settled {
		if c.SessionID == l.SessionID && c.Epoch == l.Epoch {
			kept = append(kept, c.Kept)
		}
	}
	return kept
}

// Losses are the OnLeaseLost calls so far.
func (s *Syncer) Losses() []LeaseLostCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]LeaseLostCall, len(s.LeaseLost))
	for i, l := range s.LeaseLost {
		out[i] = LeaseLostCall{LostLease: l, Settled: s.settledLocked(l)}
	}
	return out
}

// LeaseLostCall is one recorded Syncer.OnLeaseLost call; Settled are the SettleLoss calls for its lease so far.
type LeaseLostCall struct {
	contract.LostLease
	Settled []bool
}

// SettledLoss is one recorded Syncer.SettleLoss call.
type SettledLoss struct {
	SessionID string
	Epoch     int64
	Kept      bool
}

// Heads returns the highest hinted seq per namespace.
func (s *Syncer) Heads() map[string]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]int64{}
	for k, v := range s.heads {
		out[k] = v
	}
	return out
}

// Recorded returns the flushed namespaces, guard and lock messages seen so far.
func (s *Syncer) Recorded() (flushed []string, guards []contract.GuardResolvedMsg, locks []contract.LockChangedMsg) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.flushed...), append([]contract.GuardResolvedMsg(nil), s.guards...),
		append([]contract.LockChangedMsg(nil), s.lockChanges...)
}

// ---------------------------------------------------------------------------------------------
// AgentStateSync
// ---------------------------------------------------------------------------------------------

// AgentCall is one recorded AgentStateSync call.
type AgentCall struct {
	Method     string
	SessionID  string
	Epoch      int64
	From       *contract.ResumeFrom
	LastHolder bool
	Scope      string
}

// AgentState is a contract.AgentStateSync recorder with canned answers. Stopped is closed when
// the ctx given to Start ends.
type AgentState struct {
	mu            sync.Mutex
	Regs          []contract.SessionRegistration
	FlushResults  map[string]contract.FlushResult
	Err           map[string]error // by method name
	StatusValue   []contract.NamespaceSyncStatus
	WarningsValue []contract.Warning
	calls         []AgentCall
	heads         map[string]int64
	stopped       chan struct{}
	Folders       KeepRecord // what InFolder answers
}

var _ contract.AgentStateSync = (*AgentState)(nil)

// NewAgentState returns an empty recorder.
func NewAgentState() *AgentState {
	return &AgentState{FlushResults: map[string]contract.FlushResult{}, Err: map[string]error{}, heads: map[string]int64{}}
}

func (a *AgentState) record(c AgentCall) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, c)
	return a.Err[c.Method]
}

// Start records the call; a second Start fails with invalid_state.
func (a *AgentState) Start(ctx context.Context, _ contract.AgentAdapter, _ contract.Tokenizer, _ contract.LeaseOracle, _ contract.EventSink) error {
	if err := a.record(AgentCall{Method: "Start"}); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopped != nil {
		return contract.NewError(contract.CodeInvalidState, "already started")
	}
	done := make(chan struct{})
	a.stopped = done
	go func() {
		<-ctx.Done()
		close(done)
	}()
	return nil
}

// Stopped is closed once the ctx given to Start ended; nil before Start.
func (a *AgentState) Stopped() <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopped == nil {
		return nil
	}
	return a.stopped
}

// Warnings returns WarningsValue.
func (a *AgentState) Warnings() []contract.Warning {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.WarningsValue
}

// Apply records the call and returns the highest hinted head of any namespace.
func (a *AgentState) Apply(context.Context) (int64, error) {
	err := a.record(AgentCall{Method: "Apply"})
	a.mu.Lock()
	defer a.mu.Unlock()
	var seq int64
	for _, h := range a.heads {
		seq = max(seq, h)
	}
	return seq, err
}

// Registrations returns Regs.
func (a *AgentState) Registrations(context.Context) ([]contract.SessionRegistration, error) {
	err := a.record(AgentCall{Method: "Registrations"})
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]contract.SessionRegistration(nil), a.Regs...), err
}

// SyncConfig records the call.
func (a *AgentState) SyncConfig(context.Context) error {
	return a.record(AgentCall{Method: "SyncConfig"})
}

// FlushSession returns FlushResults[sessionID].
func (a *AgentState) FlushSession(_ context.Context, sessionID string, epoch int64) (contract.FlushResult, error) {
	err := a.record(AgentCall{Method: "FlushSession", SessionID: sessionID, Epoch: epoch})
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.FlushResults[sessionID], err
}

// PrepareSession records the call.
func (a *AgentState) PrepareSession(_ context.Context, sessionID string, epoch int64, from contract.ResumeFrom, lastHolder bool) error {
	return a.record(AgentCall{Method: "PrepareSession", SessionID: sessionID, Epoch: epoch, From: &from, LastHolder: lastHolder})
}

// Upload records the call.
func (a *AgentState) Upload(_ context.Context, sessionID, scope string) error {
	return a.record(AgentCall{Method: "Upload", SessionID: sessionID, Scope: scope})
}

// OnStaleEpoch records the call.
func (a *AgentState) OnStaleEpoch(_ context.Context, sessionID string, currentEpoch int64) error {
	return a.record(AgentCall{Method: "OnStaleEpoch", SessionID: sessionID, Epoch: currentEpoch})
}

// OnHead records the hint.
func (a *AgentState) OnHead(ns string, seq int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.heads[ns] = max(a.heads[ns], seq)
}

// Status returns StatusValue.
func (a *AgentState) Status() []contract.NamespaceSyncStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.StatusValue
}

// Calls returns the recorded calls.
func (a *AgentState) Calls() []AgentCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]AgentCall(nil), a.calls...)
}

// ---------------------------------------------------------------------------------------------
// AgentAdapter
// ---------------------------------------------------------------------------------------------

// Adapter is a contract.AgentAdapter with canned answers. Spawn returns a new Process (recorded in
// Processes) unless SpawnFunc is set; Tail returns TailFunc's result or no events.
type Adapter struct {
	mu          sync.Mutex
	KindValue   string
	Caps        contract.AgentCaps
	ClientCaps  json.RawMessage
	SpawnFunc   func(ctx context.Context, opts contract.SpawnOptions) (contract.AgentProcess, error)
	Sessions    []contract.LocalSession
	Files       map[string]contract.SessionFiles
	States      map[string][]contract.StateFile
	Shared      []contract.StateFile
	TurnStates  map[string]contract.TurnState
	Titles      map[string]string
	Auth        contract.AgentAuthStatus
	TailFunc    func(r io.ReaderAt, size int64, cp contract.TailCheckpoint) (contract.TailResult, error)
	Installer   contract.HookInstaller
	Spawned     []contract.SpawnOptions
	Processes   []*Process
	nextPID     int
	ProjectDirs map[string]string
	// FolderTrustFunc answers FolderTrust; nil lists nothing (agents.md §3.9).
	FolderTrustFunc func(ctx context.Context, cwdAbs string) (contract.FolderTrust, error)
	// Instructions are what FolderTrust lists besides for a session picked for Auto mode.
	Instructions []contract.TrustItem
	// Modes are the SessionMode answers by session id.
	Modes map[string]string
	// SignInFunc answers SignIn; nil gives the agent a login, which Auth then shows (agents.md §3.10).
	SignInFunc func(ctx context.Context, ifNeeded bool, stdin io.Reader, stdout, stderr io.Writer) (contract.AgentAuthStatus, error)
}

var (
	_ contract.AgentAdapter = (*Adapter)(nil)
	_ contract.AgentSignIn  = (*Adapter)(nil)
)

// NewAdapter returns a Claude-like adapter with every capability.
func NewAdapter() *Adapter {
	caps, _ := contract.Marshal(contract.NewAcpInitializeParams("0.0.0").ClientCapabilities)
	return &Adapter{KindValue: "claude", ClientCaps: caps, Files: map[string]contract.SessionFiles{},
		States: map[string][]contract.StateFile{}, TurnStates: map[string]contract.TurnState{}, Titles: map[string]string{},
		ProjectDirs: map[string]string{}, Modes: map[string]string{}, nextPID: 1000, Installer: NewHookInstaller(),
		Caps: contract.AgentCaps{ACPResume: true, ACPLoad: true, ACPList: true, ElicitationForm: true, TUIHooks: true, BuiltInContinuation: true}}
}

// HookInstaller is a contract.HookInstaller recorder (the default of NewAdapter().Installer).
type HookInstaller struct {
	mu         sync.Mutex
	Installed  string // executable of the last Install; "" after Uninstall
	Err        error
	CheckValue []contract.DoctorCheck
}

var _ contract.HookInstaller = (*HookInstaller)(nil)

// NewHookInstaller returns an installer with nothing installed.
func NewHookInstaller() *HookInstaller { return &HookInstaller{} }

// Install records executable.
func (h *HookInstaller) Install(_ context.Context, executable string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Err == nil {
		h.Installed = executable
	}
	return h.Err
}

// Uninstall clears the record.
func (h *HookInstaller) Uninstall(context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Err == nil {
		h.Installed = ""
	}
	return h.Err
}

// Check returns CheckValue.
func (h *HookInstaller) Check(context.Context) ([]contract.DoctorCheck, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.CheckValue, h.Err
}

// HookHandler is a contract.HookHandler returning Replies[event] (default: exit 0, no output).
type HookHandler struct {
	mu      sync.Mutex
	Replies map[string]contract.HookReply
	Calls   []string
}

var _ contract.HookHandler = (*HookHandler)(nil)

// Handle records the event and returns its reply.
func (h *HookHandler) Handle(_ context.Context, event string, _ json.RawMessage) (contract.HookReply, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.Calls = append(h.Calls, event)
	return h.Replies[event], nil
}

// LeaseRequester is a contract.LeaseRequester granting Grant (or failing with Err).
type LeaseRequester struct {
	mu       sync.Mutex
	Grant    contract.Lease
	Stored   *contract.TranscriptRef // what AskLease says is stored
	Err      error
	Requests []string // "<sessionId>:<reason>"
	Released []string // session ids
}

var _ contract.LeaseRequester = (*LeaseRequester)(nil)

// RequestLease records the request and returns Grant with the session id filled in.
func (l *LeaseRequester) RequestLease(_ context.Context, sessionID string, kind contract.RunnerKind, reason string) (contract.Lease, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Requests = append(l.Requests, sessionID+":"+reason)
	g := l.Grant
	g.SessionID, g.Kind = sessionID, kind
	return g, l.Err
}

// AskLease is RequestLease with Stored.
func (l *LeaseRequester) AskLease(ctx context.Context, sessionID string, kind contract.RunnerKind, reason string, _ bool) (contract.LeaseRequestResult, error) {
	g, err := l.RequestLease(ctx, sessionID, kind, reason)
	return contract.LeaseRequestResult{Lease: g, Transcript: l.Stored}, err
}

// ReleaseLease records the release.
func (l *LeaseRequester) ReleaseLease(_ context.Context, sessionID string, _ int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Released = append(l.Released, sessionID)
	return nil
}

// PermissionRelay is a contract.PermissionRelay answering Outcome (default: {"outcome":"cancelled"}).
type PermissionRelay struct {
	mu       sync.Mutex
	Outcome  contract.AcpRequestPermissionOutcome
	Asked    []string // session ids
	Resolved []string // "<toolCallId>:<by>"
}

var _ contract.PermissionRelay = (*PermissionRelay)(nil)

// Ask records the session and returns Outcome.
func (p *PermissionRelay) Ask(_ context.Context, sessionID string, _ int64, _ contract.AcpToolCallUpdate, _ []contract.AcpPermissionOption) (contract.AcpRequestPermissionOutcome, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Asked = append(p.Asked, sessionID)
	if p.Outcome != nil {
		return p.Outcome, nil
	}
	return contract.AcpRequestPermissionOutcome(`{"outcome":"cancelled"}`), nil
}

// Resolve records a terminal-side answer.
func (p *PermissionRelay) Resolve(_, toolCallID, by string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Resolved = append(p.Resolved, toolCallID+":"+by)
	return nil
}

func (a *Adapter) Kind() string                        { return a.KindValue }
func (a *Adapter) Capabilities() contract.AgentCaps    { return a.Caps }
func (a *Adapter) ClientCapabilities() json.RawMessage { return a.ClientCaps }
func (a *Adapter) Hooks() contract.HookInstaller       { return a.Installer }

// ContinuationEnv returns the agents.md §3.7 variables.
func (a *Adapter) ContinuationEnv() []string {
	return []string{"CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1", "CLAUDE_CODE_RESUME_SHOWS_CUT_OFF_CALLS=1"}
}

// ContinuationPrompt returns a fixed prompt (the real text is handoff.md §11).
func (a *Adapter) ContinuationPrompt(context.Context, string, contract.Continuation) string {
	return "Continue."
}

// Spawn records opts and returns a new Process.
func (a *Adapter) Spawn(ctx context.Context, opts contract.SpawnOptions) (contract.AgentProcess, error) {
	a.mu.Lock()
	a.Spawned = append(a.Spawned, opts)
	f := a.SpawnFunc
	a.mu.Unlock()
	if f != nil {
		return f(ctx, opts)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nextPID++
	p := NewProcess(a.nextPID)
	a.Processes = append(a.Processes, p)
	return p, nil
}

// ListLocal returns Sessions.
func (a *Adapter) ListLocal(context.Context) ([]contract.LocalSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]contract.LocalSession(nil), a.Sessions...), nil
}

// Locate returns Files[sessionID] or not_found.
func (a *Adapter) Locate(_ context.Context, sessionID string) (contract.SessionFiles, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, ok := a.Files[sessionID]
	if !ok {
		return f, contract.NewError(contract.CodeNotFound, sessionID)
	}
	return f, nil
}

// StateMap returns States[sessionID].
func (a *Adapter) StateMap(_ context.Context, sessionID string) ([]contract.StateFile, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.States[sessionID], nil
}

// SharedAndConfigMap returns Shared.
func (a *Adapter) SharedAndConfigMap(context.Context, []contract.LocalSpace) ([]contract.StateFile, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Shared, nil
}

// Sanitize returns the data unchanged.
func (a *Adapter) Sanitize(_ string, data []byte) ([]byte, []contract.Redaction, error) {
	return data, nil, nil
}

// ProjectDirName returns ProjectDirs[cwdAbs] or the cwd with "/" replaced by "-".
func (a *Adapter) ProjectDirName(cwdAbs string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if d, ok := a.ProjectDirs[cwdAbs]; ok {
		return d
	}
	out := []byte(cwdAbs)
	for i, c := range out {
		if c == '/' || c == '.' {
			out[i] = '-'
		}
	}
	return string(out)
}

// Tail returns TailFunc's result, or no events and the end of the file.
func (a *Adapter) Tail(r io.ReaderAt, size int64, cp contract.TailCheckpoint) (contract.TailResult, error) {
	if a.TailFunc != nil {
		return a.TailFunc(r, size, cp)
	}
	cp.Offset = size
	return contract.TailResult{Checkpoint: cp}, nil
}

// TurnState returns TurnStates[sessionID] (unknown when missing).
func (a *Adapter) TurnState(_ context.Context, sessionID string) (contract.TurnState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s, ok := a.TurnStates[sessionID]; ok {
		return s, nil
	}
	return contract.TurnUnknown, nil
}

// Title returns Titles[sessionID].
func (a *Adapter) Title(_ context.Context, sessionID string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Titles[sessionID], nil
}

// AuthStatus returns Auth.
func (a *Adapter) AuthStatus(context.Context) (contract.AgentAuthStatus, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Auth, nil
}

// SignIn returns SignInFunc's result; without one the agent has a login of its own from then on.
func (a *Adapter) SignIn(ctx context.Context, ifNeeded bool, stdin io.Reader, stdout, stderr io.Writer) (contract.AgentAuthStatus, error) {
	a.mu.Lock()
	fn := a.SignInFunc
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, ifNeeded, stdin, stdout, stderr)
	}
	return a.setLogin(contract.AuthSubscription, "claude.ai"), nil
}

// SignOut takes the agent's login away.
func (a *Adapter) SignOut(context.Context, io.Reader, io.Writer, io.Writer) error {
	a.setLogin(contract.AuthNone, "none")
	return nil
}

// setLogin makes Auth say kind and method (race-free while the engine runs).
func (a *Adapter) setLogin(kind contract.AuthKind, method string) contract.AgentAuthStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Auth.Agent, a.Auth.Kind, a.Auth.Method, a.Auth.OK = a.KindValue, kind, &method, kind != contract.AuthNone
	return a.Auth
}

// TUIResumeArgv returns claude -r <id> [prompt].
func (a *Adapter) TUIResumeArgv(sessionID, prompt string) []string {
	argv := []string{"claude", "-r", sessionID}
	if prompt != "" {
		argv = append(argv, prompt)
	}
	return argv
}

// SessionMeta is a `_meta` that names only the pick it opens the agent for.
func (a *Adapter) SessionMeta(picked string) json.RawMessage {
	raw, _ := contract.Marshal(map[string]any{"fake": true, "picked": picked})
	return raw
}

// SessionMode returns Modes[sessionID].
func (a *Adapter) SessionMode(_ context.Context, sessionID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Modes[sessionID]
}

// SetMode makes SessionMode answer mode for a session (race-free while the engine runs).
func (a *Adapter) SetMode(sessionID, mode string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Modes[sessionID] = mode
}

// FolderTrust returns FolderTrustFunc's result, and for the pick of Auto mode Instructions too; without either the folder
// lists nothing.
func (a *Adapter) FolderTrust(ctx context.Context, _, cwdAbs, picked string) (contract.FolderTrust, error) {
	a.mu.Lock()
	fn, more := a.FolderTrustFunc, a.Instructions
	a.mu.Unlock()
	ft := contract.NewFolderTrust(nil, false)
	if fn != nil {
		var err error
		if ft, err = fn(ctx, cwdAbs); err != nil {
			return ft, err
		}
	}
	if picked == "auto" {
		ft = contract.NewFolderTrust(append(slices.Clone(ft.Items), more...), ft.AgentTrusted)
	}
	return ft, nil
}

// SetFolderTrust makes FolderTrust return ft (race-free while the engine runs).
func (a *Adapter) SetFolderTrust(ft contract.FolderTrust) {
	a.mu.Lock()
	a.FolderTrustFunc = func(context.Context, string) (contract.FolderTrust, error) { return ft, nil }
	a.mu.Unlock()
}
