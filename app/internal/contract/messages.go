package contract

import (
	"encoding/json"
	"fmt"
)

// WebSocket message type names (stream.md §3–§7).
const (
	TypePing                       = "ping"
	TypePong                       = "pong"
	TypeAck                        = "ack"
	TypeError                      = "error"
	TypeHello                      = "hello"
	TypeWelcome                    = "welcome"
	TypeDeviceCopied               = "device.copied"
	TypePresenceSleeping           = "presence.sleeping"
	TypePresenceAwake              = "presence.awake"
	TypePresenceOwner              = "presence.owner"
	TypeDeviceStatus               = "device.status"
	TypeSettingsChanged            = "settings.changed"
	TypeSyncHead                   = "sync.head"
	TypeLeaseRequest               = "lease.request"
	TypeLeaseGranted               = "lease.granted"
	TypeLeaseRenew                 = "lease.renew"
	TypeLeaseRevoke                = "lease.revoke"
	TypeLeaseRelease               = "lease.release"
	TypeLeaseLost                  = "lease.lost"
	TypeLeaseRevokeCancel          = "lease.revoke_cancel"
	TypeSessionRegister            = "session.register"
	TypeSessionState               = "session.state"
	TypeSessionEvents              = "session.events"
	TypeSessionEphemeral           = "session.ephemeral"
	TypeSessionCreate              = "session.create"
	TypeJobStart                   = "job.start"
	TypeSessionCreateFailed        = "session.create_failed"
	TypeSessionTrustNeeded         = "session.trust_needed"
	TypeSessionPrompt              = "session.prompt"
	TypeSessionCancel              = "session.cancel"
	TypeSessionSetMode             = "session.set_mode"
	TypeSessionPermissionResponse  = "session.permission_response"
	TypeSessionElicitationResponse = "session.elicitation_response"
	TypeSessionUploadRequest       = "session.upload_request"
	TypeDeviceDrain                = "device.drain"
	TypeGuardResolved              = "guard.resolved"
	TypeLockChanged                = "lock.changed"
	TypeValuesChanged              = "values.changed"
	TypeTrustChanged               = "trust.changed"
	TypeJoinsChanged               = "joins.changed"
	TypeMachinePlans               = "machine.plans"
	TypeMachinePower               = "machine.power"
	TypeMachinePowerResult         = "machine.power_result"
	TypeMachineKey                 = "machine.key"
	TypeMachineKeyResult           = "machine.key_result"
	TypeDevicePoweroff             = "device.poweroff"
	TypeDevicePoweroffState        = "device.poweroff_state"
	TypeAgentSignIn                = "agent.sign_in"
	TypeAgentSignInCancel          = "agent.sign_in_cancel"
	TypeForwardsChanged            = "forwards.changed"
	TypeFolderKept                 = "folder.kept"
	TypeFolderKeep                 = "folder.keep"
	TypeForwardListening           = "forward.listening"
	TypeJobRead                    = "job.read"
	TypeStateCompare               = "state.compare"
	TypeJobStop                    = "job.stop"
	TypeJobEnded                   = "job.ended"
	TypeSubscribe                  = "subscribe"
	TypeUnsubscribe                = "unsubscribe"
	TypeSessionSubscribe           = "session.subscribe"
	TypeSessionUnsubscribe         = "session.unsubscribe"
	TypeViewerScreen               = "viewer.screen"
	TypeSessionsChanged            = "sessions.changed"
	TypeProjectsChanged            = "projects.changed"
	TypeStatusChanged              = "status.changed"
	TypeFilesChanged               = "files.changed"
	TypeFilesConflict              = "files.conflict"
	TypeSessionChanged             = "session.changed"
)

// Message is implemented by the pointer of every *Msg type.
type Message interface {
	MsgType() string
}

type stamper interface {
	stamp(typ, id string, ts int64)
}

func (e *Envelope) stamp(typ, id string, ts int64) {
	e.V, e.Type, e.ID, e.TS = ProtocolVersion, typ, id, ts
}

func (h *Header) stamp(typ, _ string, ts int64) { h.V, h.Type, h.TS = ProtocolVersion, typ, ts }

// Stamp sets v and type, and id and ts where the frame has them (id is dropped from frames that
// never carry one; ping and pong have neither).
func Stamp(m Message, id string, ts int64) {
	if s, ok := m.(stamper); ok {
		s.stamp(m.MsgType(), id, ts)
	}
}

// EncodeMessage stamps m and encodes it with Marshal.
func EncodeMessage(m Message, id string, ts int64) ([]byte, error) {
	Stamp(m, id, ts)
	return Marshal(m)
}

// Channel is a WebSocket endpoint; message names repeat across channels with different shapes.
type Channel int

const (
	// DeviceChannel is /v1/ws/device (both directions).
	DeviceChannel Channel = iota + 1
	// ViewerChannel is /v1/ws/view (both directions).
	ViewerChannel
)

// UnknownMsg is returned by DecodeMessage for a type the reader does not know; answer it with an
// ack without result when it has an id (stream.md §2).
type UnknownMsg struct {
	Envelope
}

// MsgType returns the received type.
func (m *UnknownMsg) MsgType() string { return m.Type }

func (m *UnknownMsg) stamp(_, id string, ts int64) { m.V, m.ID, m.TS = ProtocolVersion, id, ts }

var common = map[string]func() Message{
	TypePing:  func() Message { return new(PingMsg) },
	TypePong:  func() Message { return new(PongMsg) },
	TypeAck:   func() Message { return new(AckMsg) },
	TypeError: func() Message { return new(ErrorMsg) },
}

var channelMessages = map[Channel]map[string]func() Message{
	DeviceChannel: {
		TypeHello:                      func() Message { return new(DeviceHelloMsg) },
		TypeWelcome:                    func() Message { return new(DeviceWelcomeMsg) },
		TypeDeviceCopied:               func() Message { return new(DeviceCopiedMsg) },
		TypePresenceSleeping:           func() Message { return new(PresenceSleepingMsg) },
		TypePresenceAwake:              func() Message { return new(PresenceAwakeMsg) },
		TypePresenceOwner:              func() Message { return new(PresenceOwnerMsg) },
		TypeDeviceStatus:               func() Message { return new(DeviceStatusMsg) },
		TypeSettingsChanged:            func() Message { return new(SettingsChangedMsg) },
		TypeSyncHead:                   func() Message { return new(SyncHeadMsg) },
		TypeLeaseRequest:               func() Message { return new(LeaseRequestMsg) },
		TypeLeaseGranted:               func() Message { return new(LeaseGrantedMsg) },
		TypeLeaseRenew:                 func() Message { return new(LeaseRenewMsg) },
		TypeLeaseRevoke:                func() Message { return new(LeaseRevokeMsg) },
		TypeLeaseRelease:               func() Message { return new(LeaseReleaseMsg) },
		TypeLeaseLost:                  func() Message { return new(LeaseLostMsg) },
		TypeLeaseRevokeCancel:          func() Message { return new(LeaseRevokeCancelMsg) },
		TypeSessionRegister:            func() Message { return new(SessionRegisterMsg) },
		TypeSessionState:               func() Message { return new(SessionStateMsg) },
		TypeSessionEvents:              func() Message { return new(SessionEventsMsg) },
		TypeSessionEphemeral:           func() Message { return new(SessionEphemeralMsg) },
		TypeSessionCreate:              func() Message { return new(SessionCreateMsg) },
		TypeJobStart:                   func() Message { return new(JobStartMsg) },
		TypeSessionCreateFailed:        func() Message { return new(SessionCreateFailedMsg) },
		TypeSessionTrustNeeded:         func() Message { return new(SessionTrustNeededMsg) },
		TypeSessionPrompt:              func() Message { return new(SessionPromptMsg) },
		TypeSessionCancel:              func() Message { return new(SessionCancelMsg) },
		TypeSessionSetMode:             func() Message { return new(SessionSetModeMsg) },
		TypeSessionPermissionResponse:  func() Message { return new(SessionPermissionResponseMsg) },
		TypeSessionElicitationResponse: func() Message { return new(SessionElicitationResponseMsg) },
		TypeSessionUploadRequest:       func() Message { return new(SessionUploadRequestMsg) },
		TypeDeviceDrain:                func() Message { return new(DeviceDrainMsg) },
		TypeGuardResolved:              func() Message { return new(GuardResolvedMsg) },
		TypeLockChanged:                func() Message { return new(LockChangedMsg) },
		TypeValuesChanged:              func() Message { return new(ValuesChangedMsg) },
		TypeTrustChanged:               func() Message { return new(TrustChangedMsg) },
		TypeJoinsChanged:               func() Message { return new(JoinsChangedMsg) },
		TypeMachinePlans:               func() Message { return new(MachinePlansMsg) },
		TypeMachinePower:               func() Message { return new(MachinePowerMsg) },
		TypeMachinePowerResult:         func() Message { return new(MachinePowerResultMsg) },
		TypeMachineKey:                 func() Message { return new(MachineKeyMsg) },
		TypeMachineKeyResult:           func() Message { return new(MachineKeyResultMsg) },
		TypeDevicePoweroff:             func() Message { return new(DevicePoweroffMsg) },
		TypeDevicePoweroffState:        func() Message { return new(DevicePoweroffStateMsg) },
		TypeAgentSignIn:                func() Message { return new(AgentSignInMsg) },
		TypeAgentSignInCancel:          func() Message { return new(AgentSignInCancelMsg) },
		TypeForwardsChanged:            func() Message { return new(ForwardsChangedMsg) },
		TypeFolderKept:                 func() Message { return new(FolderKeptMsg) },
		TypeFolderKeep:                 func() Message { return new(FolderKeepMsg) },
		TypeForwardListening:           func() Message { return new(ForwardListeningMsg) },
		DataMsgSay:                     func() Message { return new(DataSayMsg) },
		DataMsgHold:                    func() Message { return new(DataHoldMsg) },
		DataMsgReport:                  func() Message { return new(DataReportMsg) },
		DataMsgMoved:                   func() Message { return new(DataMovedMsg) },
		DataMsgChanged:                 func() Message { return new(DataChangedMsg) },
		DataMsgTransfer:                func() Message { return new(DataTransferMsg) },
		DataMsgCancel:                  func() Message { return new(DataCancelMsg) },
		DataMsgOnly:                    func() Message { return new(DataOnlyMsg) },
		TypeJobRead:                    func() Message { return new(JobReadMsg) },
		TypeStateCompare:               func() Message { return new(StateCompareMsg) },
		TypeJobStop:                    func() Message { return new(JobStopMsg) },
		TypeJobEnded:                   func() Message { return new(JobEndedMsg) },
	},
	ViewerChannel: {
		TypeHello:              func() Message { return new(ViewerHelloMsg) },
		TypeWelcome:            func() Message { return new(ViewerWelcomeMsg) },
		TypeSubscribe:          func() Message { return new(SubscribeMsg) },
		TypeUnsubscribe:        func() Message { return new(UnsubscribeMsg) },
		TypeSessionSubscribe:   func() Message { return new(SessionSubscribeMsg) },
		TypeSessionUnsubscribe: func() Message { return new(SessionUnsubscribeMsg) },
		TypeViewerScreen:       func() Message { return new(ViewerScreenMsg) },
		TypeSessionsChanged:    func() Message { return new(SessionsChangedMsg) },
		TypeProjectsChanged:    func() Message { return new(ProjectsChangedMsg) },
		TypeStatusChanged:      func() Message { return new(StatusChangedMsg) },
		TypeTrustChanged:       func() Message { return new(TrustChangedMsg) },
		TypeJoinsChanged:       func() Message { return new(JoinsChangedMsg) },
		TypeFilesChanged:       func() Message { return new(FilesChangedMsg) },
		TypeFilesConflict:      func() Message { return new(FilesConflictMsg) },
		TypeSessionChanged:     func() Message { return new(SessionChangedMsg) },
		DataMsgViewChanged:     func() Message { return new(DataViewChangedMsg) },
		TypeSessionEvents:      func() Message { return new(SessionEventsViewerMsg) },
		TypeSessionEphemeral:   func() Message { return new(SessionEphemeralViewerMsg) },
	},
}

// NewMessage returns an empty message of the given type on ch, or nil.
func NewMessage(ch Channel, typ string) Message {
	if f, ok := common[typ]; ok {
		return f()
	}
	if f, ok := channelMessages[ch][typ]; ok {
		return f()
	}
	return nil
}

// DecodeMessage decodes one frame received on ch. Unknown fields are ignored; an unknown type
// yields *UnknownMsg. A frame that is not a JSON object or has another protocol version fails with
// invalid_message or unsupported_version.
func DecodeMessage(ch Channel, data []byte) (Message, error) {
	var head struct {
		V    int    `json:"v"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, NewError(CodeInvalidMessage, err.Error())
	}
	if head.V != ProtocolVersion {
		return nil, Errorf(CodeUnsupportedVersion, "protocol version %d", head.V)
	}
	m := NewMessage(ch, head.Type)
	if m == nil {
		m = new(UnknownMsg)
	}
	if err := json.Unmarshal(data, m); err != nil {
		return nil, NewError(CodeInvalidMessage, fmt.Sprintf("%s: %v", head.Type, err))
	}
	return m, nil
}

// PingMsg is the application heartbeat (no id, no ts).
type PingMsg struct {
	V    int    `json:"v"`
	Type string `json:"type"`
}

// PongMsg answers PingMsg.
type PongMsg struct {
	V    int    `json:"v"`
	Type string `json:"type"`
}

func (p *PingMsg) stamp(typ, _ string, _ int64) { p.V, p.Type = ProtocolVersion, typ }
func (p *PongMsg) stamp(typ, _ string, _ int64) { p.V, p.Type = ProtocolVersion, typ }

// AckMsg acknowledges a message with an id; Result depends on the acked type.
type AckMsg struct {
	Header
	ReplyTo string          `json:"replyTo"`
	Result  json.RawMessage `json:"result,omitzero"`
}

// ErrorMsg rejects a message (ReplyTo set) or reports a connection-level error.
type ErrorMsg struct {
	Header
	ReplyTo      string         `json:"replyTo,omitempty"`
	Code         ErrorCode      `json:"code"`
	Message      string         `json:"message"`
	Retryable    bool           `json:"retryable"`
	RetryAfterMs *int64         `json:"retryAfterMs,omitzero"`
	Details      map[string]any `json:"details,omitzero"`
}

// Err converts the frame of the hub to an *Error.
func (m *ErrorMsg) Err() *Error {
	return HubError(ErrorBody{Code: m.Code, Message: m.Message, Retryable: m.Retryable,
		RetryAfterMs: m.RetryAfterMs, Details: m.Details}, 0)
}

// DeviceHelloMsg opens a device connection (stream.md §4.1). PathMode is null from laptops.
type DeviceHelloMsg struct {
	Envelope
	// InstanceID is a new ULID per daemon/runner process start (stream.md §5.1).
	InstanceID string `json:"instanceId"`
	// BootID is the same for every process of one running system; empty when the device cannot
	// tell (stream.md §4.1, D-403).
	BootID       string            `json:"bootId,omitempty"`
	Role         DeviceKind        `json:"role"`
	AppVersion   string            `json:"appVersion"`
	OS           OS                `json:"os"`
	Arch         Arch              `json:"arch"`
	Agents       []AgentAuthStatus `json:"agents"`
	Paths        PathProfile       `json:"paths"`
	PathMode     *PathMode         `json:"pathMode"`
	Capabilities []Capability      `json:"capabilities"`
	// Held lists the leases this process holds; a grant named here counts as acked (modes.md §5.4).
	Held  []HeldLease `json:"held"`
	Heads SeqMap      `json:"heads"`
	// Setup is sent by machines only (laptops leave it empty).
	Setup SetupState `json:"setup,omitempty"`
	// SealKey is the public half of this device's seal key; empty when it has none (values.md §3.1, §10.1).
	SealKey string `json:"sealKey,omitempty"`
	// ValuesApart, from laptops, says why this one takes no values by itself (values.md §10.4); empty when it does.
	ValuesApart ValuesApart `json:"valuesApart,omitempty"`
}

// DeviceWelcomeMsg answers DeviceHelloMsg.
type DeviceWelcomeMsg struct {
	Header
	ReplyTo       string       `json:"replyTo"`
	DeviceID      string       `json:"deviceId"`
	DeviceName    string       `json:"deviceName"`
	Kind          DeviceKind   `json:"kind"`
	DeploymentID  string       `json:"deploymentId"`
	ServerTime    int64        `json:"serverTime"`
	Protocol      int          `json:"protocol"`
	RouterVersion string       `json:"routerVersion"`
	Settings      Settings     `json:"settings"`
	Caps          Caps         `json:"caps"`
	Spaces        []Space      `json:"spaces"`
	Leases        []Lease      `json:"leases"`
	Heads         SeqMap       `json:"heads"`
	LaptopPaths   *PathProfile `json:"laptopPaths"`
	// Data: this router keeps the records of big files (data-moves.md §2). Else every file is an ordinary one.
	Data bool `json:"data,omitempty"`
	// Owner is nil from an older router: the device keeps what it holds (auth.md §4.5).
	Owner *OwnerProof `json:"owner,omitempty"`
	// Kept comes to a device with CapabilityKeepHere, which takes it before it sends anything (keep-here.md §6).
	Kept *KeptList `json:"kept,omitempty"`
	// WholeFolder comes only to a server: the person said yes to the whole folder there. Without it a server does nothing
	// (whole-folder.md §1).
	WholeFolder bool `json:"wholeFolder,omitempty"`
}

// DeviceCopiedMsg answers DeviceHelloMsg in place of a welcome, before close 4403: another computer
// is connected with this identity and keeps it (stream.md §5, modes.md §2, D-403). A machine
// exchanges EnrollmentCode for an identity of its own; a laptop gets none (nil) and stops.
type DeviceCopiedMsg struct {
	Header
	ReplyTo string `json:"replyTo"`
	// DeviceName is the name of the device whose identity this is.
	DeviceName     string  `json:"deviceName"`
	EnrollmentCode *string `json:"enrollmentCode"`
	ExpiresAt      *int64  `json:"expiresAt"`
}

// PresenceSleepingMsg announces sleep, shutdown or a user pause.
type PresenceSleepingMsg struct {
	Envelope
	Reason        string `json:"reason"` // system_sleep, shutdown, user
	FlushBudgetMs int64  `json:"flushBudgetMs"`
}

// PresenceAwakeMsg announces the device is awake again.
type PresenceAwakeMsg struct {
	Envelope
}

// PresenceOwnerMsg says whether somebody used this laptop within NotifyTouchedMs: its keyboard or
// mouse, or the terminal that has a session open (push.md §4). Sent on a change, and after a welcome
// when true.
type PresenceOwnerMsg struct {
	Envelope
	Active bool `json:"active"`
}

// DeviceStatusMsg reports the device runtime status.
type DeviceStatusMsg struct {
	Header
	Status DeviceRuntimeStatus `json:"status"`
}

// SettingsChangedMsg pushes new settings and caps.
type SettingsChangedMsg struct {
	Header
	Settings Settings `json:"settings"`
	Caps     Caps     `json:"caps"`
	// Owner is as in DeviceWelcomeMsg.
	Owner *OwnerProof `json:"owner,omitempty"`
}

// SyncHeadMsg is the head hint of a namespace.
type SyncHeadMsg struct {
	Header
	Namespace string `json:"namespace"`
	Seq       int64  `json:"seq"`
}

// LeaseRequestMsg asks for a lease (TUI or local start).
type LeaseRequestMsg struct {
	Envelope
	SessionID string     `json:"sessionId"`
	Kind      RunnerKind `json:"kind"`
	Reason    string     `json:"reason"`           // tui_prompt, tui_started, local_new, local_resume
	Anyway    bool       `json:"anyway,omitempty"` // with tui_prompt: sent again after why = behind (modes.md §6)
}

// LeaseGrantedMsg grants a lease (stream.md §5).
type LeaseGrantedMsg struct {
	Envelope
	Lease        Lease          `json:"lease"`
	Reason       GrantReason    `json:"reason"`
	ResumeFrom   *ResumeFrom    `json:"resumeFrom"`
	Continuation *Continuation  `json:"continuation"`
	Jobs         []JobElsewhere `json:"jobs,omitempty"` // of the session, on other devices (jobs.md §10); no router sends them yet
	Session      SessionSummary `json:"session"`
	// Trust is what the router's records hold for this device; absent with none. A grant that continues a cut reply
	// never waits for trust: the holder shows one notice for an item it lists that the records do not hold. Any other
	// starts a new agent, so it starts only as a session.create does, else the holder answers session.trust_needed
	// (agents.md §3.9, D-345, D-348).
	Trust *TrustGrant `json:"trust,omitempty"`
	// PickedModeID is the owner's pick for this session among OwnerYesModes, "" for every other mode (modes.md §6.1,
	// D-374). The device takes it only when the owner's yes covers it.
	PickedModeID string `json:"pickedModeId,omitempty"`
}

// LeaseRenewMsg renews every lease the device holds.
type LeaseRenewMsg struct {
	Envelope
	Leases []HeldLease `json:"leases"`
}

// LeaseRevokeMsg asks the holder to release; DeadlineMs is null for turn_end.
type LeaseRevokeMsg struct {
	Envelope
	SessionID  string       `json:"sessionId"`
	Epoch      int64        `json:"epoch"`
	Reason     RevokeReason `json:"reason"`
	When       string       `json:"when"` // now, turn_end
	DeadlineMs *int64       `json:"deadlineMs"`
	Agent      string       `json:"agent,omitempty"` // the one that goes on with the conversation (handoff.md §13)
}

// LeaseReleaseMsg releases a lease after the flush (handoff.md §2.1).
type LeaseReleaseMsg struct {
	Envelope
	SessionID    string       `json:"sessionId"`
	Epoch        int64        `json:"epoch"`
	Continuation Continuation `json:"continuation"`
	ResumeFrom   ResumeFrom   `json:"resumeFrom"`
}

// LeaseLostMsg tells a device its lease is gone.
type LeaseLostMsg struct {
	Header
	SessionID string `json:"sessionId"`
	Epoch     int64  `json:"epoch"`
	Reason    string `json:"reason"` // expired, superseded, device_revoked
}

// LeaseRevokeCancelMsg withdraws a pending lease.revoke {when: turn_end}; acked (stream.md §7.2).
type LeaseRevokeCancelMsg struct {
	Envelope
	SessionID string `json:"sessionId"`
	Epoch     int64  `json:"epoch"`
}

// SessionRegisterMsg registers or updates a session.
type SessionRegisterMsg struct {
	Envelope
	Session SessionRegistration `json:"session"`
}

// SessionStateMsg reports the holder's state.
type SessionStateMsg struct {
	Envelope
	SessionID string           `json:"sessionId"`
	Epoch     int64            `json:"epoch"`
	State     HolderState      `json:"state"`
	TurnID    *string          `json:"turnId"`
	Snapshot  *SessionSnapshot `json:"snapshot"`
	// TerminalAsk goes only with HolderAwaitingPermission, and only when the router has no request for
	// it (push.md §4); empty: none.
	TerminalAsk TerminalAsk `json:"terminalAsk,omitempty"`
	// CutReply goes only with HolderIdle (handoff.md §2.2 A6); empty: the holder says nothing about it.
	CutReply CutReply `json:"cutReply,omitempty"`
}

// SessionEventsMsg carries canonical events from the holder (at most EventsPageMax).
type SessionEventsMsg struct {
	Envelope
	SessionID string                `json:"sessionId"`
	Epoch     int64                 `json:"epoch"`
	Events    []CanonicalEventInput `json:"events"`
}

// SessionEphemeralMsg carries live updates from the holder.
type SessionEphemeralMsg struct {
	Header
	SessionID string           `json:"sessionId"`
	Epoch     int64            `json:"epoch"`
	Events    []EphemeralEvent `json:"events"`
}

// SessionCreateMsg asks a device to start a new session; Lease.SessionID is the RequestID until
// session.register. The router always names AgentModeID; nil, from an older router, means
// DefaultSessionMode (D-341).
type SessionCreateMsg struct {
	Envelope
	RequestID   string        `json:"requestId"`
	Agent       string        `json:"agent"`
	SpaceID     string        `json:"spaceId"`
	Cwd         string        `json:"cwd"`
	AgentModeID *string       `json:"agentModeId"`
	Lease       Lease         `json:"lease"`
	Prompt      *QueuedPrompt `json:"prompt"`
	// Trust is what the router's records hold for this device; absent with none. The device starts only when its own
	// list of the folder's commands is covered (agents.md §3.9, D-344), else it answers session.create_failed
	// trust_required.
	Trust *TrustGrant `json:"trust,omitempty"`
	// HandoverFrom: the session goes on with the conversation of another one (handoff.md §13).
	HandoverFrom *HandoverFrom `json:"handoverFrom,omitempty"`
}

// SessionCreateFailedMsg reports a failed session.create.
type SessionCreateFailedMsg struct {
	Envelope
	RequestID string    `json:"requestId"`
	Error     ErrorBody `json:"error"`
}

// SessionTrustNeededMsg is a holder that did not start the agent of a granted session: its folder lists commands that
// the grant's trust does not cover (agents.md §3.9, D-348). The router keeps the list, and the session waits as
// paused(trust_needed) for the owner's tap; the holder then releases the lease with what it was granted.
type SessionTrustNeededMsg struct {
	Envelope
	SessionID string      `json:"sessionId"`
	Epoch     int64       `json:"epoch"`
	Trust     FolderTrust `json:"trust"`
}

// SessionTrustNeededResult is the ack result of session.trust_needed. Without Paused (a router older than the message,
// which acks it unread) the holder sends session.error instead, so the session stops and is not granted again.
type SessionTrustNeededResult struct {
	Paused bool `json:"paused"`
}

// SessionPromptMsg delivers a queued prompt to the holder.
type SessionPromptMsg struct {
	Envelope
	SessionID string       `json:"sessionId"`
	Epoch     int64        `json:"epoch"`
	Prompt    QueuedPrompt `json:"prompt"`
}

// SessionCancelMsg cancels the running turn.
type SessionCancelMsg struct {
	Envelope
	SessionID string `json:"sessionId"`
	Epoch     int64  `json:"epoch"`
	Reason    string `json:"reason"` // owner, bring_back, mode_change
	// TurnID: only this reply is meant. A holder that runs another one by then acks and does nothing (D-684).
	TurnID string `json:"turnId,omitempty"`
}

// SessionSetModeMsg asks the holder to put the session's agent into AgentModeID (D-143). The holder
// acks once the agent's own session/set_mode returned; an error answer refuses the mode.
type SessionSetModeMsg struct {
	Envelope
	SessionID   string `json:"sessionId"`
	Epoch       int64  `json:"epoch"`
	AgentModeID string `json:"agentModeId"`
}

// SessionPermissionResponseMsg relays a permission answer.
type SessionPermissionResponseMsg struct {
	Envelope
	SessionID string                      `json:"sessionId"`
	Epoch     int64                       `json:"epoch"`
	RequestID string                      `json:"requestId"`
	Outcome   AcpRequestPermissionOutcome `json:"outcome"`
}

// SessionElicitationResponseMsg relays an elicitation answer.
type SessionElicitationResponseMsg struct {
	Envelope
	SessionID string                       `json:"sessionId"`
	Epoch     int64                        `json:"epoch"`
	RequestID string                       `json:"requestId"`
	Response  AcpCreateElicitationResponse `json:"response"`
}

// SessionUploadRequestMsg asks the laptop to upload a session's state.
type SessionUploadRequestMsg struct {
	Envelope
	SessionID string `json:"sessionId"`
	Scope     string `json:"scope"` // resume, full
}

// DeviceDrainMsg asks the machine to drain before a resize, stop or update.
type DeviceDrainMsg struct {
	Envelope
	Reason     string `json:"reason"` // resize, stop, update
	DeadlineMs int64  `json:"deadlineMs"`
}

// GuardResolvedMsg reports a resolved guard; Seq is set exactly when confirmed. Acked and re-sent
// until acked (stream.md §7.8).
type GuardResolvedMsg struct {
	Envelope
	ConfirmationID string `json:"confirmationId"`
	Namespace      string `json:"namespace"`
	Decision       string `json:"decision"` // confirmed, rejected, expired, failed
	Seq            *int64 `json:"seq"`
}

// LockChangedMsg reports a lock change; Lock is null when released.
type LockChangedMsg struct {
	Header
	Namespace string `json:"namespace"`
	Path      string `json:"path"`
	Lock      *Lock  `json:"lock"`
}

// ValuesChangedMsg says that something about environment values changed for this device: ask again (values.md §4.3).
type ValuesChangedMsg struct {
	Header
}

// TrustChangedMsg says that there is a newer list of machines, with the number N (trust.md §11.1). A hint: ask for it.
type TrustChangedMsg struct {
	Header
	N int64 `json:"n"`
}

// JoinsChangedMsg says that a computer asks to join, or that a step of a join is there (trust.md §15.2). It goes to computers
// and pages.
type JoinsChangedMsg struct {
	Header
}

// The messages of a stop and a start (power.md §10), only from and to a device with CapabilityPower.

// MachinePlansMsg tells a laptop all servers with a plan. Removed are machines among its Powers that the owner removed.
type MachinePlansMsg struct {
	Header
	Servers []PowerServer `json:"servers"`
	Removed []string      `json:"removed,omitempty"`
}

// MachinePowerMsg asks a laptop to read, start or stop one server.
type MachinePowerMsg struct {
	Envelope
	Order PowerOrder `json:"order"`
}

// MachinePowerResultMsg is the end of a MachinePowerMsg.
type MachinePowerResultMsg struct {
	Envelope
	Result PowerOrderResult `json:"result"`
}

// MachineKeyMsg asks a laptop to make or remove a server's start key.
type MachineKeyMsg struct {
	Envelope
	Order KeyOrder `json:"order"`
}

// MachineKeyResultMsg is the end of a MachineKeyMsg.
type MachineKeyResultMsg struct {
	Envelope
	Result KeyOrderResult `json:"result"`
}

// DevicePoweroffMsg asks a server for one step of its own stop.
type DevicePoweroffMsg struct {
	Envelope
	Order OffOrder `json:"order"`
}

// DevicePoweroffStateMsg says how far that step is.
type DevicePoweroffStateMsg struct {
	Envelope
	State OffState `json:"state"`
}

// AgentSignInFor is the server that a sign-in is for.
type AgentSignInFor struct {
	DeviceID string `json:"deviceId"`
	Name     string `json:"name"`
}

// AgentSignInMsg asks a computer to open the agent's own sign-in there, on the owner's tap (agents.md §3.12).
type AgentSignInMsg struct {
	Envelope
	Agent    string `json:"agent"`
	MethodID string `json:"methodId"`
	// ForDevice is nil for the computer that gets the message.
	ForDevice *AgentSignInFor `json:"forDevice,omitempty"`
}

// AgentSignInCancelMsg ends the sign-in that runs there for this agent; nothing happens when none does.
type AgentSignInCancelMsg struct {
	Envelope
	Agent     string          `json:"agent"`
	ForDevice *AgentSignInFor `json:"forDevice,omitempty"`
}

// FolderKeptMsg is the whole list of closed folders, each time it changes (stream.md §5). Rev only grows.
type FolderKeptMsg struct {
	Header
	KeptList
}

// FolderKeepMsg: a page asks this computer to keep a project. The ack's result is a KeepAnswer, a no too.
type FolderKeepMsg struct {
	Envelope
	SpaceID string `json:"spaceId"`
	Path    string `json:"path"`
}

// ForwardsChangedMsg is every forward that names this device; it replaces the device's list, so a forward that is not in
// it is gone. Until PausedUntil (Free plan) no device asks for a tunnel (stream.md §12.1, §12.5).
type ForwardsChangedMsg struct {
	Header
	Forwards    []Forward `json:"forwards"`
	PausedUntil *int64    `json:"pausedUntil"`
}

// ForwardListeningMsg says that the forward's laptop listens on LocalPort for it (stream.md §12.4).
type ForwardListeningMsg struct {
	Envelope
	ForwardID string `json:"forwardId"`
	LocalPort int    `json:"localPort"`
}

// DataSayMsg says what changed in a device's copies of big files; the ack has a DataSaid (data-moves.md §3.2).
type DataSayMsg struct {
	Envelope
	DataSay
}

// DataHoldMsg says what a device holds; the ack has a DataHoldResult (data-moves.md §3.3).
type DataHoldMsg struct {
	Envelope
	DataHold
}

// DataReportMsg says what the router has to know of a device (data-moves.md §3.4).
type DataReportMsg struct {
	Envelope
	DataReport
}

// DataMovedMsg says how a transfer goes (data-moves.md §3.5).
type DataMovedMsg struct {
	Envelope
	DataMoved
}

// DataChangedMsg has the deletes and moves that a device's copies have not followed (data-moves.md §3.6).
type DataChangedMsg struct {
	Envelope
	DataChanged
}

// DataTransferMsg orders a transfer; the ack has a DataTransferResult. Never log it: it has a secret (data-moves.md §3.5).
type DataTransferMsg struct {
	Envelope
	DataTransferOrder
}

// DataCancelMsg ends a transfer (data-moves.md §3.5).
type DataCancelMsg struct {
	Envelope
	DataCancel
}

// DataOnlyMsg asks which files only this device has; the ack has a DataOnly (data-moves.md §7).
type DataOnlyMsg struct{ Envelope }

// DataViewChangedMsg tells a page to ask for the view of a space again (data-moves.md §7).
type DataViewChangedMsg struct {
	Header
	DataViewChanged
}

// ViewerHelloMsg opens a viewer connection.
type ViewerHelloMsg struct {
	Envelope
	AppVersion string   `json:"appVersion"`
	Topics     []string `json:"topics,omitzero"`
}

// ViewerWelcomeMsg answers ViewerHelloMsg.
type ViewerWelcomeMsg struct {
	Header
	ReplyTo       string `json:"replyTo"`
	ServerTime    int64  `json:"serverTime"`
	Protocol      int    `json:"protocol"`
	RouterVersion string `json:"routerVersion"`
	DeploymentID  string `json:"deploymentId"`
	WebSessionID  string `json:"webSessionId"`
	Caps          Caps   `json:"caps"`
}

// SubscribeMsg adds topics.
type SubscribeMsg struct {
	Envelope
	Topics []string `json:"topics"`
}

// UnsubscribeMsg removes topics.
type UnsubscribeMsg struct {
	Envelope
	Topics []string `json:"topics"`
}

// SessionSubscribeMsg subscribes to a session's events after SinceSeq.
type SessionSubscribeMsg struct {
	Envelope
	SessionID string `json:"sessionId"`
	SinceSeq  int64  `json:"sinceSeq"`
}

// SessionUnsubscribeMsg ends a session subscription.
type SessionUnsubscribeMsg struct {
	Envelope
	SessionID string `json:"sessionId"`
}

// ViewerScreenMsg tells what a page shows and when it was touched (push.md §4). SessionID is null
// when the page shows no session.
type ViewerScreenMsg struct {
	Header
	SessionID    *string `json:"sessionId"`
	Visible      bool    `json:"visible"`
	TouchedAgoMs int64   `json:"touchedAgoMs"`
}

// SessionsChangedMsg pushes changed and removed sessions.
type SessionsChangedMsg struct {
	Header
	Sessions []SessionSummary `json:"sessions"`
	Removed  []string         `json:"removed"`
	// Snapshot is set only on the snapshot pages after subscribe; Done on the last page.
	Snapshot *ReplayInfo `json:"snapshot,omitempty"`
	// Requests are all session requests that wait for their owner (their folder's trust, D-344, or a pause that rings,
	// push.md §1), or that failed and were not closed by him yet: sent with the last snapshot page and whenever that list
	// changed; absent, it did not.
	Requests []SessionRequest `json:"requests,omitzero"`
}

// ProjectsChangedMsg pushes all projects of one space: after a subscribe to sessions and after every
// change of that list. It replaces what the viewer holds for the space (state.md §17.5).
type ProjectsChangedMsg struct {
	Header
	SpaceID  string    `json:"spaceId"`
	Projects []Project `json:"projects"`
	// Kept are the closed folders of the space (keep-here.md §5).
	Kept []KeptFolder `json:"kept,omitempty"`
}

// StatusChangedMsg pushes the deployment status.
type StatusChangedMsg struct {
	Header
	Status DeploymentStatus `json:"status"`
}

// FilesChangedMsg pushes a namespace head.
type FilesChangedMsg struct {
	Header
	Namespace string `json:"namespace"`
	Seq       int64  `json:"seq"`
}

// FilesConflictMsg reports a new conflict copy.
type FilesConflictMsg struct {
	Header
	Namespace    string `json:"namespace"`
	Path         string `json:"path"`
	OriginalPath string `json:"originalPath"`
	DeviceName   string `json:"deviceName"`
	At           int64  `json:"at"`
}

// SessionChangedMsg pushes a subscribed session's detail.
type SessionChangedMsg struct {
	Header
	Session SessionDetail `json:"session"`
}

// SessionEventsViewerMsg pushes canonical events to a viewer.
type SessionEventsViewerMsg struct {
	Header
	SessionID string           `json:"sessionId"`
	Events    []CanonicalEvent `json:"events"`
	Replay    *ReplayInfo      `json:"replay"`
}

// SessionEphemeralViewerMsg pushes live updates to a viewer.
type SessionEphemeralViewerMsg struct {
	Header
	SessionID string           `json:"sessionId"`
	AfterSeq  int64            `json:"afterSeq"`
	Events    []EphemeralEvent `json:"events"`
}

func (*PingMsg) MsgType() string                       { return TypePing }
func (*PongMsg) MsgType() string                       { return TypePong }
func (*AckMsg) MsgType() string                        { return TypeAck }
func (*ErrorMsg) MsgType() string                      { return TypeError }
func (*DeviceHelloMsg) MsgType() string                { return TypeHello }
func (*DeviceWelcomeMsg) MsgType() string              { return TypeWelcome }
func (*DeviceCopiedMsg) MsgType() string               { return TypeDeviceCopied }
func (*PresenceSleepingMsg) MsgType() string           { return TypePresenceSleeping }
func (*PresenceAwakeMsg) MsgType() string              { return TypePresenceAwake }
func (*PresenceOwnerMsg) MsgType() string              { return TypePresenceOwner }
func (*DeviceStatusMsg) MsgType() string               { return TypeDeviceStatus }
func (*SettingsChangedMsg) MsgType() string            { return TypeSettingsChanged }
func (*SyncHeadMsg) MsgType() string                   { return TypeSyncHead }
func (*LeaseRequestMsg) MsgType() string               { return TypeLeaseRequest }
func (*LeaseGrantedMsg) MsgType() string               { return TypeLeaseGranted }
func (*LeaseRenewMsg) MsgType() string                 { return TypeLeaseRenew }
func (*LeaseRevokeMsg) MsgType() string                { return TypeLeaseRevoke }
func (*LeaseReleaseMsg) MsgType() string               { return TypeLeaseRelease }
func (*LeaseLostMsg) MsgType() string                  { return TypeLeaseLost }
func (*LeaseRevokeCancelMsg) MsgType() string          { return TypeLeaseRevokeCancel }
func (*SessionRegisterMsg) MsgType() string            { return TypeSessionRegister }
func (*SessionStateMsg) MsgType() string               { return TypeSessionState }
func (*SessionEventsMsg) MsgType() string              { return TypeSessionEvents }
func (*SessionEphemeralMsg) MsgType() string           { return TypeSessionEphemeral }
func (*SessionCreateMsg) MsgType() string              { return TypeSessionCreate }
func (*JobStartMsg) MsgType() string                   { return TypeJobStart }
func (*SessionCreateFailedMsg) MsgType() string        { return TypeSessionCreateFailed }
func (*SessionTrustNeededMsg) MsgType() string         { return TypeSessionTrustNeeded }
func (*SessionPromptMsg) MsgType() string              { return TypeSessionPrompt }
func (*SessionCancelMsg) MsgType() string              { return TypeSessionCancel }
func (*SessionSetModeMsg) MsgType() string             { return TypeSessionSetMode }
func (*SessionPermissionResponseMsg) MsgType() string  { return TypeSessionPermissionResponse }
func (*SessionElicitationResponseMsg) MsgType() string { return TypeSessionElicitationResponse }
func (*SessionUploadRequestMsg) MsgType() string       { return TypeSessionUploadRequest }
func (*DeviceDrainMsg) MsgType() string                { return TypeDeviceDrain }
func (*GuardResolvedMsg) MsgType() string              { return TypeGuardResolved }
func (*LockChangedMsg) MsgType() string                { return TypeLockChanged }
func (*ValuesChangedMsg) MsgType() string              { return TypeValuesChanged }
func (*TrustChangedMsg) MsgType() string               { return TypeTrustChanged }
func (*JoinsChangedMsg) MsgType() string               { return TypeJoinsChanged }
func (*MachinePlansMsg) MsgType() string               { return TypeMachinePlans }
func (*MachinePowerMsg) MsgType() string               { return TypeMachinePower }
func (*MachinePowerResultMsg) MsgType() string         { return TypeMachinePowerResult }
func (*MachineKeyMsg) MsgType() string                 { return TypeMachineKey }
func (*MachineKeyResultMsg) MsgType() string           { return TypeMachineKeyResult }
func (*DevicePoweroffMsg) MsgType() string             { return TypeDevicePoweroff }
func (*DevicePoweroffStateMsg) MsgType() string        { return TypeDevicePoweroffState }
func (*AgentSignInMsg) MsgType() string                { return TypeAgentSignIn }
func (*AgentSignInCancelMsg) MsgType() string          { return TypeAgentSignInCancel }
func (*ForwardsChangedMsg) MsgType() string            { return TypeForwardsChanged }
func (*FolderKeptMsg) MsgType() string                 { return TypeFolderKept }
func (*FolderKeepMsg) MsgType() string                 { return TypeFolderKeep }
func (*ForwardListeningMsg) MsgType() string           { return TypeForwardListening }
func (*DataSayMsg) MsgType() string                    { return DataMsgSay }
func (*DataHoldMsg) MsgType() string                   { return DataMsgHold }
func (*DataReportMsg) MsgType() string                 { return DataMsgReport }
func (*DataMovedMsg) MsgType() string                  { return DataMsgMoved }
func (*DataChangedMsg) MsgType() string                { return DataMsgChanged }
func (*DataTransferMsg) MsgType() string               { return DataMsgTransfer }
func (*DataCancelMsg) MsgType() string                 { return DataMsgCancel }
func (*DataOnlyMsg) MsgType() string                   { return DataMsgOnly }
func (*JobReadMsg) MsgType() string                    { return TypeJobRead }
func (*StateCompareMsg) MsgType() string               { return TypeStateCompare }
func (*JobStopMsg) MsgType() string                    { return TypeJobStop }
func (*JobEndedMsg) MsgType() string                   { return TypeJobEnded }
func (*DataViewChangedMsg) MsgType() string            { return DataMsgViewChanged }
func (*ViewerHelloMsg) MsgType() string                { return TypeHello }
func (*ViewerWelcomeMsg) MsgType() string              { return TypeWelcome }
func (*SubscribeMsg) MsgType() string                  { return TypeSubscribe }
func (*UnsubscribeMsg) MsgType() string                { return TypeUnsubscribe }
func (*SessionSubscribeMsg) MsgType() string           { return TypeSessionSubscribe }
func (*SessionUnsubscribeMsg) MsgType() string         { return TypeSessionUnsubscribe }
func (*ViewerScreenMsg) MsgType() string               { return TypeViewerScreen }
func (*SessionsChangedMsg) MsgType() string            { return TypeSessionsChanged }
func (*ProjectsChangedMsg) MsgType() string            { return TypeProjectsChanged }
func (*StatusChangedMsg) MsgType() string              { return TypeStatusChanged }
func (*FilesChangedMsg) MsgType() string               { return TypeFilesChanged }
func (*FilesConflictMsg) MsgType() string              { return TypeFilesConflict }
func (*SessionChangedMsg) MsgType() string             { return TypeSessionChanged }
func (*SessionEventsViewerMsg) MsgType() string        { return TypeSessionEvents }
func (*SessionEphemeralViewerMsg) MsgType() string     { return TypeSessionEphemeral }
