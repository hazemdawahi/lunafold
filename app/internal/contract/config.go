package contract

import (
	"regexp"
	"strconv"
	"strings"
)

// Types of contracts/schema/config.json (config.md).

// Mode is where a new session starts that names no device; it moves none, and the router reads auto as
// laptop (modes.md §1, D-451).
type Mode string

const (
	ModeAuto   Mode = "auto"
	ModeLaptop Mode = "laptop"
	ModeCloud  Mode = "cloud"
)

// PathMode (config.md §6, state.md §15).
type PathMode string

const (
	PathModeMirror  PathMode = "mirror"
	PathModeRewrite PathMode = "rewrite"
)

// Plan is the Cloudflare plan (config.md §8).
type Plan string

const (
	PlanFree Plan = "free"
	PlanPaid Plan = "paid"
)

// LogLevel (config.md §1).
type LogLevel string

const (
	LogDebug LogLevel = "debug"
	LogInfo  LogLevel = "info"
	LogWarn  LogLevel = "warn"
	LogError LogLevel = "error"
)

// KeychainAccount is a Keychain account under service "lunafold" (config.md §2). Only the device token and the keys that the
// owner gave for an agent are stored: admin tokens stay in memory and Fly tokens are never kept (SEC-4).
type KeychainAccount string

const KeychainDeviceToken KeychainAccount = "device-token"

const agentKeyAccount = "agent-key-"

// AgentKeyAccount keeps the key of one agent for one of its variables (agent-profiles.md §2.1), such as
// agent-key-opencode-OPENAI_API_KEY.
func AgentKeyAccount(kind, env string) KeychainAccount {
	return KeychainAccount(agentKeyAccount + kind + "-" + env)
}

// ForAgentKey reports whether a is an AgentKeyAccount.
func (a KeychainAccount) ForAgentKey() bool { return agentKeyForm.MatchString(string(a)) }

var agentKeyForm = regexp.MustCompile(`^` + agentKeyAccount + `[a-z][a-z0-9]{1,31}-[A-Z][A-Z0-9_]{0,63}$`)

// Settings are the owner settings (config.md §6). Never-synced overrides are laptop-local
// (LocalSpace.NeverSyncOverrides), never a deployment setting.
type Settings struct {
	Mode                      Mode     `json:"mode"`
	PathMode                  PathMode `json:"pathMode"`
	SessionRecentDays         int64    `json:"sessionRecentDays"`
	MassDeleteMinFiles        int64    `json:"massDeleteMinFiles"`
	MassDeletePercent         int64    `json:"massDeletePercent"`
	HistoryRetentionDays      int64    `json:"historyRetentionDays"`
	WebdavLockTimeoutDefaultS int64    `json:"webdavLockTimeoutDefaultS"`
	StorageBudgetBytes        int64    `json:"storageBudgetBytes"`
	AwaitingInputMaxS         int64    `json:"awaitingInputMaxS"`
	TurnMaxDurationS          int64    `json:"turnMaxDurationS"`
	MachineDailyRunMaxS       int64    `json:"machineDailyRunMaxS"` // 0 = no limit
	APISpendDailyMaxUsd       int64    `json:"apiSpendDailyMaxUsd"` // 0 = no limit
	MachineSize               SizeID   `json:"machineSize"`
	MachineRegion             *string  `json:"machineRegion"`
	// NewSessionModes maps an agent kind to the permission mode the web app's New session form starts on. No device and
	// no router fills a mode in from it (files-api.md §10.3, D-377).
	NewSessionModes map[string]string `json:"newSessionModes,omitempty"`
	// OlderWork is empty until the owner chose.
	OlderWork OlderWork `json:"olderWork,omitempty"`
	// Agents are the kinds the owner added, the first added first (files-api.md §12.1). Claude is always there and never in it.
	// An empty list says that he has none; a hub from before the list sends nothing.
	Agents []string `json:"agents,omitzero"`
}

// SettingsPatch is PATCH /v1/settings (mode changes go through PUT /v1/mode).
type SettingsPatch struct {
	PathMode                  PathMode         `json:"pathMode,omitempty"`
	SessionRecentDays         *int64           `json:"sessionRecentDays,omitzero"`
	MassDeleteMinFiles        *int64           `json:"massDeleteMinFiles,omitzero"`
	MassDeletePercent         *int64           `json:"massDeletePercent,omitzero"`
	HistoryRetentionDays      *int64           `json:"historyRetentionDays,omitzero"`
	WebdavLockTimeoutDefaultS *int64           `json:"webdavLockTimeoutDefaultS,omitzero"`
	StorageBudgetBytes        *int64           `json:"storageBudgetBytes,omitzero"`
	AwaitingInputMaxS         *int64           `json:"awaitingInputMaxS,omitzero"`
	TurnMaxDurationS          *int64           `json:"turnMaxDurationS,omitzero"`
	MachineDailyRunMaxS       *int64           `json:"machineDailyRunMaxS,omitzero"`
	APISpendDailyMaxUsd       *int64           `json:"apiSpendDailyMaxUsd,omitzero"`
	MachineRegion             Optional[string] `json:"machineRegion,omitzero"`
	// NewSessionModes changes the agents it names.
	NewSessionModes map[string]string `json:"newSessionModes,omitempty"`
	OlderWork       OlderWork         `json:"olderWork,omitempty"`
}

// Caps are the effective plan caps (config.md §8); see CapsFor.
type Caps struct {
	Plan                  Plan  `json:"plan"`
	WebdavPutMaxBytes     int64 `json:"webdavPutMaxBytes"`
	DownloadMaxChunkReads int64 `json:"downloadMaxChunkReads"`
	ZipMaxChunkReads      int64 `json:"zipMaxChunkReads"`
	BlobBatchMaxCount     int64 `json:"blobBatchMaxCount"`
	BlobMissingQueryMax   int64 `json:"blobMissingQueryMax"`
	WorkerCPUMs           int64 `json:"workerCpuMs"`
}

// LocalSpace is a space folder on this laptop (config.md §1).
type LocalSpace struct {
	SpaceID string `json:"spaceId"`
	Path    string `json:"path"`
	Name    string `json:"name"`
	// NeverSyncOverrides are project-file globs this laptop syncs despite the never-synced list
	// (state.md §10.3); laptop-local, never set from the web.
	NeverSyncOverrides []string `json:"neverSyncOverrides,omitempty"`
	// Kept are the folders in it that stay on one computer (keephere.go); nil: none does.
	Kept KeptFolders `json:"-"`
}

// DefaultRemoteSessionModes is the default of LaptopConfig.RemoteSessionModes (config.md §1) and the list of a
// machine (modes.md §6, D-342).
var DefaultRemoteSessionModes = []string{"default", "acceptEdits", "plan"}

// DefaultSessionMode is the mode of a session the web starts with none: the agent asks before it edits a file or runs
// a command. Every device's list holds it (modes.md §6, D-341).
const DefaultSessionMode = "default"

// NeverRemoteSessionModes are the agent modes in which a model or nothing answers a permission question (Claude's
// Auto, Bypass permissions and Don't ask). No list and no default holds one, and neither the router nor a device takes
// one from the web (modes.md §6, D-342), but for OwnerYesModes while the owner's yes stands.
var NeverRemoteSessionModes = []string{"auto", "bypassPermissions", "dontAsk"}

// OwnerYesModes are the modes of NeverRemoteSessionModes that the owner's yes opens (auth.md §4.5, D-370), in rising
// order: an agent opened for one serves the ones before it too (modes.md §6.1). In each of them an agent edits files
// with no question.
var OwnerYesModes = []string{"auto", "bypassPermissions"}

// AcceptEditsMode is the mode in which file edits need no question and commands still do. A machine continues a session
// in it whose last prompt ran in one of OwnerYesModes that the owner did not pick for it (D-343).
const AcceptEditsMode = "acceptEdits"

// SessionModeName is a mode as every screen names it (contracts/ts SESSION_MODE_NAMES, D-370); another mode is its
// quoted id.
func SessionModeName(id string) string {
	switch id {
	case DefaultSessionMode:
		return "Ask me"
	case AcceptEditsMode:
		return "Accept edits"
	case "plan":
		return "Plan"
	case "auto":
		return "Auto mode"
	case "bypassPermissions":
		return "Bypass permissions"
	}
	return strconv.Quote(id)
}

// ClaudeAgentConfig (config.md §1).
type ClaudeAgentConfig struct {
	Enabled    bool             `json:"enabled"`
	Executable Optional[string] `json:"executable,omitzero"`
	ConfigDir  Optional[string] `json:"configDir,omitzero"`
	AcpAdapter string           `json:"acpAdapter"`
}

// AgentsConfig (config.md §1).
type AgentsConfig struct {
	Claude ClaudeAgentConfig `json:"claude"`
}

// HooksConfig (config.md §1).
type HooksConfig struct {
	Installed *bool `json:"installed,omitzero"`
}

// Overrides are the laptop-overridable defaults (config.md §1, kind O in §9).
type Overrides struct {
	FileSyncDebounceMs       *int64 `json:"fileSyncDebounceMs,omitzero"`
	TranscriptSyncDebounceMs *int64 `json:"transcriptSyncDebounceMs,omitzero"`
	FullRescanIntervalS      *int64 `json:"fullRescanIntervalS,omitzero"`
	UploadConcurrency        *int64 `json:"uploadConcurrency,omitzero"`
	ConfigDeleteWaitMs       *int64 `json:"configDeleteWaitMs,omitzero"`
}

// LaptopConfig is ~/.lunafold/config.json (config.md §1).
type LaptopConfig struct {
	Version      int          `json:"version"`
	RouterURL    string       `json:"routerUrl"`
	DeploymentID string       `json:"deploymentId"`
	DeviceID     string       `json:"deviceId"`
	DeviceName   string       `json:"deviceName"`
	Spaces       []LocalSpace `json:"spaces"`
	Agents       AgentsConfig `json:"agents"`
	Plan         Plan         `json:"plan"`
	LogLevel     LogLevel     `json:"logLevel,omitempty"`
	Hooks        *HooksConfig `json:"hooks,omitzero"`
	Overrides    *Overrides   `json:"overrides,omitzero"`
	// NpmTools false: this laptop installs no npm tool of the owner's other laptops (agents.md §5.1); nil is true.
	NpmTools *bool `json:"npmTools,omitempty"`
	// GetReady false: this laptop installs neither Homebrew's tools nor projects' tools and packages (environment.md §11);
	// nil is true.
	GetReady *bool `json:"getReady,omitempty"`
	// RunJobs false: this computer takes no command from the owner's other computers (jobs.md §13). nil is true, but on one that
	// a company manages or another person administers.
	RunJobs *bool `json:"runJobs,omitempty"`
	// RemoteSessionModes are the agent modes remotely started or switched sessions may use on
	// this laptop; nil means DefaultRemoteSessionModes. DefaultSessionMode is always taken, and a
	// mode of NeverRemoteSessionModes never (D-342), but for OwnerYesModes once the owner's yes
	// stands: all of them when this is nil, else the ones it names, none for an empty list (D-374).
	RemoteSessionModes []string `json:"remoteSessionModes,omitzero"`
}

// SyncState (config.json SyncState).
type SyncState string

const (
	SyncIdle              SyncState = "idle"
	SyncSyncing           SyncState = "syncing"
	SyncPaused            SyncState = "paused"
	SyncPausedRootMissing SyncState = "paused_root_missing"
	SyncGuardPending      SyncState = "guard_pending"
	SyncError             SyncState = "error"
)

// LocalGuard is a guard on this laptop's changes (config.md §3, state.md §9).
type LocalGuard struct {
	SpaceID string `json:"spaceId"`
	// Reason is LocalGuardRootMissing or LocalGuardBatchThreshold (held on the laptop), or the
	// GuardReason of a guard the router holds for this laptop's commit (then ConfirmationID is set).
	Reason         string  `json:"reason"`
	DeleteCount    int64   `json:"deleteCount"`
	ConfirmationID *string `json:"confirmationId"`
	// ChangeCount is that of the hub's guard, with reason mass_change alone.
	ChangeCount *int64 `json:"changeCount,omitempty"`
}

// Who keeps a linked folder from Lunafold: details.noRight of the last error of a folder in SyncPausedRootMissing.
const (
	NoRightSystem = "system"
	NoRightUser   = "user"
)

// Laptop-held LocalGuard reasons.
const (
	LocalGuardRootMissing    = "root_missing"
	LocalGuardBatchThreshold = "batch_threshold"
)

// DaemonRouterStatus is the router part of DaemonStatus.
type DaemonRouterStatus struct {
	Connected       bool       `json:"connected"`
	LastConnectedAt *int64     `json:"lastConnectedAt"`
	LastError       *ErrorBody `json:"lastError"`
	// Stopped: the connection ended for good, and LastError says why (modes.md §5.5).
	Stopped bool `json:"stopped,omitempty"`
}

// SyncPauseReason is why a folder is paused.
type SyncPauseReason string

const (
	SyncPauseUser          SyncPauseReason = "user"
	SyncPauseSpaceTooLarge SyncPauseReason = "space_too_large"
)

// SyncProblem is an upload that the router refused: this version of the file is only on this device (config.md §3).
type SyncProblem struct {
	Path  string    `json:"path"`
	Code  ErrorCode `json:"code"`
	Since int64     `json:"since"`
	// RetryAt is when it is tried again by itself.
	RetryAt *int64 `json:"retryAt,omitempty"`
}

// SyncDetails say why a folder is not level, beside its state (config.md §3, D-680). Each is empty when there is nothing
// to say.
type SyncDetails struct {
	OldestPendingAt *int64          `json:"oldestPendingAt,omitempty"` // when the oldest change of PendingUploads was found
	PausedUntil     *int64          `json:"pausedUntil,omitempty"`     // when the owner's pause ends by itself
	PausedReason    SyncPauseReason `json:"pausedReason,omitempty"`
	Problems        []SyncProblem   `json:"problems,omitempty"`     // the oldest SyncProblemsMax
	ProblemCount    *int64          `json:"problemCount,omitempty"` // all of them
}

// DaemonSpaceStatus is one space in DaemonStatus.
type DaemonSpaceStatus struct {
	SpaceID          string    `json:"spaceId"`
	Path             string    `json:"path"`
	State            SyncState `json:"state"`
	PendingUploads   int64     `json:"pendingUploads"`
	PendingDownloads int64     `json:"pendingDownloads"`
	LastSyncAt       *int64    `json:"lastSyncAt"`
	// Counting: PendingDownloads is only the least, since nobody has counted yet what others changed.
	Counting bool `json:"counting,omitempty"`
	// Waiting are the first copies that wait for the router; nil when none do.
	Waiting *SyncWaiting `json:"waiting,omitempty"`
	// LastError is nil when there is none.
	LastError *ErrorBody `json:"lastError,omitempty"`
	// Coming is the large file that comes down now (SyncerComing); nil with none.
	Coming *LargeComing `json:"coming,omitempty"`
	// Stays are the files that never leave this computer (FlushResponse.Stays), without HomeIgnored, which the owner chose, and
	// HomeElsewhere, of which there is a warning.
	Stays []HomeFiles `json:"stays,omitempty"`
	// Copies are the files of which two versions lie here (state.md §8). They keep nothing from being in sync.
	Copies *ConflictCopies `json:"copies,omitempty"`
	// Values counts the environment files whose values the hub does not have yet (values.md §4.5). Unsigned names the first.
	Values int64 `json:"values,omitempty"`
	SyncDetails
}

// DaemonLease is one lease held by this device.
type DaemonLease struct {
	SessionID string `json:"sessionId"`
	Epoch     int64  `json:"epoch"`
	ExpiresAt int64  `json:"expiresAt"`
}

// DaemonStatus is GET /v1/status on the local control socket (config.md §3).
type DaemonStatus struct {
	Version  string              `json:"version"`
	DeviceID string              `json:"deviceId"`
	Router   DaemonRouterStatus  `json:"router"`
	Mode     *Mode               `json:"mode"`
	Awake    bool                `json:"awake"`
	Spaces   []DaemonSpaceStatus `json:"spaces"`
	Leases   []DaemonLease       `json:"leases"`
	Guards   []LocalGuard        `json:"guards"`
	// Warnings are those of device.status, and AgentFiles the agents' own files, one entry for each agent namespace. Both
	// are absent from an older daemon.
	Warnings   []Warning             `json:"warnings,omitzero"`
	AgentFiles []NamespaceSyncStatus `json:"agentFiles,omitzero"`
	// Staying are the agents of which sessions stay on this computer; absent: none.
	Staying []DaemonStaying `json:"staying,omitzero"`
	// Unsigned says in whole sentences what came through the hub that none of the owner's machines signed, and what is wrong with
	// their list here: `lunafold status` shows each on a line of its own (trust.md §1). Absent: nothing.
	Unsigned []string `json:"unsigned,omitzero"`
	// Yes is what waits for the person at this computer, the oldest first (trust.md §12). Absent: nothing.
	Yes []WaitingYes `json:"yes,omitzero"`
	// Hub is how full the hub is. The daemon does not know it: `lunafold status` asks the hub, and leaves it out without an answer.
	Hub *HubUse `json:"hub,omitempty"`
}

// HubUse is what the files at the hub take, and what they may take.
type HubUse struct {
	UsedBytes  int64 `json:"usedBytes"`
	LimitBytes int64 `json:"limitBytes"`
}

// DaemonStaying says why sessions of an agent stay on this computer (agents.md §8.5): Sessions of them were edited or
// forked, or the agent's program here is TooOld for any.
type DaemonStaying struct {
	Agent    string `json:"agent"`
	Sessions *int64 `json:"sessions,omitzero"`
	TooOld   bool   `json:"tooOld,omitempty"`
}

// HookReply is the daemon's answer to `lunafold hook <Event>` (config.md §3).
type HookReply struct {
	ExitCode int     `json:"exitCode"` // 0 or 2
	Stdout   *string `json:"stdout"`
	Stderr   *string `json:"stderr"`
}

// ACPAgentEnv is set to "1" in the environment of the agent an ACP adapter runs on the laptop (agents.md §2.2; the
// machine's agent gets no LUNAFOLD_* variable). Claude Code passes it on to its hooks, so `lunafold hook` knows that
// Lunafold's own agent fired it and does nothing (agents.md §4.3).
const ACPAgentEnv = "LUNAFOLD_ACP"

// EnvSessions turns sessions of our own on (config.md §3): exactly "on", and only beside EnvTestHooks; anything else is off.
const EnvSessions = "LUNAFOLD_SESSIONS"

// SessionsOn reads EnvSessions from a process's environment; the first entry of that name counts. Only the command line
// (runtime/cli) and its wiring (cmd/lunafold) ask it.
func SessionsOn(environ []string) bool {
	return firstOf(environ, EnvTestHooks) == "1" && firstOf(environ, EnvSessions) == "on"
}

// EnvBigFiles wakes the separate way for very large files (config.md §3): exactly "on", and only beside EnvTestHooks. Without it
// that way is asleep, whatever a router says: a device has no data layer, and every file is an ordinary one.
const EnvBigFiles = "LUNAFOLD_BIG_FILES"

// EnvTestHooks is "1" in the end to end tests alone (config.md §3).
const EnvTestHooks = "LUNAFOLD_TEST_HOOKS"

// BigFilesOn reads EnvBigFiles as SessionsOn reads its name. Only the command line asks it.
func BigFilesOn(environ []string) bool {
	return firstOf(environ, EnvTestHooks) == "1" && firstOf(environ, EnvBigFiles) == "on"
}

// firstOf is the first entry of a name in a process's environment.
func firstOf(environ []string, name string) string {
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}

// WrapperHello is POST /v1/wrapper (config.md §3).
type WrapperHello struct {
	PID       int64    `json:"pid"`
	TTY       *string  `json:"tty"`
	Cwd       string   `json:"cwd"`
	Argv      []string `json:"argv"`
	SessionID *string  `json:"sessionId"`
	// Stopped is set by a wrapper that registers again (its daemon restarted) while a stop ended its
	// claude: that stop's reason. The daemon asks no lease for it (config.md §3); after in_cloud the
	// terminal still waits for its session to come back from the cloud machine.
	Stopped string `json:"stopped,omitempty"`
}

// WrapperRegistered answers WrapperHello.
type WrapperRegistered struct {
	WrapperID string `json:"wrapperId"`
}

// WrapperStateReport is a wrapper's child-process report.
type WrapperStateReport struct {
	SessionID *string `json:"sessionId"`
	ChildPID  int64   `json:"childPid"`
	State     string  `json:"state"` // "started" or "exited"
	ExitCode  *int64  `json:"exitCode"`
}

// WrapperEventName is the SSE event name of a WrapperEvent (config.md §3).
type WrapperEventName string

const (
	WrapperEventSession      WrapperEventName = "session"
	WrapperEventLeaseLost    WrapperEventName = "lease_lost"
	WrapperEventRestart      WrapperEventName = "restart"
	WrapperEventInterrupt    WrapperEventName = "interrupt"
	WrapperEventBanner       WrapperEventName = "banner"
	WrapperEventInjectPrompt WrapperEventName = "inject_prompt"
	WrapperEventStop         WrapperEventName = "stop"
)

// WrapperStopEvent is the "stop" event data: end the TUI's child and keep the
// terminal; a later restart starts it again (with reason return, one follows).
type WrapperStopEvent struct {
	SessionID string `json:"sessionId"`
	// Reason: kind_switch, lease_lost, stale, return (a restart follows), in_cloud (the session stays
	// on the cloud machine: the terminal asks whether to switch it to this laptop, D-129).
	Reason string `json:"reason"`
	// HolderName names the device that ran the session since this terminal had it, for the return's
	// texts: "" when none did (they name no device); nil: the one the last lease_lost named.
	HolderName *string `json:"holderName,omitempty"`
	// Busy (in_cloud): the cloud machine is working on a reply of the session.
	Busy bool `json:"busy,omitempty"`
}

// WrapperSessionEvent is the "session" event data.
type WrapperSessionEvent struct {
	SessionID string `json:"sessionId"`
}

// WrapperLeaseLostEvent is the "lease_lost" event data. Holder and HolderName name the other device
// that has the session now; Holder is absent and HolderName "" when none has (D-454): a reply was
// cut, and the session goes on in this terminal by itself.
type WrapperLeaseLostEvent struct {
	SessionID  string     `json:"sessionId"`
	Holder     DeviceKind `json:"holder,omitempty"`
	HolderName string     `json:"holderName"`
	Reason     string     `json:"reason"`
	Agent      string     `json:"agent,omitempty"` // the one that goes on with the conversation (handoff.md §13)
}

// WrapperRestartEvent is the "restart" event data.
type WrapperRestartEvent struct {
	SessionID string   `json:"sessionId"`
	Args      []string `json:"args"`
	Prompt    *string  `json:"prompt"`
}

// WrapperInterruptEvent is the "interrupt" event data.
type WrapperInterruptEvent struct {
	SessionID string `json:"sessionId"`
}

// WrapperBannerEvent is the "banner" event data.
type WrapperBannerEvent struct {
	Text  string `json:"text"`
	Level string `json:"level"` // "info" or "warn"
}

// WrapperInjectPromptEvent is the "inject_prompt" event data.
type WrapperInjectPromptEvent struct {
	SessionID string `json:"sessionId"`
	PromptID  string `json:"promptId"`
	Text      string `json:"text"`
}

// FlushRequest is POST /v1/sync/flush on the control socket; Namespace nil = all.
type FlushRequest struct {
	Namespace *string `json:"namespace"`
	// Folder is a folder of a space, Namespace's: the answer then names what of its project stays behind (Pending).
	Folder *string `json:"folder,omitempty"`
	// Data asks for the big files of that project too: they are looked at and said to the router before the answer.
	Data bool `json:"data,omitempty"`
	// For is the device on which a command of that project starts next (WithFlushFor).
	For string `json:"for,omitempty"`
}

// FlushResponse maps namespaces to the seq committed by the flush.
type FlushResponse struct {
	Heads map[string]int64 `json:"heads"`
	// Applied is, for each space flushed, the later of this computer's last commit and what it has applied: what the person
	// sees in the folder. Heads can be older.
	Applied map[string]int64 `json:"applied,omitempty"`
	// Pending are the files of the project of Folder that the router does not have as they are here; nil with none.
	Pending *FlushPending `json:"pending,omitempty"`
	// Databases are those of the project that stay here while a program has them open, and the folders of database servers. They
	// are not in Pending, since nothing waits for them.
	Databases *FlushPending `json:"databases,omitempty"`
	// BigDatabases are those of Databases that are big files and of which the router has an older version, at most pendingPathsMax: a
	// start names them (JobStartRequest.Databases).
	BigDatabases []string `json:"bigDatabases,omitempty"`
	// SecretSettings are the Claude settings files of the project that hold a secret and so never leave this computer (state.md §10.3), at
	// most pendingPathsMax. They are not in Pending, since nothing waits for them.
	SecretSettings []string `json:"secretSettings,omitempty"`
	// Stays are the files of the project that never leave this computer, at most one entry for each reason, in the order of HomeWhys.
	// They are not in Pending, since nothing waits for them.
	Stays []HomeFiles `json:"stays,omitempty"`
	// Values are the environment files of the project whose newest text For could not be given: the router did not take it. Only with
	// For, at most FlushPendingMax. They are not in Pending: a start without values does not need them.
	Values []string `json:"values,omitempty"`
	// ValuesGone are the environment files of the project that For got from this computer and that are gone here: they stay there, and a
	// command reads them (values.md §4.4). Only with For, at most FlushPendingMax.
	ValuesGone []string `json:"valuesGone,omitempty"`
	// Data: this computer has big files, and Pending names those too. False: what git ignores does not leave it.
	Data bool `json:"data,omitempty"`
	// Conflicts are versions of this computer that lost their name to another device's and lie beside it, and those that kept it
	// (Kept): flushPendingMax of the project of Folder, those not kept first, then the newest first. Each is told once, to every flush that
	// began before the first answer with it.
	Conflicts []FlushConflict `json:"conflicts,omitempty"`
	// ConflictsMore is how many there are besides those of Conflicts, 0 for none. They count as told too.
	ConflictsMore int64 `json:"conflictsMore,omitempty"`
}

// FlushPending is what stays behind: Count files, of which Files are the first ones, at most flushPendingMax: ordinary files,
// those with a Size last, then big ones that a start needs, then other big ones, each the newest first.
type FlushPending struct {
	Count int64       `json:"count"`
	Files []FlushFile `json:"files"`
}

// FlushFile is a file that stays behind.
type FlushFile struct {
	Path string `json:"path"` // space path; one that ends in "/" is a folder of which nobody can say what is in it
	// Size is only set for an ordinary file that goes by itself, later: one of dataMinBytes or more is on its way, which can take many
	// minutes, and a smaller one is in a new folder that waits for a moment without a write (UnsentFile.Waits).
	Size *int64 `json:"size,omitempty"`
	// Why and Bytes are of an ordinary file that waits for the router (JobResultNoRoom, JobResultDay), or that is over the limit
	// (JobResultTooLarge). It has no Size.
	Why   JobResultWhy `json:"why,omitempty"`
	Bytes *int64       `json:"bytes,omitempty"`
	// Older, with Why: the router has an older version of it, and with that so do the other devices.
	Older bool `json:"older,omitempty"`
	// Data: a big file (FreshFile). The next two are only set for one.
	Data bool `json:"data,omitempty"`
	// ChangedAt is 0 for one that does not go by itself, since nobody can read it or its name does not sync.
	ChangedAt *int64 `json:"changedAt,omitempty"`
	Input     bool   `json:"input,omitempty"`
	// Router is only set for one of Databases: the version that the others have, "" for none. So is Unfinished: no program has it open,
	// but one was killed in the middle of a change to it.
	Router     DatabaseVersion `json:"router,omitempty"`
	Unfinished bool            `json:"unfinished,omitempty"`
}

// FlushConflict is a file of which two machines made a version: another machine's has the name, and this computer's own is Copy.
type FlushConflict struct {
	Path string `json:"path"`
	Copy string `json:"copy"`
	// Kept: this computer's own version kept the name, and Copy is the other machine's: a database, of which a command that was started
	// from here made that one (state.md §8.3).
	Kept bool `json:"kept,omitempty"`

	// The rest is only in ConflictCopies.

	// With is the ending of a file beside one of the two that belongs to it: the "-wal" of a database.
	With string `json:"with,omitempty"`
	// Cut: the name was too long for the mark, so Path is not the whole name of the first version, and that one may be gone.
	Cut bool `json:"cut,omitempty"`
	// Versions is how many versions the file has when there are more than two.
	Versions int64 `json:"versions,omitempty"`
}

// SyncerConflicts is implemented by a Syncer that remembers which files two devices changed. It is asked for by a type assertion.
type SyncerConflicts interface {
	// Conflicts are the files of ns whose version from here became a conflict copy (state.md §8) since this program began, and the
	// databases beside which another device's version lies as one (Kept), the newest first, at most pendingPathsMax. The copy need
	// not be there any more.
	Conflicts(ns string) []FlushConflict
}

// ConflictCopies are the files of a folder of which two or more versions lie side by side: conflict copies beside the file that they are of.
type ConflictCopies struct {
	Count int64 `json:"count"` // of the files, not of the copies
	// Files are copies of the first three files by name, at most three of each, those of one file together. Kept says nothing here.
	Files []FlushConflict `json:"files"`
}

// SyncerCopies is implemented by a Syncer that knows them, by the names on this disk now. It is asked for by a type assertion.
type SyncerCopies interface {
	Copies(ns string) *ConflictCopies // nil for none
}

// AppliedResponse is GET /v1/sync/applied on the control socket (config.md §3): what has arrived here of a folder.
type AppliedResponse struct {
	// Seq is the last commit of which every file of the folder's project is here (SyncerIn). It counts no own commit, as
	// FlushResponse.Applied does.
	Seq   int64  `json:"seq"`
	Holds string `json:"holds,omitempty"` // the first file that waits
	// Refused is the first file of the folder's project of which this computer has an older version, since it could not write
	// the router's (SyncerRefused).
	Refused *RefusedFile `json:"refused,omitempty"`
	// NotHere are those that the router has and this computer does not, although nothing of them is on its way (SyncerNotHere). Seq counts
	// them as applied.
	NotHere *NotHereFiles `json:"notHere,omitempty"`
}

// SyncResultsRequest is POST /v1/sync/results on the control socket (config.md §3): about the results that a command on another machine is to
// bring home, or brought. Check: can they be results at all? Else: are they here?
type SyncResultsRequest struct {
	Namespace string   `json:"namespace"`
	Folder    string   `json:"folder"` // where the command runs
	Paths     []string `json:"paths"`  // a folder can end in "/"
	Check     bool     `json:"check,omitempty"`
}

type SyncResultsResponse struct {
	Refused *RefusedResult  `json:"refused,omitempty"` // of a check: the first path that is no result
	Missing *MissingResults `json:"missing,omitempty"`
	// Here is how many files that the hub has below the paths are on this disk; nil of a check.
	Here *int `json:"here,omitempty"`
}

// RefusedResult is a path that can be no result.
type RefusedResult struct {
	Path string        `json:"path"`
	Why  ResultRefusal `json:"why"`
}

// RefusedFile is a file that a device could not write, and the rule of its warning.
type RefusedFile struct {
	Path string `json:"path"`
	Rule string `json:"rule"`
	// Database: a program here has this database open, and the new one comes when it closes it (SyncerInUse). It is only named
	// when there is no other file.
	Database bool `json:"database,omitempty"`
}

// SpaceScopeRequest is POST /v1/sync/resume and /rescan: one space, or nil for all.
type SpaceScopeRequest struct {
	SpaceID *string `json:"spaceId"`
}

// SyncPauseRequest is POST /v1/sync/pause: one space, or nil for all. ForMs nil: SyncPauseMs.
type SyncPauseRequest struct {
	SpaceID *string `json:"spaceId"`
	ForMs   *int64  `json:"forMs,omitempty"`
}

// GuardRejectRequest is POST /v1/sync/reject on the control socket (config.md §3); the answer is
// GuardRejectResponse.
type GuardRejectRequest struct {
	ConfirmationID string `json:"confirmationId"`
}

// PortRequest is POST /v1/ports/open (answered with Forward) and POST /v1/ports/close on the control socket: a port of
// the machine (config.md §3).
type PortRequest struct {
	Port int `json:"port"`
}

// DoctorCheck is one `lunafold doctor` result.
type DoctorCheck struct {
	ID       string  `json:"id"`
	OK       bool    `json:"ok"`
	Severity string  `json:"severity"` // info, warn, error
	Message  string  `json:"message"`
	Fix      *string `json:"fix"`
}

// DoctorResponse is POST /v1/doctor on the control socket.
type DoctorResponse struct {
	Checks []DoctorCheck `json:"checks"`
}

// LocalSessionsResponse is GET /v1/sessions on the control socket.
type LocalSessionsResponse struct {
	Sessions []SessionSummary `json:"sessions"`
}

// LookAgentState (config.json LookAgent.state).
type LookAgentState string

// What `lunafold first-look` says about an agent.
const (
	LookSignedIn  LookAgentState = "signed_in"
	LookSignedOut LookAgentState = "signed_out"
	LookTooOld    LookAgentState = "too_old"
	LookUnknown   LookAgentState = "unknown" // it does not say, or it did not answer in time
)

// LookSignIn is an agent's own sign-in on this computer.
type LookSignIn struct {
	Program string   `json:"program"`
	Args    []string `json:"args"`
}

// LookAgent is an agent on this computer (architecture.md §4.2). Its names come from its profile.
type LookAgent struct {
	Kind       string         `json:"kind"`
	Name       string         `json:"name"`
	Command    string         `json:"command"` // what the person types
	Version    *string        `json:"version"`
	State      LookAgentState `json:"state"`
	MinVersion *string        `json:"minVersion,omitempty"` // only with too_old
	SignIn     *LookSignIn    `json:"signIn,omitempty"`     // only with signed_out
}

// FolderWhy (config.json FolderWhy): why a folder is offered (config.md §7, "The linked folder").
type FolderWhy string

// The reasons, in the words of that section.
const (
	FolderNamed      FolderWhy = "named"
	FolderHere       FolderWhy = "here"
	FolderAround     FolderWhy = "around"
	FolderRepository FolderWhy = "repository"
	FolderMostUsed   FolderWhy = "most_used"
	FolderUsualName  FolderWhy = "usual_name"
	FolderNew        FolderWhy = "new"
)

// FolderRefusal (config.json FolderRefusal): why a folder is never linked (config.md §7, "The linked folder").
type FolderRefusal string

// The refusals, in the words of that section.
const (
	RefusedHome          FolderRefusal = "home" // the home folder, or one above it
	RefusedAgentSettings FolderRefusal = "agent_settings"
	RefusedHidden        FolderRefusal = "hidden" // in the home folder; ~/.lunafold too
	RefusedLibrary       FolderRefusal = "library"
	RefusedWhole         FolderRefusal = "whole" // ~/Documents, ~/Desktop or ~/Downloads itself
	RefusedTemporary     FolderRefusal = "temporary"
	RefusedDisk          FolderRefusal = "disk" // D-190
	RefusedNotYours      FolderRefusal = "not_yours"
	RefusedNotAFolder    FolderRefusal = "not_a_folder"
	RefusedMissing       FolderRefusal = "missing"
)

// LookFolder is one folder that setup may link.
type LookFolder struct {
	Path        string    `json:"path"`
	Why         FolderWhy `json:"why"`
	Projects    int       `json:"projects"`
	LastProject *string   `json:"lastProject"` // the project in it where an agent worked last
}

// RefusedFolder is a folder that is never linked.
type RefusedFolder struct {
	Path string        `json:"path"`
	Why  FolderRefusal `json:"why"`
}

// FirstLook is what `lunafold first-look` prints: what this computer knows before a hub is there.
type FirstLook struct {
	Complete bool           `json:"complete"` // false: the time was over
	Agents   []LookAgent    `json:"agents"`   // in the order of the profiles
	Folders  []LookFolder   `json:"folders"`  // best first, each once
	Refused  *RefusedFolder `json:"refused,omitempty"`
}

// FolderSize is what `lunafold first-look --size` prints: what of a folder would sync. With Over the count stopped at
// the limit.
type FolderSize struct {
	Files   int64 `json:"files"`
	Folders int64 `json:"folders"` // Linux watches each of them
	Bytes   int64 `json:"bytes"`
	Over    bool  `json:"over"`
}

// RoomCheck is what `lunafold first-look --room` prints before the first upload (state.md §2.6): what of the linked folder goes
// to the hub, and whether it has room there. Bytes are counted as the hub counts them, with blobOverheadBytes for each chunk.
type RoomCheck struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
	// RoomBytes is what first copies can still take at the hub; nil: the hub did not say.
	RoomBytes *int64      `json:"roomBytes,omitempty"`
	Storage   StorageKind `json:"storage,omitempty"`
	// Fits: all of it goes. False also when nobody knows.
	Fits bool `json:"fits"`
	// Git: a repository is in the folder, so files can lie in it that git ignores and nobody counted.
	Git bool `json:"git,omitempty"`
	// Days: a free day of the hub is too short for it.
	Days bool `json:"days,omitempty"`
	// Projects are the largest first, at most setupKeepListMax, and More the others.
	Projects []RoomProject `json:"projects"`
	More     int           `json:"more"`
	// Waiting is what has no room when all goes up in the order of the sync, the largest first: a project, a file that goes alone,
	// or the .git of a project. At most syncProblemsMax, as in the next two lists, and WaitingMore the others.
	Waiting     []RoomFile `json:"waiting"`
	WaitingMore int        `json:"waitingMore"`
	// TooLarge are the files over maxFileBytes, the largest first.
	TooLarge     []RoomFile `json:"tooLarge"`
	TooLargeMore int        `json:"tooLargeMore"`
	// Left are files and folders that stay on this computer for another reason.
	Left     []RoomLeft `json:"left"`
	LeftMore int        `json:"leftMore"`
}

// RoomProject is a project (state.md §2.5) with all of its files. Path is "" for the linked folder itself. Inside counts the
// projects below a plain folder: they stay on this computer with it.
type RoomProject struct {
	Path   string `json:"path"`
	Files  int64  `json:"files"`
	Bytes  int64  `json:"bytes"`
	Inside *int   `json:"inside,omitempty"`
}

// RoomFile is what waits, or a file that is too large to sync.
type RoomFile struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

// RoomLeft is a file or a folder that cannot sync, and why.
type RoomLeft struct {
	Path string  `json:"path"`
	Why  RoomWhy `json:"why"`
}

type RoomWhy string

const (
	RoomName       RoomWhy = "name"       // no name for every system
	RoomUnreadable RoomWhy = "unreadable" // this user may not read it
	RoomDatabase   RoomWhy = "database"   // the folder of a database server
	RoomElsewhere  RoomWhy = "elsewhere"  // Windows: it leads to another place, or its contents are in a cloud
)
