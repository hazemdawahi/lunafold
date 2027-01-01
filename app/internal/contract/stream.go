package contract

import (
	"encoding/json"
	"strings"
)

// Types of contracts/schema/stream.json (stream.md): shared shapes and WebSocket messages.

// ACP payloads, relayed unchanged (vendored ACP schema v1.39.0).
type (
	AcpContentBlock              = json.RawMessage
	AcpSessionUpdate             = json.RawMessage
	AcpToolCallUpdate            = json.RawMessage
	AcpPermissionOption          = json.RawMessage
	AcpRequestPermissionOutcome  = json.RawMessage
	AcpCreateElicitationResponse = json.RawMessage
	AcpElicitationSchema         = json.RawMessage
	AcpSessionModeState          = json.RawMessage
	AcpAvailableCommand          = json.RawMessage
	AcpSessionConfigOption       = json.RawMessage
)

// PromptContentBlock is an ACP ContentBlock limited to text blocks and image blocks offloaded to a
// blob (`data: ""`, `uri: lunafold-blob:<sha256>`), stream.md §7.3.
type PromptContentBlock = json.RawMessage

// TextBlock returns a text prompt block.
func TextBlock(text string) PromptContentBlock {
	b, _ := Marshal(struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{"text", text})
	return b
}

// ImageBlobBlock returns an image prompt block whose bytes are the blob sha256.
func ImageBlobBlock(sha256, mimeType string) PromptContentBlock {
	b, _ := Marshal(struct {
		Type     string `json:"type"`
		Data     string `json:"data"`
		MimeType string `json:"mimeType"`
		URI      string `json:"uri"`
	}{"image", "", mimeType, BlobURIScheme + sha256})
	return b
}

// Envelope is the header of request messages: they carry an id and are answered with an ack or an
// error frame (stream.md §2).
type Envelope struct {
	V    int    `json:"v"`
	Type string `json:"type"`
	// ID is unique per connection and sender.
	ID string `json:"id"`
	TS int64  `json:"ts"`
}

// Header is the envelope of messages that never carry an id (acks, errors, pushes).
type Header struct {
	V    int    `json:"v"`
	Type string `json:"type"`
	TS   int64  `json:"ts"`
}

// SessionState (stream.json SessionState, modes.md §3).
type SessionState string

const (
	StateIdle               SessionState = "idle"
	StateRunning            SessionState = "running"
	StateAwaitingPermission SessionState = "awaiting_permission"
	StateHandoff            SessionState = "handoff"
	StatePaused             SessionState = "paused"
	StateError              SessionState = "error"
)

// HolderState is the state a lease holder reports (session.state).
type HolderState string

const (
	HolderIdle               HolderState = "idle"
	HolderRunning            HolderState = "running"
	HolderAwaitingPermission HolderState = "awaiting_permission"
)

// TerminalAsk is what waits in a terminal and can be answered only there (push.md §4); a reader
// takes a value it does not know as TerminalAskPermission.
type TerminalAsk string

const (
	TerminalAskPermission TerminalAsk = "permission"
	TerminalAskQuestion   TerminalAsk = "question"
	TerminalAskPlan       TerminalAsk = "plan"
)

// CutReply is what the holder did with the cut reply it was granted (handoff.md §11 rule 5).
type CutReply string

// CutReplyDone: the holder looked, and there is nothing (more) to go on with.
const CutReplyDone CutReply = "done"

// SentAgainText goes with a message that is sent again, since the conversation does not have it, and OldFilesText after
// it (handoff.md §11 rule 7).
const SentAgainText = "Lunafold sent this message again: the machine it ran on stopped before the conversation was saved. " +
	"Part of the work may be done already, so look at the files first."

// OldFilesText is the sentence, after a space, that names the pendingPaths of a cut reply to the agent that goes on
// (handoff.md §11 rule 8): "" for none.
func OldFilesText(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	return " These files may not have their latest changes: " + strings.Join(paths, ", ") + "."
}

// OtherSystemText is the sentence, after a space, that tells the agent that goes on with a cut reply that the system
// changed (handoff.md §11 rule 13): "" unless exactly one of from, the Continuation's FromOS, and here is Windows.
func OtherSystemText(from, here OS) string {
	names := map[OS]string{OSDarwin: "macOS", OSLinux: "Linux", OSWindows: "Windows"}
	if (from == OSWindows) == (here == OSWindows) || names[from] == "" || names[here] == "" {
		return ""
	}
	return " This session now runs on " + names[here] + ". Before, it ran on " + names[from] +
		": its commands, paths and programs may not work here."
}

// PausedReason (stream.json PausedReason, modes.md §3.2).
type PausedReason string

const (
	PausedLaptopAway           PausedReason = "laptop_away"
	PausedMachineNotConfigured PausedReason = "machine_not_configured"
	PausedMachineStartFailed   PausedReason = "machine_start_failed"
	PausedMachineOffline       PausedReason = "machine_offline"
	PausedAgentAuthMissing     PausedReason = "agent_auth_missing"
	PausedStateUnavailable     PausedReason = "state_unavailable"
	PausedOpenInStaleTerminal  PausedReason = "open_in_stale_terminal"
	PausedSpaceTooLarge        PausedReason = "space_too_large"
	PausedAgentAuthFailed      PausedReason = "agent_auth_failed"
	PausedInputTimeout         PausedReason = "input_timeout"
	PausedBudgetExceeded       PausedReason = "budget_exceeded"
	PausedTrustNeeded          PausedReason = "trust_needed"
	PausedAgentNotAvailable    PausedReason = "agent_not_available"
)

// ErrorReason (stream.json ErrorReason, modes.md §3.2).
type ErrorReason string

const (
	ErrorReasonResumeFailed     ErrorReason = "resume_failed"
	ErrorReasonSessionNotFound  ErrorReason = "session_not_found"
	ErrorReasonSyncTimeout      ErrorReason = "sync_timeout"
	ErrorReasonAgentStartFailed ErrorReason = "agent_start_failed"
	ErrorReasonAgentCrashed     ErrorReason = "agent_crashed"
	ErrorReasonInstallFailed    ErrorReason = "install_failed"
	ErrorReasonCreateFailed     ErrorReason = "create_failed"
	ErrorReasonInternal         ErrorReason = "internal"
)

// Where a session runs.
type Where string

const (
	WhereLaptop Where = "laptop"
	WhereCloud  Where = "cloud"
	WhereNone   Where = "none"
)

// RunnerKind (stream.json RunnerKind).
type RunnerKind string

const (
	RunnerTUI RunnerKind = "tui"
	RunnerACP RunnerKind = "acp"
)

// StateSync is how much of a session's state is synced (state.md §13).
type StateSync string

const (
	StateSyncMetadata StateSync = "metadata"
	StateSyncPartial  StateSync = "partial"
	StateSyncFull     StateSync = "full"
)

// LeaseStatus (modes.md §5.1).
type LeaseStatus string

const (
	LeaseGranted  LeaseStatus = "granted"
	LeaseActive   LeaseStatus = "active"
	LeaseRevoking LeaseStatus = "revoking"
)

// GrantReason (stream.json GrantReason). return_to_laptop and mode_change, here and in RevokeReason,
// come only from a router older than D-450.
type GrantReason string

const (
	GrantPrompt         GrantReason = "prompt"
	GrantNewSession     GrantReason = "new_session"
	GrantHandoff        GrantReason = "handoff"
	GrantReturnToLaptop GrantReason = "return_to_laptop"
	GrantBringBack      GrantReason = "bring_back"
	GrantModeChange     GrantReason = "mode_change"
	GrantTUIRequest     GrantReason = "tui_request"
	GrantRetry          GrantReason = "retry"
)

// RevokeReason (stream.json RevokeReason).
type RevokeReason string

const (
	RevokeModeChange     RevokeReason = "mode_change"
	RevokeBringBack      RevokeReason = "bring_back"
	RevokeReturnToLaptop RevokeReason = "return_to_laptop"
	RevokeResize         RevokeReason = "resize"
	RevokeStop           RevokeReason = "stop"
	RevokeOwner          RevokeReason = "owner"
)

// TurnState is the agent turn state at a handoff (agents.md §3.4).
type TurnState string

const (
	TurnIdle               TurnState = "idle"
	TurnMidTurn            TurnState = "mid_turn"
	TurnAwaitingPermission TurnState = "awaiting_permission"
	TurnUnknown            TurnState = "unknown"
)

// ContinuationReason (handoff.md §11).
type ContinuationReason string

const (
	ContinuationSleep          ContinuationReason = "sleep"
	ContinuationLeaseExpired   ContinuationReason = "lease_expired"
	ContinuationModeChange     ContinuationReason = "mode_change"
	ContinuationBringBack      ContinuationReason = "bring_back"
	ContinuationReturnToLaptop ContinuationReason = "return_to_laptop"
	ContinuationSelfFence      ContinuationReason = "self_fence"
	ContinuationResize         ContinuationReason = "resize"
	ContinuationShutdown       ContinuationReason = "shutdown"
	ContinuationOwner          ContinuationReason = "owner"
	ContinuationAgentRestarted ContinuationReason = "agent_restarted"
	ContinuationInputTimeout   ContinuationReason = "input_timeout"
	ContinuationNone           ContinuationReason = "none"
)

// TurnEndReason is turn.ended stopReason.
type TurnEndReason string

const (
	TurnEndEndTurn         TurnEndReason = "end_turn"
	TurnEndMaxTokens       TurnEndReason = "max_tokens"
	TurnEndMaxTurnRequests TurnEndReason = "max_turn_requests"
	TurnEndRefusal         TurnEndReason = "refusal"
	TurnEndCancelled       TurnEndReason = "cancelled"
	TurnEndError           TurnEndReason = "error"
	TurnEndInterrupted     TurnEndReason = "interrupted"
	TurnEndHandoff         TurnEndReason = "handoff"
	TurnEndLeaseLost       TurnEndReason = "lease_lost"
	TurnEndUnknown         TurnEndReason = "unknown"
)

// Capability is a device capability in hello.
type Capability string

const (
	CapabilityACP             Capability = "acp"
	CapabilityTUIHooks        Capability = "tui_hooks"
	CapabilityWrapper         Capability = "wrapper"
	CapabilityPromptInjection Capability = "prompt_injection"
	CapabilitySleepEvents     Capability = "sleep_events"
	// CapabilityAgentMode: the device applies session.set_mode (D-143); the router asks no other.
	CapabilityAgentMode Capability = "agent_mode"
	// CapabilityOwnerYes: the device checks the owner's yes itself (auth.md §4.5); the router gives a mode of OwnerYesModes
	// to no other (D-379).
	CapabilityOwnerYes Capability = "owner_yes"
	// CapabilityPower: the device knows the messages of a stop and a start (power.md §10); the router sends them to no other.
	CapabilityPower Capability = "power"
	// CapabilitySetupSync: a computer merges the setup of the others, and any device reads the lists of each computer
	// (state.md §13.7, D-875).
	CapabilitySetupSync Capability = "setup_sync"
	// CapabilityAgents: the device runs the agents of Settings.Agents and says how each stands (agents.md §3.12); the
	// router gives a session of an agent other than Claude to no other.
	CapabilityAgents Capability = "agents"
	// CapabilityPorts: a machine that reports its listening ports and answers forwarded connections; CapabilityForwards:
	// a laptop that listens for forwards (stream.md §12).
	CapabilityPorts    Capability = "ports"
	CapabilityForwards Capability = "forwards"
	// CapabilityData: the device has big files (data-moves.md §2); the router tells no other of them.
	CapabilityData Capability = "data"
	// CapabilityValues: a computer that seals environment files for the owner's other computers (values.md §10).
	CapabilityValues Capability = "values"
	// CapabilityJobs: the device lists its jobs and answers job.read and job.stop (jobs.md §12). It alone decides that, never
	// the device's system.
	CapabilityJobs Capability = "jobs"
	// CapabilityJobStart: the device takes job.start (jobs.md §13). It alone decides that, never the device's system. Said only
	// beside CapabilityData.
	CapabilityJobStart Capability = "job_start"
	// CapabilityDataRelay: a computer that sends and takes big files through the router's tunnel (data-moves.md §5.8).
	CapabilityDataRelay Capability = "data_relay"
	// CapabilityKeepHere: it takes the list of closed folders, and a computer can keep a project (keep-here.md §6).
	CapabilityKeepHere Capability = "keep_here"
)

// SetupState is hello.setup of a machine: running until the runner's start-up set-up (machine.md §1.5 step 2) has
// ended in that process, then done; absent means done (D-133).
type SetupState string

const (
	SetupRunning SetupState = "running"
	SetupDone    SetupState = "done"
)

// SeqMap maps namespaces to seqs.
type SeqMap = map[string]int64

// Lease (modes.md §5.1).
type Lease struct {
	SessionID      string      `json:"sessionId"`
	HolderDeviceID string      `json:"holderDeviceId"`
	Epoch          int64       `json:"epoch"`
	Kind           RunnerKind  `json:"kind"`
	Status         LeaseStatus `json:"status"`
	GrantedAt      int64       `json:"grantedAt"`
	ExpiresAt      int64       `json:"expiresAt"`
}

// HeldLease names a lease a device believes it holds.
type HeldLease struct {
	SessionID string `json:"sessionId"`
	Epoch     int64  `json:"epoch"`
}

// LeaseRenewal is the per-lease answer to lease.renew.
type LeaseRenewal struct {
	SessionID string `json:"sessionId"`
	Epoch     int64  `json:"epoch"`
	OK        bool   `json:"ok"`
	ExpiresAt *int64 `json:"expiresAt"`
}

// TranscriptRef pins the transcript version a new holder waits for (handoff.md §2).
type TranscriptRef struct {
	Version   int64  `json:"version"`
	Size      int64  `json:"size"`
	ContentID string `json:"contentId"`
	// DeviceID wrote this version; only the answer to lease.request says it.
	DeviceID string `json:"deviceId,omitempty"`
}

// ResumeFrom is what a new holder waits for before starting the agent (handoff.md §2.2).
type ResumeFrom struct {
	AgentSeq   int64            `json:"agentSeq"`
	SpaceSeqs  map[string]int64 `json:"spaceSeqs"`
	Transcript *TranscriptRef   `json:"transcript"`
}

// Continuation tells a new holder whether to continue a cut turn (handoff.md §11).
type Continuation struct {
	Needed       bool               `json:"needed"`
	Reason       ContinuationReason `json:"reason"`
	TurnState    TurnState          `json:"turnState"`
	TurnID       *string            `json:"turnId"`
	CutAt        *int64             `json:"cutAt"`
	FromDeviceID *string            `json:"fromDeviceId"`
	// SpaceComplete false: the releasing holder ran out of budget before its space changes were
	// committed (handoff.md §2.1 R4). Absent means complete.
	SpaceComplete *bool `json:"spaceComplete,omitempty"`
	// PendingPaths lists the first 100 of: the cut turn's touched space paths when the release
	// flush did not finish, plus the flush's conflict-copy, lock-blocked and never sent paths
	// (Syncer.PendingPaths).
	PendingPaths []string `json:"pendingPaths,omitempty"`
	// CutText is the message the agent was writing when its reply was cut and keeps in no file, only with Needed:
	// redacted, in logical form, cut by the function CutText (handoff.md §11 rule 12).
	CutText string `json:"cutText,omitempty"`
	// Prompt is the message whose reply was cut, only when Needed (D-604). The router fills it in and
	// ignores one in a release. TurnID is then the reply that first began with it: the message is looked
	// for after that reply's start (handoff.md §11 rule 2).
	Prompt *QueuedPrompt `json:"prompt,omitempty"`
	// FromOS is the system of FromDeviceID, only when Needed (D-865). The router fills it in; "" when it did not.
	FromOS OS `json:"fromOs,omitempty"`
}

// PromptSource is who queued a prompt.
type PromptSource struct {
	Kind string `json:"kind"` // web_session, device, admin
	ID   string `json:"id"`
}

// QueuedPrompt (stream.md §7.3).
type QueuedPrompt struct {
	PromptID string               `json:"promptId"`
	Content  []PromptContentBlock `json:"content"`
	From     PromptSource         `json:"from"`
	QueuedAt int64                `json:"queuedAt"`
	State    string               `json:"state"` // queued, delivering
	// DeliveredEpoch and DeliveredAt are set together when a holder acked the delivery
	// (modes.md §7).
	DeliveredEpoch *int64 `json:"deliveredEpoch,omitempty"`
	DeliveredAt    *int64 `json:"deliveredAt,omitempty"`
}

// SessionUsage is the context usage from ACP usage_update.
type SessionUsage struct {
	Used    int64    `json:"used"`
	Size    int64    `json:"size"`
	CostUsd *float64 `json:"costUsd"`
}

// SessionAttached describes a terminal attached to the session.
type SessionAttached struct {
	DeviceID string `json:"deviceId"`
	Kind     string `json:"kind"` // "tui"
	Wrapped  bool   `json:"wrapped"`
	Since    int64  `json:"since"`
}

// SessionSummary (stream.md §7.1; schema SessionSummaryCore).
type SessionSummary struct {
	SessionID          string           `json:"sessionId"`
	Agent              string           `json:"agent"`
	SpaceID            string           `json:"spaceId"`
	Cwd                string           `json:"cwd"`
	Title              *string          `json:"title"`
	State              SessionState     `json:"state"`
	PausedReason       *PausedReason    `json:"pausedReason"`
	ErrorReason        *ErrorReason     `json:"errorReason"`
	ErrorMessage       Optional[string] `json:"errorMessage,omitzero"`
	Where              Where            `json:"where"`
	Kind               *RunnerKind      `json:"kind"`
	RunnerDeviceID     *string          `json:"runnerDeviceId"`
	Lease              *Lease           `json:"lease"`
	Epoch              int64            `json:"epoch"`
	LastHolderDeviceID *string          `json:"lastHolderDeviceId"`
	Attached           *SessionAttached `json:"attached"`
	QueueLength        int64            `json:"queueLength"`
	PendingInputs      int64            `json:"pendingInputs"`
	LastSeq            int64            `json:"lastSeq"`
	StateSync          StateSync        `json:"stateSync"`
	StateBytes         *int64           `json:"stateBytes"`
	Pinned             bool             `json:"pinned"`
	Archived           bool             `json:"archived"`
	CreatedAt          *int64           `json:"createdAt"`
	UpdatedAt          int64            `json:"updatedAt"`
	LastActivityAt     int64            `json:"lastActivityAt"`
	CreatedFrom        *string          `json:"createdFrom"`
	Usage              *SessionUsage    `json:"usage"`
	AgentModeID        *string          `json:"agentModeId"`
	// RegisteredByDeviceID is the device whose session.register created the session; empty for
	// sessions created with session.create (modes.md §5.3 rule c).
	RegisteredByDeviceID string `json:"registeredByDeviceId,omitempty"`
	// CanSwitchToLaptop: the session's place is the cloud machine and a bring-back ("Switch to
	// laptop") would move it to its present home laptop now (modes.md §4.1); absent: false.
	CanSwitchToLaptop *bool `json:"canSwitchToLaptop,omitempty"`
	// ContinueOn is, while the session is paused, the other device that would take it now (run-on,
	// modes.md §4.1, D-452); empty: none.
	ContinueOn string `json:"continueOn,omitempty"`
	// SwitchAtTurnEnd: a move to the laptop waits for the running reply to end (a pending turn_end
	// revoke with reason bring_back); absent: false.
	SwitchAtTurnEnd *bool `json:"switchAtTurnEnd,omitempty"`
	// MoveAtTurnEnd is the device the owner picked, while that move waits for the running reply to
	// end (a pending turn_end revoke, modes.md §4.1); empty: none.
	MoveAtTurnEnd string `json:"moveAtTurnEnd,omitempty"`
	// CanSetAgentMode: POST /v1/sessions/{id}/agent-mode would be taken now (D-143); absent: false.
	CanSetAgentMode *bool `json:"canSetAgentMode,omitempty"`
	// WantedAgentModeID is the mode the owner picked that no agent runs in yet: it is applied when
	// the session's next runner has it, before the prompt (D-143). In lease.granted it is there also
	// when AgentModeID names the mode (stream.md §7.1); empty: none.
	WantedAgentModeID string `json:"wantedAgentModeId,omitempty"`
	// TerminalAsk goes only with StateAwaitingPermission: only the session's terminal takes the answer
	// (push.md §4); empty: none.
	TerminalAsk TerminalAsk `json:"terminalAsk,omitempty"`
	// ProjectID is the project of the folder the session was started in (state.md §17.4); empty from a
	// router older than projects.
	ProjectID string `json:"projectId,omitempty"`
	// ConversationID is the first session of the conversation, once its agent was changed (handoff.md §13); empty: the
	// session is a conversation of its own. Continues and ContinuedBy are the sessions before and after it: one with
	// ContinuedBy is not the current one and gets no lease.
	ConversationID string `json:"conversationId,omitempty"`
	Continues      string `json:"continues,omitempty"`
	ContinuedBy    string `json:"continuedBy,omitempty"`
	// AgentChange is a change of the agent that waits or runs, or the last one that failed.
	AgentChange *AgentChange `json:"agentChange,omitempty"`
}

// AgentChange is a change of a session's agent (handoff.md §13).
type AgentChange struct {
	Agent string `json:"agent"`
	State string `json:"state"` // "waiting", "starting" or "failed"
	At    int64  `json:"at"`
	// Project, only with "starting": the new agent gets the message once the project is ready there (environment.md §10.1).
	Project bool `json:"project,omitempty"`
	// Error goes only with "failed": the session goes on as before.
	Error *ErrorBody `json:"error,omitempty"`
}

// HandoverStint is one session of a conversation, for the agent that goes on with it.
type HandoverStint struct {
	Agent     string `json:"agent"`
	SessionID string `json:"sessionId"`
	// Transcript is as in ResumeFrom; nil when nothing was said.
	Transcript *TranscriptRef `json:"transcript"`
}

// HandoverFrom is the session whose conversation a new one goes on with.
type HandoverFrom struct {
	HandoverStint
	// SpaceSeqs are as in ResumeFrom: the files that the last agent left. nil: an older router names none.
	SpaceSeqs map[string]int64 `json:"spaceSeqs,omitempty"`
	// Cut: its last reply was cut. nil: it was not.
	Cut *bool `json:"cut,omitempty"`
	// PendingPaths are files of the cut reply whose latest changes this device may not have (the first PendingPathsMax).
	PendingPaths []string `json:"pendingPaths,omitempty"`
	// Earlier are the sessions of the same conversation before it, the first one first.
	Earlier []HandoverStint `json:"earlier,omitempty"`
}

// Switchable reports canSwitchToLaptop (absent: false).
func (s SessionSummary) Switchable() bool { return s.CanSwitchToLaptop != nil && *s.CanSwitchToLaptop }

// SwitchesAtReplyEnd reports switchAtTurnEnd (absent: false).
func (s SessionSummary) SwitchesAtReplyEnd() bool {
	return s.SwitchAtTurnEnd != nil && *s.SwitchAtTurnEnd
}

// Replying reports whether a reply runs (state running or awaiting_permission).
func (s SessionSummary) Replying() bool {
	return s.State == StateRunning || s.State == StateAwaitingPermission
}

// PendingPermission is an open permission request (stream.md §7.2).
type PendingPermission struct {
	RequestID   string                `json:"requestId"`
	ToolCall    AcpToolCallUpdate     `json:"toolCall"`
	Options     []AcpPermissionOption `json:"options"`
	RequestedAt int64                 `json:"requestedAt"`
	Seq         int64                 `json:"seq"`
}

// PendingElicitation is an open elicitation (stream.md §7.2).
type PendingElicitation struct {
	RequestID       string               `json:"requestId"`
	Message         string               `json:"message"`
	RequestedSchema AcpElicitationSchema `json:"requestedSchema"`
	ToolCallID      *string              `json:"toolCallId"`
	RequestedAt     int64                `json:"requestedAt"`
	Seq             int64                `json:"seq"`
}

// CurrentTurn is the running turn.
type CurrentTurn struct {
	TurnID    string  `json:"turnId"`
	StartedAt int64   `json:"startedAt"`
	PromptID  *string `json:"promptId"`
}

// SessionDetail (stream.md §7.2). AgentModes is ACP SessionModeState or null.
type SessionDetail struct {
	SessionSummary
	Queue             []QueuedPrompt           `json:"queue"`
	Permissions       []PendingPermission      `json:"permissions"`
	Elicitations      []PendingElicitation     `json:"elicitations"`
	CurrentTurn       *CurrentTurn             `json:"currentTurn"`
	AgentModes        AcpSessionModeState      `json:"agentModes"`
	AvailableCommands []AcpAvailableCommand    `json:"availableCommands"`
	ConfigOptions     []AcpSessionConfigOption `json:"configOptions"`
	// Trust is set while the session waits for the owner to trust its folder (pausedReason trust_needed, D-348).
	Trust *TrustCard `json:"trust,omitempty"`
}

// SessionSnapshot is the ACP-derived state in session.state; absent fields are unchanged, null
// clears.
type SessionSnapshot struct {
	Usage             Optional[SessionUsage]             `json:"usage,omitzero"`
	AgentModes        Optional[AcpSessionModeState]      `json:"agentModes,omitzero"`
	AvailableCommands Optional[[]AcpAvailableCommand]    `json:"availableCommands,omitzero"`
	ConfigOptions     Optional[[]AcpSessionConfigOption] `json:"configOptions,omitzero"`
	Title             Optional[string]                   `json:"title,omitzero"`
}

// RegistrationAttached is a terminal attachment in a registration.
type RegistrationAttached struct {
	Kind    string `json:"kind"` // "tui"
	Wrapped bool   `json:"wrapped"`
	PID     *int64 `json:"pid"`
}

// SessionRegistration is session.register's session (stream.md §7.5).
type SessionRegistration struct {
	SessionID  string                `json:"sessionId"`
	Agent      string                `json:"agent"`
	SpaceID    string                `json:"spaceId"`
	Cwd        string                `json:"cwd"`
	Title      *string               `json:"title"`
	CreatedAt  *int64                `json:"createdAt"`
	UpdatedAt  int64                 `json:"updatedAt"`
	Kind       RunnerKind            `json:"kind"`
	Attached   *RegistrationAttached `json:"attached"`
	StateSync  StateSync             `json:"stateSync"`
	StateBytes *int64                `json:"stateBytes"`
	// Behind: this device has a part of the session that the router lacks, the end of its conversation or files of its
	// project (state.md §2.5). The router asks it for that before another device gets the session (modes.md §4).
	Behind bool `json:"behind,omitempty"`
	// FilesOnly, only beside Behind: that part is files of the project alone, and the router has the whole conversation.
	FilesOnly bool `json:"filesOnly,omitempty"`
	// RequestID links a web-created session to its session.create.
	RequestID Optional[string] `json:"requestId,omitzero"`
	// StartCwd is the folder the session was started in, when Cwd is in a folder below it ("" is the space's root); it
	// names the session's project (state.md §17.4).
	StartCwd *string `json:"startCwd,omitempty"`
	// Trust is what the folder's own files can run (agents.md §3.9): the list a session.create started with, an empty
	// one too, and on a laptop the list of a folder the agent itself trusts there, so the router's record follows the
	// owner's own edits (D-345). The router merges it into its record of the folder.
	Trust *FolderTrust `json:"trust,omitempty"`
}

// NamespaceSyncStatus is one namespace in device.status.
type NamespaceSyncStatus struct {
	Namespace        string     `json:"namespace"`
	AppliedSeq       int64      `json:"appliedSeq"`
	PendingUploads   int64      `json:"pendingUploads"`
	PendingDownloads int64      `json:"pendingDownloads"`
	LastError        *ErrorBody `json:"lastError"`
	// Waiting are the first copies that wait for the router; nil when none do.
	Waiting *SyncWaiting `json:"waiting,omitempty"`
	// State follows the rule of config.md §3 (D-680); empty from a device of before it. LastSyncAt is the last moment it
	// was connected and level.
	State      SyncState `json:"state,omitempty"`
	LastSyncAt *int64    `json:"lastSyncAt,omitempty"`
	// Projects is a server's list (server-projects.md §1), sorted: nil says that it has everything, empty that it has none.
	Projects []string `json:"projects,omitzero"`
	// Counting is DaemonSpaceStatus.Counting: for the computer itself, and never in a message.
	Counting bool `json:"-"`
	SyncDetails
}

// DeviceSyncStatus is the sync part of device.status.
type DeviceSyncStatus struct {
	State      SyncState             `json:"state"`
	Namespaces []NamespaceSyncStatus `json:"namespaces"`
	Guards     []LocalGuard          `json:"guards"`
}

// DeviceRuntimeStatus is device.status's status (stream.md §7.6).
type DeviceRuntimeStatus struct {
	Sync          DeviceSyncStatus  `json:"sync"`
	Agents        []AgentAuthStatus `json:"agents"`
	DiskFreeBytes *int64            `json:"diskFreeBytes"`
	UptimeS       int64             `json:"uptimeS"`
	Jobs          []JobRef          `json:"jobs,omitzero"`    // at most JobsReportMax (jobs.md §10); nil until they were read once, empty with none
	Report        *Signed           `json:"report,omitempty"` // a ReportText, in the place of Jobs (jobs.md §15.6)
	Warnings      []Warning         `json:"warnings"`
	Hardware      *Hardware         `json:"hardware,omitempty"`
	GPU           *GPUReport        `json:"gpu,omitempty"` // of a server with a GPU; nil while nobody knows
	// Power is a server's (power.md §10.1). Powers are the servers that a laptop has adopted, all of them: nil while it has
	// not looked, empty for none.
	Power  *PowerReport   `json:"power,omitempty"`
	Powers []PowerAdopted `json:"powers,omitzero"`
	// Restore is a computer's that joined, until everything was back once (state.md §13.8).
	Restore *RestoreReport `json:"restore,omitempty"`
	// Ports come from a machine with CapabilityPorts: nil (absent) while the runner has not read them yet, empty when
	// nothing listens (machine.md §1.9).
	Ports []ListeningPort `json:"ports,omitzero"`
	// KeptHere is how many folders this computer keeps that the router has no row of (keep-here.md §5).
	KeptHere *int `json:"keptHere,omitempty"`
}

// ListeningPort is a port that a program of the agents' user listens on and a forward can reach (stream.md §7.8). All
// but Port are labels: Program is the name of the program's file; SpaceID and Cwd are the folder it runs in, both nil
// outside every space.
type ListeningPort struct {
	Port    int     `json:"port"`
	Program *string `json:"program"`
	SpaceID *string `json:"spaceId"`
	Cwd     *string `json:"cwd"`
}

// PathProfile is a device's paths (stream.md §7.7, state.md §15).
type PathProfile struct {
	Home            string            `json:"home"`
	Spaces          map[string]string `json:"spaces"`
	TmpRoot         string            `json:"tmpRoot"`
	ClaudeConfigDir string            `json:"claudeConfigDir"`
	UID             int64             `json:"uid"`
	// Kept are the folders of the spaces that stay on one computer (keephere.go); nil: none does.
	Kept KeptFolders `json:"-"`
}

// ReplayInfo marks replay pages in viewer session.events.
type ReplayInfo struct {
	Done bool `json:"done"`
}

// Ack results (stream.md §4–§7).

// LeaseRequestResult is the ack result of lease.request.
type LeaseRequestResult struct {
	Lease Lease `json:"lease"`
	// Transcript is the stored conversation, for a terminal on a computer (modes.md §6); nil when none is stored.
	Transcript *TranscriptRef `json:"transcript,omitzero"`
}

// LeaseRenewResult is the ack result of lease.renew.
type LeaseRenewResult struct {
	Leases []LeaseRenewal `json:"leases"`
}

// LeaseReleaseResult is the ack result of lease.release: Stale is true when the released epoch was
// not the current one. A missing result decodes as the zero value.
type LeaseReleaseResult struct {
	Stale bool `json:"stale,omitempty"`
}

// SessionRegisterResult is the ack result of session.register.
type SessionRegisterResult struct {
	SessionID string `json:"sessionId"`
	Created   bool   `json:"created"`
}

// SessionEventsResult is the ack result of session.events: one seq per event, in order.
type SessionEventsResult struct {
	Seqs    []int64 `json:"seqs"`
	LastSeq int64   `json:"lastSeq"`
}

// SessionSubscribeResult is the ack result of session.subscribe.
type SessionSubscribeResult struct {
	LastSeq int64 `json:"lastSeq"`
	// Reset: sinceSeq was ahead of lastSeq or below retention; the viewer drops its copy.
	Reset bool `json:"reset,omitempty"`
}
