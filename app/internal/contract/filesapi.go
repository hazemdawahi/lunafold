package contract

import "encoding/json"

// Request and response bodies of contracts/schema/files-api.json (files-api.md).

// Space (files-api.md §6).
type Space struct {
	SpaceID         string `json:"spaceId"`
	Name            string `json:"name"`
	DavName         string `json:"davName"`
	CaseInsensitive bool   `json:"caseInsensitive"`
	CreatedAt       int64  `json:"createdAt"`
	HeadSeq         int64  `json:"headSeq"`
	TrackedFiles    int64  `json:"trackedFiles"`
	TotalBytes      int64  `json:"totalBytes"`
}

// SpacesResponse is GET /v1/spaces.
type SpacesResponse struct {
	Spaces []Space `json:"spaces"`
}

// CreateSpaceRequest is POST /v1/spaces.
type CreateSpaceRequest struct {
	Name            string `json:"name"`
	DavName         string `json:"davName,omitempty"`
	CaseInsensitive *bool  `json:"caseInsensitive,omitzero"`
}

// UpdateSpaceRequest is PATCH /v1/spaces/{spaceId}.
type UpdateSpaceRequest struct {
	Name    string `json:"name,omitempty"`
	DavName string `json:"davName,omitempty"`
}

// ProjectKind says what a project's folder is; a reader takes a kind it does not know for a folder.
type ProjectKind string

const (
	// ProjectWorkspace is the linked folder itself.
	ProjectWorkspace  ProjectKind = "workspace"
	ProjectRepository ProjectKind = "repository"
	ProjectWorktree   ProjectKind = "worktree"
	// ProjectFolder has no git: a session was started in it.
	ProjectFolder ProjectKind = "folder"
)

// Values of Project.State.
const (
	ProjectPresent = "present"
	ProjectMissing = "missing"
)

// Project is a project of a space (state.md §17): found by the router, never set up.
type Project struct {
	ProjectID string `json:"projectId"`
	SpaceID   string `json:"spaceId"`
	// Root is its folder relative to the space; "" is the linked folder itself.
	Root string      `json:"root"`
	Kind ProjectKind `json:"kind"`
	// Name is the owner's name for it, else the last segment of Root (the space's name for "").
	Name string `json:"name"`
	// MainProjectID is a worktree's repository; null for every other kind, and while that repository
	// is not in the list.
	MainProjectID *string `json:"mainProjectId"`
	// ParentProjectID is the innermost project around it other than the linked folder's own.
	ParentProjectID *string `json:"parentProjectId"`
	// State is ProjectMissing when its folder is gone and a session that is not archived belongs to it.
	State string `json:"state"`
	// LastActivityAt is the newest one of its sessions when the list was made; null with none.
	LastActivityAt *int64 `json:"lastActivityAt"`
	// Servers are the servers that have this project or a part of it (server-projects.md §6). nil: a router that does not
	// say so, or the answer to a server.
	Servers []string `json:"servers,omitzero"`
}

// ProjectsResponse is GET /v1/projects.
type ProjectsResponse struct {
	Projects []Project `json:"projects"`
	// Kept are the closed folders; nothing at or below one is in Projects (keep-here.md §5).
	Kept []KeptFolder `json:"kept,omitempty"`
}

// UpdateProjectRequest is PATCH /v1/projects/{projectId}; a null name gives the folder's name back.
type UpdateProjectRequest struct {
	Name Optional[string] `json:"name,omitzero"`
}

// BlobsMissingRequest is POST /v1/blobs/missing.
type BlobsMissingRequest struct {
	SHA256s []string `json:"sha256s"`
}

// BlobBatchGetRequest is POST /v1/blobs/batch-get; the response uses the blob-batch framing.
type BlobBatchGetRequest struct {
	SHA256s []string `json:"sha256s"`
}

// PurgeRequest is POST /v1/ns/{ns}/purge (owner with step-up, files-api.md §8.9).
type PurgeRequest struct {
	Paths          []string `json:"paths"`
	IdempotencyKey string   `json:"idempotencyKey"`
}

// PurgeResponse answers PurgeRequest; Seq is null when nothing was current.
type PurgeResponse struct {
	PurgedVersions int64  `json:"purgedVersions"`
	Seq            *int64 `json:"seq"`
}

// BlobsMissingResponse lists the missing hashes in request order.
type BlobsMissingResponse struct {
	Missing []string `json:"missing"`
	// Room is how many bytes uploads that can wait may still store, RoomNow those that cannot; nil from an older router.
	Room    *int64 `json:"room,omitempty"`
	RoomNow *int64 `json:"roomNow,omitempty"`
	// RoomBig is what the contents of big files may still take (bigFilesPercent); nil from a router that keeps none.
	RoomBig *int64 `json:"roomBig,omitempty"`
}

// BlobPutResponse is PUT /v1/blobs/{sha256}.
type BlobPutResponse struct {
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Existed bool   `json:"existed"`
}

// BlobBatchItem is one manifest item of POST /v1/blobs/batch.
type BlobBatchItem struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// BlobBatchManifest is the JSON manifest of a blob batch body.
type BlobBatchManifest struct {
	Items []BlobBatchItem `json:"items"`
}

// BlobBatchResult is one item result.
type BlobBatchResult struct {
	SHA256 string `json:"sha256"`
	Status string `json:"status"` // stored, existed, digest_mismatch
}

// BlobBatchResponse is POST /v1/blobs/batch.
type BlobBatchResponse struct {
	Results []BlobBatchResult `json:"results"`
}

// IndexPage is GET /v1/ns/{ns}/index (entries with chunks).
type IndexPage struct {
	AsOfSeq    int64   `json:"asOfSeq"`
	Entries    []Entry `json:"entries"`
	NextCursor *string `json:"nextCursor"`
	// Gone are the signed deletes of the paths that the page covers and that have no entry, in the order of the paths
	// (state.md §18.6). A path that is in neither says nothing.
	Gone []SignedGone `json:"gone,omitempty"`
	// Kept are the folders of this space that are kept on one computer, only for a server: nothing at or below them is in the
	// answer (keep-here.md §5).
	Kept []string `json:"kept,omitempty"`
}

// SignedGone is all that is left of a deleted path: its signed delete (files-api.md §8.10). An item of details.conflicts of a
// 409 has one as "gone".
type SignedGone struct {
	Path   string       `json:"path"`
	Signed ChangeSigned `json:"signed"`
}

// EntriesPage is GET /v1/ns/{ns}/entries (entries without chunks).
type EntriesPage struct {
	Dir        Entry   `json:"dir"`
	Entries    []Entry `json:"entries"`
	Locks      []Lock  `json:"locks"`
	NextCursor *string `json:"nextCursor"`
	// AsOfSeq is the namespace head the page was read at (absent from older routers).
	AsOfSeq *int64 `json:"asOfSeq,omitzero"`
}

// LocksResponse is GET /v1/ns/{ns}/locks.
type LocksResponse struct {
	Locks []Lock `json:"locks"`
}

// CreateLockRequest is POST /v1/ns/{ns}/locks (advisory locks; WebDAV locks come from B3).
type CreateLockRequest struct {
	Path          string     `json:"path"`
	Depth         LockDepth  `json:"depth,omitempty"`
	Scope         LockScope  `json:"scope,omitempty"`
	Reason        LockReason `json:"reason"`
	Informational *bool      `json:"informational,omitzero"`
	TimeoutS      *int64     `json:"timeoutS,omitzero"`
}

// RefreshLockRequest is POST /v1/ns/{ns}/locks/{lockId}/refresh.
type RefreshLockRequest struct {
	TimeoutS *int64 `json:"timeoutS,omitzero"`
}

// ConflictsPage is GET /v1/ns/{ns}/conflicts.
type ConflictsPage struct {
	Items      []Entry `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

// GuardsResponse is GET /v1/guards.
type GuardsResponse struct {
	Guards []GuardConfirmation `json:"guards"`
}

// GuardConfirmResponse is POST /v1/guards/{id}/confirm.
type GuardConfirmResponse struct {
	Guard  GuardConfirmation `json:"guard"`
	Result CommitResult      `json:"result"`
}

// GuardRejectResponse is POST /v1/guards/{id}/reject.
type GuardRejectResponse struct {
	Guard GuardConfirmation `json:"guard"`
}

// SessionsPage is GET /v1/sessions.
type SessionsPage struct {
	Sessions   []SessionSummary `json:"sessions"`
	NextCursor *string          `json:"nextCursor"`
}

// UpdateSessionRequest is PATCH /v1/sessions/{id}; a null title clears the Lunafold title.
type UpdateSessionRequest struct {
	Title    Optional[string] `json:"title,omitzero"`
	Archived *bool            `json:"archived,omitzero"`
	Pinned   *bool            `json:"pinned,omitzero"`
}

// CreateSessionRequest is POST /v1/sessions; with no AgentModeID the session starts in
// DefaultSessionMode (files-api.md §10.3, D-341).
type CreateSessionRequest struct {
	IdempotencyKey string               `json:"idempotencyKey"`
	Agent          string               `json:"agent"`
	SpaceID        string               `json:"spaceId"`
	Cwd            string               `json:"cwd"`
	Prompt         []PromptContentBlock `json:"prompt"`
	AgentModeID    *string              `json:"agentModeId,omitzero"`
	// DeviceID is where the session starts, and runs until the owner picks another device (D-452);
	// empty: what the stored mode says.
	DeviceID string `json:"deviceId,omitempty"`
}

// SessionRequest is a web session-creation request (files-api.md §10.3).
type SessionRequest struct {
	RequestID    string        `json:"requestId"`
	State        string        `json:"state"` // pending, starting, created, failed, cancelled
	PausedReason *PausedReason `json:"pausedReason"`
	SessionID    *string       `json:"sessionId"`
	Error        *ErrorBody    `json:"error"`
	CreatedAt    int64         `json:"createdAt"`
	UpdatedAt    int64         `json:"updatedAt"`
	// SpaceID and Cwd: where the session starts (D-453); empty and nil from an older router.
	SpaceID string  `json:"spaceId,omitempty"`
	Cwd     *string `json:"cwd,omitempty"`
	// Agent is the one it starts; empty from an older router.
	Agent string `json:"agent,omitempty"`
	// Trust is set while the request waits for the owner to trust its folder (pausedReason trust_needed, D-344).
	Trust *TrustCard `json:"trust,omitempty"`
}

// EventsPage is GET /v1/sessions/{id}/events; FirstSeq and LastSeq are 0 when empty.
type EventsPage struct {
	Events        []CanonicalEvent `json:"events"`
	FirstSeq      int64            `json:"firstSeq"`
	LastSeq       int64            `json:"lastSeq"`
	HasMoreBefore bool             `json:"hasMoreBefore"`
	HasMoreAfter  bool             `json:"hasMoreAfter"`
}

// EventKeyInfo is one stored event key.
type EventKeyInfo struct {
	EventKey    string `json:"eventKey"`
	Seq         int64  `json:"seq"`
	ContentHash string `json:"contentHash"`
	Retracted   bool   `json:"retracted"`
}

// EventKeysPage is GET /v1/sessions/{id}/event-keys.
type EventKeysPage struct {
	Keys       []EventKeyInfo `json:"keys"`
	NextCursor *string        `json:"nextCursor"`
}

// ResumeSessionResponse is POST /v1/sessions/{id}/resume.
type ResumeSessionResponse struct {
	Session         SessionSummary `json:"session"`
	UploadRequested bool           `json:"uploadRequested"`
}

// PromptRequest is POST /v1/sessions/{id}/prompt.
type PromptRequest struct {
	IdempotencyKey string               `json:"idempotencyKey"`
	Content        []PromptContentBlock `json:"content"`
}

// PromptResponse answers PromptRequest.
type PromptResponse struct {
	Prompt   QueuedPrompt `json:"prompt"`
	Position int64        `json:"position"`
}

// CancelRequest is POST /v1/sessions/{id}/cancel. With TurnID only that reply is meant (files-api.md §10.7).
type CancelRequest struct {
	TurnID string `json:"turnId,omitempty"`
}

// CancelResponse is its answer.
type CancelResponse struct {
	Sent bool `json:"sent"`
}

// SessionActionResponse is the answer of bring-back and retry. Request is there after a retry of a session that never got its
// first message: it starts another one with it (files-api.md §10.7).
type SessionActionResponse struct {
	Session SessionSummary  `json:"session"`
	Request *SessionRequest `json:"request,omitempty"`
}

// SetAgentModeRequest is the body of POST /v1/sessions/{id}/agent-mode (D-143): the agent's
// permission mode the session changes to; the answer is a SessionActionResponse.
type SetAgentModeRequest struct {
	AgentModeID string `json:"agentModeId"`
}

// ChangeAgentRequest is the body of POST /v1/sessions/{id}/agent: the conversation goes on with another agent
// (files-api.md §10.10); the answer is a SessionActionResponse.
type ChangeAgentRequest struct {
	IdempotencyKey string `json:"idempotencyKey"`
	Agent          string `json:"agent"`
	// When is "turn_end" (a running reply ends first) or "now" (it is cut, as the owner's Stop does).
	When string `json:"when"`
	// Prompt is the owner's first message to the new agent; without one it is told to go on.
	Prompt []PromptContentBlock `json:"prompt,omitempty"`
}

// AddAgentRequest is the body of POST /v1/agents (files-api.md §12.1).
type AddAgentRequest struct {
	Kind string `json:"kind"`
}

// AgentsResponse has the added agents, as in Settings.Agents.
type AgentsResponse struct {
	Agents []string `json:"agents"`
}

// AgentSignInRequest is the body of POST /v1/devices/{id}/agents/{kind}/sign-in: one of AgentAuthStatus.SignIn.
type AgentSignInRequest struct {
	MethodID string `json:"methodId"`
}

// AgentSignInResponse names the computer on which the sign-in opens.
type AgentSignInResponse struct {
	OpensOn string `json:"opensOn"`
}

// AskFirstAgentModes are the agent modes in which the agent asks before every change. A change to
// any other mode of a session a laptop runs needs a web step-up (auth.md §4.4).
var AskFirstAgentModes = []string{"default", "plan"}

// ModeNotChangedTitle is the title of the canonical notice a holder sends when it refuses a
// session.set_mode (stream.md §5).
const ModeNotChangedTitle = "Mode not changed"

// BringBackUnchangedResponse answers a bring-back of a session already on the laptop.
type BringBackUnchangedResponse struct {
	Changed bool `json:"changed"` // always false
}

// BringBackRequest is the optional body of POST /v1/sessions/{id}/bring-back ("Switch to laptop",
// D-129): When is BringBackNow (also when absent) or BringBackTurnEnd.
type BringBackRequest struct {
	When string `json:"when,omitempty"`
}

// RunOnRequest is the body of POST /v1/sessions/{id}/run-on: the owner picks the device the session
// runs on (modes.md §4.1, D-452). When is BringBackNow or BringBackTurnEnd (also when absent).
type RunOnRequest struct {
	DeviceID string `json:"deviceId"`
	When     string `json:"when,omitempty"`
}

// Timings of a pick: now stops a running reply where it runs and continues it on the picked device;
// turn_end lets the reply finish there first (now when no reply runs).
const (
	BringBackNow     = "now"
	BringBackTurnEnd = "turn_end"
)

// SelectedOutcome is the ACP selected outcome.
type SelectedOutcome struct {
	Outcome  string `json:"outcome"` // "selected"
	OptionID string `json:"optionId"`
}

// PermissionAnswerRequest is POST /v1/sessions/{id}/permissions/{requestId}.
type PermissionAnswerRequest struct {
	Outcome SelectedOutcome `json:"outcome"`
}

// ElicitationAnswer is accept (with Content), decline or cancel.
type ElicitationAnswer struct {
	Action  string          `json:"action"`
	Content json.RawMessage `json:"content,omitzero"`
}

// ElicitationAnswerRequest is POST /v1/sessions/{id}/elicitations/{requestId}.
type ElicitationAnswerRequest struct {
	Response ElicitationAnswer `json:"response"`
}

// AnswerResponse answers permission and elicitation answers.
type AnswerResponse struct {
	Resolved bool `json:"resolved"` // always true
}

// Presence of a device.
type Presence string

const (
	PresenceOnline   Presence = "online"
	PresenceSleeping Presence = "sleeping"
	PresenceOffline  Presence = "offline"
)

// Device (files-api.md §12).
type Device struct {
	DeviceID          string            `json:"deviceId"`
	Kind              DeviceKind        `json:"kind"`
	Name              string            `json:"name"`
	Primary           bool              `json:"primary"`
	CreatedAt         int64             `json:"createdAt"`
	LastSeenAt        *int64            `json:"lastSeenAt"`
	Presence          Presence          `json:"presence"`
	AppVersion        *string           `json:"appVersion"`
	OS                *OS               `json:"os"`
	Arch              *Arch             `json:"arch"`
	Agents            []AgentAuthStatus `json:"agents"`
	ClaudeCodeVersion *string           `json:"claudeCodeVersion"`
	RevokedAt         *int64            `json:"revokedAt"`
	// SealKey is the public half of the device's seal key; empty for a device that has none (values.md §3).
	SealKey string `json:"sealKey,omitempty"`
	// Hardware and DiskFreeBytes are what the device said in its last device.status (files-api.md §12).
	Hardware      *Hardware  `json:"hardware,omitempty"`
	DiskFreeBytes *int64     `json:"diskFreeBytes,omitempty"`
	GPU           *GPUReport `json:"gpu,omitempty"`
	// AddedBy is the computer that let this server in (auth.md §3.1), and AddedVia is how it came in; empty for any other
	// device.
	AddedBy  string `json:"addedBy,omitempty"`
	AddedVia AddVia `json:"addedVia,omitempty"`
	// Capabilities are those of its last hello, also one that the router does not know; nil from a router that does not tell.
	Capabilities []Capability `json:"capabilities,omitzero"`
	// Restore is what it said in its last device.status (stream.md §7.6).
	Restore *RestoreReport `json:"restore,omitempty"`
	// Asleep: a computer whose last word was that it sleeps, also when its connection has ended since; false after a shutdown.
	Asleep bool `json:"asleep,omitempty"`
	// FileSync is how far it is behind and why; nil for a device that never reported and for a removed one.
	FileSync *DeviceSync `json:"fileSync,omitempty"`
	// KeptHere is how many folders this computer keeps that the router never had (keep-here.md §5).
	KeptHere *int `json:"keptHere,omitempty"`
	// WaitsForYes is of a server without the person's yes to the whole folder: it gets nothing (whole-folder.md §1).
	WaitsForYes *WaitsForYes `json:"waitsForYes,omitempty"`
}

// WaitsForYes is Device.WaitsForYes.
type WaitsForYes struct {
	// Address is for `npx lunafold add`; empty where no computer added the server over SSH, and for a server's token.
	Address string `json:"address,omitempty"`
}

// NoRoom is a folder that is larger than MachineSpaceMaxPercent of the free room of a server's disk.
type NoRoom struct {
	SpaceBytes int64 `json:"spaceBytes"`
	FreeBytes  int64 `json:"freeBytes"`
}

// ServerGets is all folders together, as the router has them: without private projects, which it never gets.
type ServerGets struct {
	// Projects are those that are there, without worktrees and without the linked folder itself.
	Projects int64 `json:"projects"`
	Bytes    int64 `json:"bytes"`
}

// DeviceSyncState is DeviceSync.State. A reader takes one that it does not know as DeviceUnknown.
type DeviceSyncState string

const (
	DeviceInSync        DeviceSyncState = "in_sync"
	DeviceMoving        DeviceSyncState = "moving"
	DeviceWaiting       DeviceSyncState = "waiting"
	DevicePaused        DeviceSyncState = "paused"
	DeviceError         DeviceSyncState = "error"
	DeviceFolderMissing DeviceSyncState = "folder_missing"
	DeviceBehind        DeviceSyncState = "behind"
	DeviceUnknown       DeviceSyncState = "unknown"
)

// DeviceSyncProblem is a SyncProblem with its folder.
type DeviceSyncProblem struct {
	SpaceID string `json:"spaceId"`
	SyncProblem
}

// DeviceAgentFiles are an agent's own files on a device that are not level.
type DeviceAgentFiles struct {
	Agent     string          `json:"agent"`
	State     DeviceSyncState `json:"state"`
	Up        int64           `json:"up"`
	Down      int64           `json:"down"`
	ErrorCode ErrorCode       `json:"errorCode,omitempty"`
}

// DeviceSync is how far a device is behind and why, worked out by the router (files-api.md §12, D-682).
type DeviceSync struct {
	ReportedAt   int64           `json:"reportedAt"`
	State        DeviceSyncState `json:"state"`
	Up           int64           `json:"up"`                // changes there that the router lacks
	Down         int64           `json:"down"`              // changes that the device lacks
	SpaceID      string          `json:"spaceId,omitempty"` // the folder that State is about
	OldestUpAt   *int64          `json:"oldestUpAt,omitempty"`
	BehindSince  *int64          `json:"behindSince,omitempty"` // of the first change that it lacks
	LastSyncAt   *int64          `json:"lastSyncAt,omitempty"`
	PausedUntil  *int64          `json:"pausedUntil,omitempty"`
	PausedReason SyncPauseReason `json:"pausedReason,omitempty"`
	ErrorCode    ErrorCode       `json:"errorCode,omitempty"`
	Waiting      *SyncWaiting    `json:"waiting,omitempty"`
	// Problems have names of files: a device token gets only their count.
	Problems     []DeviceSyncProblem `json:"problems,omitempty"`
	ProblemCount *int64              `json:"problemCount,omitempty"`
	AgentFiles   []DeviceAgentFiles  `json:"agentFiles,omitempty"`
	// NoRoom: the server took nothing of the folder, since it does not fit (whole-folder.md §3).
	NoRoom *NoRoom `json:"noRoom,omitempty"`
}

// DevicesResponse is GET /v1/devices.
type DevicesResponse struct {
	Devices []Device `json:"devices"`
}

// CreateDeviceRequest is POST /v1/devices.
type CreateDeviceRequest struct {
	Kind DeviceKind `json:"kind"`
	Name string     `json:"name"`
}

// DeviceTokenResponse is a device with its new token.
type DeviceTokenResponse struct {
	Device Device `json:"device"`
	Token  string `json:"token"`
}

// UpdateDeviceRequest is PATCH /v1/devices/{id}.
type UpdateDeviceRequest struct {
	Name string `json:"name,omitempty"`
}

// TokenResponse is a rotated device token.
type TokenResponse struct {
	Token string `json:"token"`
}

// AdminTokenResponse is a new admin token.
type AdminTokenResponse struct {
	Token string `json:"token"`
}

// AddVia is how a new server is added: by a computer over SSH, or by a line pasted on the server (machine.md §6.6, §6.7).
type AddVia string

const (
	AddViaSSH  AddVia = "ssh"
	AddViaLine AddVia = "line"
)

// EnrollForNew in CreateEnrollmentCodeRequest.For asks for a code that lets a new server in and nothing else.
const EnrollForNew = "new"

// CreateEnrollmentCodeRequest is POST /v1/enrollment-codes. Without For it is an admin's code, for the server
// DeviceID or for a new one while there is none (auth.md §3); with it the code is for a new server only (§3.1).
type CreateEnrollmentCodeRequest struct {
	Kind string `json:"kind"` // "machine"
	// Name is empty only for a line: the server's own name counts.
	Name string `json:"name,omitempty"`
	// DeviceID is the server that gets a new token; only without For, and needed when the router has several.
	DeviceID string `json:"deviceId,omitempty"`
	For      string `json:"for,omitempty"` // EnrollForNew
	Via      AddVia `json:"via,omitempty"`
	// Address is what the owner typed for ssh; only with AddViaSSH.
	Address string `json:"address,omitempty"`
	// WholeFolder: the person said yes to the whole folder on that server (whole-folder.md §1); only with AddViaSSH.
	WholeFolder bool `json:"wholeFolder,omitempty"`
}

// EnrollmentCodeResponse answers CreateEnrollmentCodeRequest, and is what `lunafold add --code` prints (machine.md §6.7).
type EnrollmentCodeResponse struct {
	Code      string `json:"code"`
	ExpiresAt int64  `json:"expiresAt"`
	// DeviceID is the server that an admin's code is for; empty for a code that makes a new one.
	DeviceID string `json:"deviceId,omitempty"`
	// AddID is there for a new server.
	AddID string `json:"addId,omitempty"`
	// Command is the line to paste, with the code in it; only with AddViaLine.
	Command string `json:"command,omitempty"`
}

// EnrollRequest is POST /v1/enroll.
type EnrollRequest struct {
	Code       string `json:"code"`
	AppVersion string `json:"appVersion"`
	OS         OS     `json:"os"`
	Arch       Arch   `json:"arch"`
	// Claim is 32 random bytes of the server's own, base64url (auth.md §3.1).
	Claim string `json:"claim,omitempty"`
	// Hostname is the server's own name, cut to a device name.
	Hostname string `json:"hostname,omitempty"`
}

// EnrollResponse answers EnrollRequest.
type EnrollResponse struct {
	DeploymentID string `json:"deploymentId"`
	Device       Device `json:"device"`
	Token        string `json:"token"`
}

// EnrollWaitingResponse is the 202 of POST /v1/enroll: the owner has not answered yet, and the same code and claim ask
// again (auth.md §3.1).
type EnrollWaitingResponse struct {
	Waiting bool `json:"waiting"` // always true
	// Word is what this server shows on its console, the same at every request of its claim.
	Word         string `json:"word"`
	RetryAfterMs int64  `json:"retryAfterMs"`
	// ExpiresAt is when the code ends.
	ExpiresAt int64 `json:"expiresAt"`
}

// EnrollCheckRequest is POST /v1/enroll/check: whether this code would let a server in now. Asking changes nothing.
type EnrollCheckRequest struct {
	Code string `json:"code"`
}

// AnswerAddRequest is POST /v1/adds/{id}/answer: the owner's answer to the question that names the word.
type AnswerAddRequest struct {
	Yes bool `json:"yes"`
}

// ServerAddState is where an add is (auth.md §3.1).
type ServerAddState string

const (
	ServerAddWaiting ServerAddState = "waiting"
	ServerAddAsks    ServerAddState = "asks"
	ServerAddStopped ServerAddState = "stopped"
)

// ServerAdd is a new server that is not there yet (auth.md §3.1); it never holds a code or a claim.
type ServerAdd struct {
	AddID string         `json:"addId"`
	Via   AddVia         `json:"via"`
	State ServerAddState `json:"state"`
	// Name is nil for a line that no server has used.
	Name *string `json:"name"`
	// Address is what the owner typed for ssh; only with AddViaSSH.
	Address string `json:"address,omitempty"`
	// By is the computer that adds it; empty for a line of the web app.
	By string `json:"by,omitempty"`
	// DeviceID is the server among the devices, from when it was let in until its first hello.
	DeviceID string `json:"deviceId,omitempty"`
	// Word is there while State is ServerAddAsks.
	Word      string `json:"word,omitempty"`
	CreatedAt int64  `json:"createdAt"`
	// ExpiresAt is when its code ends.
	ExpiresAt int64 `json:"expiresAt"`
}

// AddHubAnswer is the one JSON object of `lunafold add --hub` (machine.md §6.7).
type AddHubAnswer struct {
	Hub string `json:"hub"`
	// Connects is DeploymentStatus.Connects as it came, never nil.
	Connects []string `json:"connects"`
	// Server is the server that DeploymentStatus.Machine is; nil when the hub has none.
	Server *AddHubServer `json:"server,omitempty"`
	// Servers is every server that the hub has, in the order of DeploymentStatus.Machines.
	Servers []AddHubServer `json:"servers,omitempty"`
	// Folder is DeploymentStatus.Folder: what a server gets.
	Folder *ServerGets `json:"folder,omitempty"`
}

// AddHubServer is a server in an AddHubAnswer.
type AddHubServer struct {
	DeviceID string       `json:"deviceId"`
	Name     string       `json:"name"`
	State    MachineState `json:"state"`
	// SignedIn are the agents of which the hub knows that they are signed in there. A program from before leaves it out.
	SignedIn []string `json:"signedIn,omitzero"`
	// NoPlan is why the server has no Stop (power.md §4); empty for one that has, and before its first report.
	NoPlan NoPlan `json:"noPlan,omitempty"`
	// GPU is of a server with one.
	GPU *GPUReport `json:"gpu,omitempty"`
	// WaitsForYes: it has not the person's yes to the whole folder yet (Device.WaitsForYes).
	WaitsForYes bool `json:"waitsForYes,omitempty"`
}

// The codes of an AddFailure that the program makes itself; any other is the hub's own.
const (
	AddErrNotSetUp  = "not_set_up"
	AddErrHubTooOld = "hub_too_old"
	AddErrNoHub     = "no_hub"
	// AddErrServerThere is what no program says any more (D-616).
	AddErrServerThere = "server_there"
)

// AddFailure is what `lunafold add --hub` and `--code` answer when they cannot (machine.md §6.7). It never crosses the
// network, so its codes are not in the catalog of files-api.md §3.
type AddFailure struct {
	Error AddFailureError `json:"error"`
}

// AddFailureError is the inside of an AddFailure.
type AddFailureError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// Server is the server that the hub has, with AddErrServerThere, which no program says any more.
	Server string `json:"server,omitempty"`
}

// MachineState (files-api.md §13).
type MachineState string

const (
	MachineNotConfigured MachineState = "not_configured"
	MachineStopped       MachineState = "stopped"
	MachineStarting      MachineState = "starting"
	MachineReady         MachineState = "ready"
	MachineDraining      MachineState = "draining"
	MachineStopping      MachineState = "stopping"
	MachineFailed        MachineState = "failed"
	MachineOffline       MachineState = "offline"
)

// MachineRetry is the next automatic start attempt.
type MachineRetry struct {
	Attempt int64 `json:"attempt"`
	NextAt  int64 `json:"nextAt"`
}

// MachineStatus is GET /v1/machine.
type MachineStatus struct {
	Provider          string        `json:"provider"` // fly, own, local, none
	State             MachineState  `json:"state"`
	Size              *SizeOption   `json:"size"`
	Region            *string       `json:"region"`
	DeviceID          *string       `json:"deviceId"`
	Image             *string       `json:"image"`
	ClaudeCodeVersion *string       `json:"claudeCodeVersion"`
	StartedAt         *int64        `json:"startedAt"`
	LastError         *ErrorBody    `json:"lastError"`
	Retry             *MachineRetry `json:"retry"`
	AlwaysOn          bool          `json:"alwaysOn"`
	UsageToday        *MachineUsage `json:"usageToday,omitempty"`
	// SettingUp is set only while State is starting because the connected runner is still setting up (modes.md §8).
	SettingUp bool `json:"settingUp,omitempty"`
	// Power is an own machine's Stop and Start (power.md §14); nil before its first report and from an older router.
	Power *MachinePower `json:"power,omitempty"`
}

// MachineUsage is the UTC-day usage counted against machineDailyRunMaxS and apiSpendDailyMaxUsd.
type MachineUsage struct {
	Day        string  `json:"day"` // YYYY-MM-DD (UTC)
	RunS       int64   `json:"runS"`
	APICostUsd float64 `json:"apiCostUsd"`
}

// MachineSizesResponse is GET /v1/machine/sizes.
type MachineSizesResponse struct {
	Sizes   []SizeOption `json:"sizes"`
	Current SizeID       `json:"current"`
}

// MachineStopRequest is POST /v1/machine/stop.
type MachineStopRequest struct {
	Force *bool `json:"force,omitzero"`
}

// MachineResizeRequest is POST /v1/machine/resize.
type MachineResizeRequest struct {
	Size  SizeID `json:"size"`
	Force *bool  `json:"force,omitzero"`
}

// ForwardState is the state of a forward (stream.md §12.1); a reader treats an unknown value as ForwardWaiting.
type ForwardState string

const (
	// ForwardWaiting: a device is away, or nothing listens on the port; nobody keeps a tunnel for it.
	ForwardWaiting ForwardState = "waiting"
	// ForwardOpening: the program listens, and the laptop has not said yet that it does.
	ForwardOpening ForwardState = "opening"
	// ForwardOpen: the laptop listens on LocalPort.
	ForwardOpen ForwardState = "open"
)

// Forward is a port of a machine that the owner opened on a laptop (stream.md §7.8).
type Forward struct {
	ForwardID string `json:"forwardId"`
	MachineID string `json:"machineId"`
	Port      int    `json:"port"`
	// DeviceID is the laptop that listens; LocalPort the port there, nil until it listened once.
	DeviceID  string       `json:"deviceId"`
	LocalPort *int         `json:"localPort"`
	State     ForwardState `json:"state"`
	CreatedAt int64        `json:"createdAt"`
}

// MachinePorts are one machine's listening ports; Ports is nil while it is not online or does not say.
type MachinePorts struct {
	DeviceID string          `json:"deviceId"`
	Name     string          `json:"name"`
	Online   bool            `json:"online"`
	Ports    []ListeningPort `json:"ports"`
}

// PortsStatus is GET /v1/ports (router and control socket) and DeploymentStatus.Ports (files-api.md §13.1). PausedUntil
// is set while the Free plan's day has no room for forwarding (stream.md §12.5).
type PortsStatus struct {
	Machines    []MachinePorts `json:"machines"`
	Forwards    []Forward      `json:"forwards"`
	PausedUntil *int64         `json:"pausedUntil"`
}

// CreateForwardRequest is POST /v1/forwards. MachineID empty: the deployment's machine; DeviceID is the laptop that
// listens, which a laptop leaves out (files-api.md §13.1).
type CreateForwardRequest struct {
	Port      int    `json:"port"`
	MachineID string `json:"machineId,omitempty"`
	DeviceID  string `json:"deviceId,omitempty"`
}

// ModeResponse is GET and PUT /v1/mode (router and control socket).
type ModeResponse struct {
	Mode      Mode  `json:"mode"`
	ChangedAt int64 `json:"changedAt"`
}

// SetModeRequest is PUT /v1/mode.
type SetModeRequest struct {
	Mode Mode `json:"mode"`
}

// NamespaceHead is one namespace in SyncOverview.
type NamespaceHead struct {
	Namespace    string `json:"namespace"`
	HeadSeq      int64  `json:"headSeq"`
	TrackedFiles int64  `json:"trackedFiles"`
	TotalBytes   int64  `json:"totalBytes"`
}

// SyncOverview is the sync part of DeploymentStatus.
type SyncOverview struct {
	Namespaces []NamespaceHead `json:"namespaces"`
}

// SessionCounts counts sessions by state.
type SessionCounts struct {
	Total              int64 `json:"total"`
	Running            int64 `json:"running"`
	AwaitingPermission int64 `json:"awaitingPermission"`
	Paused             int64 `json:"paused"`
	Error              int64 `json:"error"`
}

// DeploymentStatus is GET /v1/status (files-api.md §14.1).
type DeploymentStatus struct {
	DeploymentID  string   `json:"deploymentId"`
	RouterVersion string   `json:"routerVersion"`
	Protocol      int      `json:"protocol"`
	ServerTime    int64    `json:"serverTime"`
	Mode          Mode     `json:"mode"`
	Settings      Settings `json:"settings"`
	Caps          Caps     `json:"caps"`
	Devices       []Device `json:"devices"`
	// Machine is, of several own servers, the oldest that has said hello, or the oldest of all.
	Machine MachineStatus `json:"machine"`
	// Machines is every own server, each with its DeviceID. Nil while there is none and for a provider's machine.
	Machines []MachineStatus     `json:"machines,omitempty"`
	Spaces   []Space             `json:"spaces"`
	Sync     SyncOverview        `json:"sync"`
	Guards   []GuardConfirmation `json:"guards"`
	Sessions SessionCounts       `json:"sessions"`
	Warnings []Warning           `json:"warnings"`
	// OwnerYes is nil when none stands.
	OwnerYes *OwnerYesStatus `json:"ownerYes,omitempty"`
	// Storage is absent from a router older than D-505, whose files are in a bucket.
	Storage *StorageStatus `json:"storage,omitempty"`
	// Passkeys says whether somebody can sign in with a passkey. Nil: a hub from before D-643.
	Passkeys *PasskeysStatus `json:"passkeys,omitempty"`
	// Connects is what can be connected now: `computer`, `server`, `line` (files-api.md §14.1). Nil: a hub from before.
	Connects []string `json:"connects,omitzero"`
	// Adds are the new servers that are not there yet, the newest first.
	Adds []ServerAdd `json:"adds,omitempty"`
	// Joins are the computers that ask to join, the newest first (auth.md §4.7).
	Joins []JoinRequest `json:"joins,omitempty"`
	// Ports is nil from an older router.
	Ports *PortsStatus `json:"ports,omitzero"`
	// AgentSessions says that the router runs sessions of our own (config.md §3). False: off, or an older router.
	AgentSessions bool `json:"agentSessions,omitempty"`
	// Awake is what a test woke beside sessions of our own; nil in this version (launch.md §2). Only the page follows it.
	Awake []Feature `json:"awake,omitempty"`
	// List is the number of the newest signed list of machines (trust.md §3); 0 while the hub has none. Only the page follows it.
	List int64 `json:"list,omitempty"`
	// Jobs are what waits or runs on the devices, or ended lately (jobs.md §10).
	Jobs []JobView `json:"jobs,omitempty"`
	// Folder is what a server gets with the person's yes. Nil: a hub from before, which asks for none (whole-folder.md §1).
	Folder *ServerGets `json:"folder,omitempty"`
}

// Server is the state of the own server with this device id: from Machines, else Machine, which is all that there is of a
// provider's machine. Nil when neither has it.
func (s *DeploymentStatus) Server(id string) *MachineStatus {
	for i := range s.Machines {
		if m := &s.Machines[i]; m.DeviceID != nil && *m.DeviceID == id {
			return m
		}
	}
	if s.Machine.DeviceID != nil && *s.Machine.DeviceID == id {
		return &s.Machine
	}
	return nil
}

// PasskeysStatus is DeploymentStatus.Passkeys; Newest is nil while there is no passkey (auth.md §3).
type PasskeysStatus struct {
	Newest *PasskeyNote `json:"newest"`
}

// PasskeyNote is a passkey's name, which the page that made it chose, and when it was made.
type PasskeyNote struct {
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
}

// OwnerYesStatus is the owner's yes that stands: when he gave it and the modes it covers, by agent kind (auth.md §4.5).
type OwnerYesStatus struct {
	At    int64               `json:"at"`
	Modes map[string][]string `json:"modes"`
	// RefusedBy are the devices that refused one of the modes since then and took none after.
	RefusedBy []string `json:"refusedBy,omitempty"`
}

// StorageKind says where the contents of files are (files-api.md §14.1).
type StorageKind string

const (
	StorageOwn StorageKind = "do" // the router's own storage (state.md §2.4)
	StorageR2  StorageKind = "r2"
	StorageS3  StorageKind = "s3"
)

// StorageStatus is DeploymentStatus.Storage.
type StorageStatus struct {
	// Kind is where the files are, also when the deploy names another storage.
	Kind      StorageKind `json:"kind"`
	UsedBytes int64       `json:"usedBytes"`
	// Own: beside its bucket the deployment has a storage of its own.
	Own bool `json:"own,omitempty"`
	// WrongDeploy: the deploy that runs does not name the storage that has the files, so contents answer 503 until setup
	// deploys again.
	WrongDeploy bool `json:"wrongDeploy,omitempty"`

	Move    *StorageMove    `json:"move,omitempty"`
	Waiting *StorageWaiting `json:"waiting,omitempty"`
	// Full: the router refuses every upload of a device for its room, also one that cannot wait.
	Full bool `json:"full,omitempty"`
	// HistoryFrom: earlier versions that were replaced before this time gave way (state.md §7.2); nil when none did.
	HistoryFrom *int64 `json:"historyFrom,omitempty"`
}

// StorageMove is the copy of the router's own storage to the deployment's bucket (state.md §2.4).
type StorageMove struct {
	CopiedBytes int64 `json:"copiedBytes"`
	TotalBytes  int64 `json:"totalBytes"`
}

// HealthResponse is GET /v1/health.
type HealthResponse struct {
	OK bool `json:"ok"` // always true
	// Version and DurableObject ("ok") only for authenticated callers.
	Version       string `json:"version,omitempty"`
	DurableObject string `json:"durableObject,omitempty"`
}

// BootstrapLaptop is the laptop part of BootstrapRequest.
type BootstrapLaptop struct {
	Name       string `json:"name"`
	AppVersion string `json:"appVersion"`
	OS         OS     `json:"os"`
	Arch       Arch   `json:"arch"`
}

// BootstrapSpace is the first space of BootstrapRequest.
type BootstrapSpace struct {
	Name            string `json:"name"`
	CaseInsensitive bool   `json:"caseInsensitive"`
}

// BootstrapMachine is the machine part of BootstrapRequest.
type BootstrapMachine struct {
	Provider string `json:"provider"` // fly, own, none
	Name     string `json:"name"`
}

// BootstrapRequest is POST /v1/bootstrap; Space and Machine are required unless Recover.
type BootstrapRequest struct {
	Laptop  BootstrapLaptop   `json:"laptop"`
	Space   *BootstrapSpace   `json:"space,omitzero"`
	Machine *BootstrapMachine `json:"machine,omitzero"`
	Recover *bool             `json:"recover,omitzero"`
	// With Recover, what it does with the passkeys that exist (auth.md §6): none (it goes through only while there is
	// none) or delete; empty: they stay.
	Passkeys string `json:"passkeys,omitempty"`
}

// MachineEnrollment is the own-machine enrollment code of a bootstrap.
type MachineEnrollment struct {
	EnrollmentCode string `json:"enrollmentCode"`
	ExpiresAt      int64  `json:"expiresAt"`
}

// BootstrapMachineResult is BootstrapResponse.machine: a DeviceTokenResponse (fly) or a
// MachineEnrollment (own); the field is null for none and on recovery.
type BootstrapMachineResult struct {
	Device         *Device `json:"device,omitzero"`
	Token          string  `json:"token,omitempty"`
	EnrollmentCode string  `json:"enrollmentCode,omitempty"`
	ExpiresAt      *int64  `json:"expiresAt,omitzero"`
}

// BootstrapResponse answers BootstrapRequest.
type BootstrapResponse struct {
	DeploymentID string                  `json:"deploymentId"`
	Laptop       DeviceTokenResponse     `json:"laptop"`
	Admin        AdminTokenResponse      `json:"admin"`
	Machine      *BootstrapMachineResult `json:"machine"`
	Space        Space                   `json:"space"`
}

// SetupCodeResponse is POST /v1/setup-codes.
type SetupCodeResponse struct {
	Code      string `json:"code"`
	URL       string `json:"url"`
	ExpiresAt int64  `json:"expiresAt"`
}

// RegisterOptionsRequest is POST /v1/auth/register/options.
type RegisterOptionsRequest struct {
	SetupCode string `json:"setupCode,omitempty"`
}

// RegisterOptionsResponse answers RegisterOptionsRequest.
type RegisterOptionsResponse struct {
	CeremonyID  string                                 `json:"ceremonyId"`
	OptionsJSON PublicKeyCredentialCreationOptionsJSON `json:"optionsJSON"`
}

// RegisterVerifyRequest is POST /v1/auth/register/verify.
type RegisterVerifyRequest struct {
	CeremonyID string                   `json:"ceremonyId"`
	Response   RegistrationResponseJSON `json:"response"`
	Name       string                   `json:"name,omitempty"`
}

// RegisterVerifyResponse answers RegisterVerifyRequest.
type RegisterVerifyResponse struct {
	Passkey    Passkey    `json:"passkey"`
	WebSession WebSession `json:"webSession"`
}

// LoginOptionsResponse is POST /v1/auth/login/options.
type LoginOptionsResponse struct {
	CeremonyID  string                                `json:"ceremonyId"`
	OptionsJSON PublicKeyCredentialRequestOptionsJSON `json:"optionsJSON"`
	// Statement, with OwnerYes or when OwnerKey was taken, is the text whose SHA-256 is the challenge (auth.md §4.6);
	// without it the assertion is no yes.
	Statement string `json:"statement,omitempty"`
	// OwnerKey is there at a step-up and a yes, unless owner's keys are switched off (values.md §11.2).
	OwnerKey *OwnerKeyAsk `json:"ownerKey,omitempty"`
}

// LoginOptionsRequest is the body of POST /v1/auth/login/options; StepUp re-verifies inside the
// current web session (auth.md §4.4). OwnerYes, only with it: the assertion is the owner's yes to
// OwnerYesModes too (auth.md §4.5). OwnerKey, only with it, is the public half of a key that the page has just made;
// OpenOwnerKey, only with it and alone, asks a passkey that has a key, to open it (values.md §11).
type LoginOptionsRequest struct {
	StepUp       bool   `json:"stepUp,omitempty"`
	OwnerYes     bool   `json:"ownerYes,omitempty"`
	OwnerKey     string `json:"ownerKey,omitempty"`
	OpenOwnerKey bool   `json:"openOwnerKey,omitempty"`
}

// AdminTokenRequestCreateRequest is POST /v1/admin-token-requests (laptop device token).
type AdminTokenRequestCreateRequest struct {
	Purpose string `json:"purpose"`
}

// AdminTokenRequestApproveRequest is POST /v1/admin-token-requests/{id}/approve (web + step-up).
type AdminTokenRequestApproveRequest struct {
	UserCode string `json:"userCode"`
}

// AdminTokenRequest is a device-authorization style admin token request (auth.md §5). Token and
// TokenExpiresAt appear only in the one read that moves the request to "delivered".
type AdminTokenRequest struct {
	RequestID      string `json:"requestId"`
	DeviceID       string `json:"deviceId"`
	Purpose        string `json:"purpose"`
	UserCode       string `json:"userCode,omitempty"` // only for the requesting laptop, never in a web read
	VerifyURL      string `json:"verifyUrl"`
	State          string `json:"state"` // pending, approved, delivered, denied, expired
	CreatedAt      int64  `json:"createdAt"`
	ExpiresAt      int64  `json:"expiresAt"`
	Token          string `json:"token,omitempty"`
	TokenExpiresAt *int64 `json:"tokenExpiresAt,omitempty"`
}

// LoginVerifyRequest is POST /v1/auth/login/verify.
type LoginVerifyRequest struct {
	CeremonyID string `json:"ceremonyId"`
	// Response never has what an extension answered: prf opens the owner's key (values.md §11.2).
	Response AuthenticationResponseJSON `json:"response"`
	// OwnerKey comes after "keep"; without it the router keeps no owner's key.
	OwnerKey *OwnerKeyWrap `json:"ownerKey,omitempty"`
}

// OwnerKeyWrap is the private half of an owner's key, wrapped with what the passkey's prf answered (values.md §11.2).
type OwnerKeyWrap struct {
	Wrapped string `json:"wrapped"`
}

// WebSessionResponse answers LoginVerifyRequest.
type WebSessionResponse struct {
	WebSession WebSession `json:"webSession"`
}

// MeResponse is GET /v1/auth/me.
type MeResponse struct {
	WebSession WebSession `json:"webSession"`
	PasskeyID  string     `json:"passkeyId"`
}

// PasskeysResponse is GET /v1/passkeys.
type PasskeysResponse struct {
	Passkeys []Passkey `json:"passkeys"`
}

// UpdatePasskeyRequest is PATCH /v1/passkeys/{id}.
type UpdatePasskeyRequest struct {
	Name string `json:"name"`
}

// WebSessionsResponse is GET /v1/web-sessions.
type WebSessionsResponse struct {
	WebSessions []WebSession `json:"webSessions"`
}

// AppPasswordsResponse is GET /v1/app-passwords.
type AppPasswordsResponse struct {
	AppPasswords []AppPassword `json:"appPasswords"`
}

// CreateAppPasswordRequest is POST /v1/app-passwords; Spaces nil = all spaces.
type CreateAppPasswordRequest struct {
	Name     string   `json:"name"`
	Spaces   []string `json:"spaces"`
	ReadOnly *bool    `json:"readOnly,omitzero"`
}

// CreateAppPasswordResponse shows the password once.
type CreateAppPasswordResponse struct {
	AppPassword AppPassword `json:"appPassword"`
	Password    string      `json:"password"`
}
