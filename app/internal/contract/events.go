package contract

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// Session events (stream.md §8).

// EventType (stream.json EventType).
type EventType string

const (
	EventACPUpdate            EventType = "acp.update"
	EventTurnStarted          EventType = "turn.started"
	EventTurnEnded            EventType = "turn.ended"
	EventPermissionRequested  EventType = "permission.requested"
	EventPermissionResolved   EventType = "permission.resolved"
	EventElicitationRequested EventType = "elicitation.requested"
	EventElicitationResolved  EventType = "elicitation.resolved"
	EventHandoff              EventType = "handoff"
	EventSessionError         EventType = "session.error"
	EventRetract              EventType = "retract"
)

// EventTypes lists every event type in schema order.
var EventTypes = []EventType{
	EventACPUpdate, EventTurnStarted, EventTurnEnded, EventPermissionRequested, EventPermissionResolved,
	EventElicitationRequested, EventElicitationResolved, EventHandoff, EventSessionError, EventRetract,
}

// CanonicalSessionUpdates are the ACP sessionUpdate kinds allowed in acp.update events.
var CanonicalSessionUpdates = []string{
	"user_message_chunk", "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "plan",
	"current_mode_update", "session_info_update", "usage_update", "compaction_update", "compaction_summary_chunk",
	"notice",
}

// EphemeralSessionUpdates are the ACP sessionUpdate kinds relayed as ephemeral events (stream.md §8.6).
var EphemeralSessionUpdates = []string{
	"agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "plan", "usage_update",
	"current_mode_update", "session_info_update", "notice", "compaction_update", "compaction_summary_chunk",
}

// Live text of a message that a terminal's Claude shows (stream.md §8.6, D-145). These two update
// kinds are Lunafold's, not ACP's: a viewer that does not know them ignores them.
const (
	// TerminalMessageChunk appends text to the live message MessageID.
	TerminalMessageChunk = "terminal_message_chunk"
	// TerminalMessageEnd says the canonical message CanonicalMessageID carries the live message.
	TerminalMessageEnd = "terminal_message_end"
)

// TerminalLiveUpdates are the kinds above, relayed as ephemeral events next to EphemeralSessionUpdates.
var TerminalLiveUpdates = []string{TerminalMessageChunk, TerminalMessageEnd}

// TerminalLiveUpdate is the update of an ephemeral event of a kind in TerminalLiveUpdates: a chunk
// carries Content, an end CanonicalMessageID.
type TerminalLiveUpdate struct {
	SessionUpdate      string        `json:"sessionUpdate"`
	MessageID          string        `json:"messageId"`
	Content            *TerminalText `json:"content,omitempty"`
	CanonicalMessageID string        `json:"canonicalMessageId,omitempty"`
}

// TerminalText is the text of a TerminalMessageChunk.
type TerminalText struct {
	Type string `json:"type"` // "text"
	Text string `json:"text"`
}

// ResolvedBy says who resolved a permission or elicitation.
type ResolvedBy string

const (
	ResolvedByViewer   ResolvedBy = "viewer"
	ResolvedByTerminal ResolvedBy = "terminal"
	ResolvedByRunner   ResolvedBy = "runner"
	ResolvedByRouter   ResolvedBy = "router"
)

// BlobRef points at offloaded event data (stream.md §8.7).
type BlobRef struct {
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	ContentType string `json:"contentType"` // "application/json"
}

// Truncation marks event data cut to eventPayloadMaxBytes; Ref holds the full data.
type Truncation struct {
	OriginalBytes int64   `json:"originalBytes"`
	Ref           BlobRef `json:"ref"`
}

// EventData is the typed data of a canonical event.
type EventData interface {
	EventType() EventType
}

// AcpUpdateData is acp.update data.
type AcpUpdateData struct {
	Update     AcpSessionUpdate `json:"update"`
	Source     string           `json:"source"` // transcript, runner
	PromptID   *string          `json:"promptId"`
	RecordUUID *string          `json:"recordUuid"`
	Truncated  *Truncation      `json:"truncated"`
}

// TurnStartedData is turn.started data; Prompt is null for terminal prompts, and for a message that is
// sent again, which PromptID names (stream.md §8.3).
type TurnStartedData struct {
	TurnID    string               `json:"turnId"`
	PromptID  *string              `json:"promptId"`
	Source    string               `json:"source"` // viewer, terminal, continuation
	Prompt    []PromptContentBlock `json:"prompt"`
	Scheduled bool                 `json:"scheduled,omitempty"` // started by a schedule or a loop of the agent (push.md §1)
	// Waits is the prompt of a reply whose project is made ready first (environment.md §10.1): the router keeps it in its
	// queue until this event comes again with it as PromptID.
	Waits     *string     `json:"waits,omitempty"`
	Truncated *Truncation `json:"truncated,omitzero"`
}

// TurnEndedData is turn.ended data.
type TurnEndedData struct {
	TurnID     string        `json:"turnId"`
	StopReason TurnEndReason `json:"stopReason"`
	Error      *ErrorBody    `json:"error"`
}

// PermissionRequestedData is permission.requested data.
type PermissionRequestedData struct {
	RequestID string                `json:"requestId"`
	ToolCall  AcpToolCallUpdate     `json:"toolCall"`
	Options   []AcpPermissionOption `json:"options"`
	Source    string                `json:"source"` // acp, tui_hook
	Truncated *Truncation           `json:"truncated,omitzero"`
}

// PermissionResolvedData is permission.resolved data.
type PermissionResolvedData struct {
	RequestID string                      `json:"requestId"`
	Outcome   AcpRequestPermissionOutcome `json:"outcome"`
	By        ResolvedBy                  `json:"by"`
	Principal *PrincipalRef               `json:"principal"`
}

// ElicitationRequestedData is elicitation.requested data.
type ElicitationRequestedData struct {
	RequestID       string               `json:"requestId"`
	Message         string               `json:"message"`
	RequestedSchema AcpElicitationSchema `json:"requestedSchema"`
	ToolCallID      *string              `json:"toolCallId"`
	Truncated       *Truncation          `json:"truncated,omitzero"`
}

// ElicitationResolvedData is elicitation.resolved data.
type ElicitationResolvedData struct {
	RequestID string                       `json:"requestId"`
	Response  AcpCreateElicitationResponse `json:"response"`
	By        ResolvedBy                   `json:"by"`
	Principal *PrincipalRef                `json:"principal"`
}

// HandoffEndpoint is one side of a handoff.
type HandoffEndpoint struct {
	DeviceID string `json:"deviceId"`
	Where    string `json:"where"` // laptop, cloud
}

// HandoffData is handoff data.
type HandoffData struct {
	From      *HandoffEndpoint `json:"from"`
	To        HandoffEndpoint  `json:"to"`
	Epoch     int64            `json:"epoch"`
	Reason    GrantReason      `json:"reason"`
	Continued bool             `json:"continued"`
}

// SessionErrorData is session.error data.
type SessionErrorData struct {
	Error ErrorBody `json:"error"`
}

// RetractData is retract data.
type RetractData struct {
	EventKeys []string `json:"eventKeys"`
	Reason    string   `json:"reason"` // transcript_rewritten, transcript_truncated, superseded
}

func (AcpUpdateData) EventType() EventType            { return EventACPUpdate }
func (TurnStartedData) EventType() EventType          { return EventTurnStarted }
func (TurnEndedData) EventType() EventType            { return EventTurnEnded }
func (PermissionRequestedData) EventType() EventType  { return EventPermissionRequested }
func (PermissionResolvedData) EventType() EventType   { return EventPermissionResolved }
func (ElicitationRequestedData) EventType() EventType { return EventElicitationRequested }
func (ElicitationResolvedData) EventType() EventType  { return EventElicitationResolved }
func (HandoffData) EventType() EventType              { return EventHandoff }
func (SessionErrorData) EventType() EventType         { return EventSessionError }
func (RetractData) EventType() EventType              { return EventRetract }

// NewEventData returns a pointer to an empty data struct for t, or nil.
func NewEventData(t EventType) EventData {
	switch t {
	case EventACPUpdate:
		return new(AcpUpdateData)
	case EventTurnStarted:
		return new(TurnStartedData)
	case EventTurnEnded:
		return new(TurnEndedData)
	case EventPermissionRequested:
		return new(PermissionRequestedData)
	case EventPermissionResolved:
		return new(PermissionResolvedData)
	case EventElicitationRequested:
		return new(ElicitationRequestedData)
	case EventElicitationResolved:
		return new(ElicitationResolvedData)
	case EventHandoff:
		return new(HandoffData)
	case EventSessionError:
		return new(SessionErrorData)
	case EventRetract:
		return new(RetractData)
	}
	return nil
}

// CanonicalEventInput is an event as the holder sends it (no seq, deviceId or epoch: the router
// stamps them). Data is the serialized event data; ContentHash covers exactly those bytes.
type CanonicalEventInput struct {
	EventKey    string          `json:"eventKey"`
	Type        EventType       `json:"type"`
	TS          int64           `json:"ts"`
	ContentHash string          `json:"contentHash"`
	Data        json.RawMessage `json:"data"`
}

// CanonicalEvent is a stored event (stream.md §8.1).
type CanonicalEvent struct {
	CanonicalEventInput
	Seq int64 `json:"seq"`
	// DeviceID is the emitting device, or router.
	DeviceID string `json:"deviceId"`
	Epoch    int64  `json:"epoch"`
}

// NewEvent serializes data with Marshal and returns the event with its contentHash.
func NewEvent(eventKey string, ts int64, data EventData) (CanonicalEventInput, error) {
	raw, err := Marshal(data)
	if err != nil {
		return CanonicalEventInput{}, err
	}
	return CanonicalEventInput{EventKey: eventKey, Type: data.EventType(), TS: ts, ContentHash: SHA256Hex(raw), Data: raw}, nil
}

// DecodeData decodes Data into the struct for Type (a pointer, for example *TurnStartedData).
func (e CanonicalEventInput) DecodeData() (EventData, error) {
	d := NewEventData(e.Type)
	if d == nil {
		return nil, fmt.Errorf("contract: unknown event type %q", e.Type)
	}
	if err := json.Unmarshal(e.Data, d); err != nil {
		return nil, fmt.Errorf("contract: %s data: %w", e.Type, err)
	}
	return d, nil
}

// EphemeralEvent is a live update (stream.md §8.6); N orders events within a session and epoch.
type EphemeralEvent struct {
	N      int64            `json:"n"`
	TS     int64            `json:"ts"`
	Update AcpSessionUpdate `json:"update"`
}

// Event keys (stream.md §8.4). Hash-based keys use the logical (tokenized) transcript line without
// its trailing newline.

// MsgEventKey is msg:<id>:<n> (assistant message.id or user record uuid, block ordinal n).
func MsgEventKey(id string, n int) string { return "msg:" + id + ":" + strconv.Itoa(n) }

// ToolEventKey is tool:<tool_use.id>.
func ToolEventKey(toolUseID string) string { return "tool:" + toolUseID }

// ToolResultEventKey is tool:<tool_use_id>:result.
func ToolResultEventKey(toolUseID string) string { return "tool:" + toolUseID + ":result" }

// PlanEventKey is plan:<tool_use.id> (TodoWrite).
func PlanEventKey(toolUseID string) string { return "plan:" + toolUseID }

// CompactEventKey is compact:<record.uuid>.
func CompactEventKey(uuid string) string { return "compact:" + uuid }

// CompactSummaryEventKey is compact:<boundary uuid>:summary.
func CompactSummaryEventKey(boundaryUUID string) string {
	return "compact:" + boundaryUUID + ":summary"
}

// TitleEventKey is title:<sha256(line)[0:16]>.
func TitleEventKey(logicalLine []byte) string { return "title:" + SHA256Hex(logicalLine)[:16] }

// ModeEventKey is mode:<sha256(line)[0:16]>.
func ModeEventKey(logicalLine []byte) string { return "mode:" + SHA256Hex(logicalLine)[:16] }

// SysEventKey is sys:<record.uuid>.
func SysEventKey(uuid string) string { return "sys:" + uuid }

// UsageEventKey is usage:<turnId>.
func UsageEventKey(turnID string) string { return "usage:" + turnID }

// CutEventKey is cut:<messageId>: the last message of a reply, when the agent keeps it in no file (CutReplier).
func CutEventKey(messageID string) string { return "cut:" + messageID }

// TurnStartEventKey is turn:<turnId>:start.
func TurnStartEventKey(turnID string) string { return "turn:" + turnID + ":start" }

// TurnEndEventKey is turn:<turnId>:end.
func TurnEndEventKey(turnID string) string { return "turn:" + turnID + ":end" }

// PermissionEventKey is perm:<requestId>.
func PermissionEventKey(requestID string) string { return "perm:" + requestID }

// PermissionResolvedEventKey is perm:<requestId>:resolved.
func PermissionResolvedEventKey(requestID string) string { return "perm:" + requestID + ":resolved" }

// ElicitationEventKey is elic:<requestId>.
func ElicitationEventKey(requestID string) string { return "elic:" + requestID }

// ElicitationResolvedEventKey is elic:<requestId>:resolved.
func ElicitationResolvedEventKey(requestID string) string { return "elic:" + requestID + ":resolved" }

// HandoffEventKey is handoff:<epoch>.
func HandoffEventKey(epoch int64) string { return "handoff:" + strconv.FormatInt(epoch, 10) }

// ErrorEventKey is err:<ulid>.
func ErrorEventKey(ulid string) string { return "err:" + ulid }

// RetractEventKey is retract:<ulid>.
func RetractEventKey(ulid string) string { return "retract:" + ulid }
