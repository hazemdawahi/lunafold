package contract

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"time"
)

// Seams between A1 (sync), A2 (agent state, Claude adapter) and A3 (runtime), architecture.md §5.
//
// Rules for every interface below unless its doc says otherwise:
//   - Methods that block take a context first and return ctx.Err() (wrapped) when it ends first.
//   - Errors are *Error carrying a files-api.md §3.2 code: router errors verbatim, local failures
//     with the closest code, else CodeInternal. Use CodeOf / IsCode to branch on them.
//   - Implementations are safe for concurrent use by multiple goroutines.
//   - Callbacks (Watch, Subscribe, Handle, …) run on the implementation's goroutine, one at a time
//     per registration; they must not block (hand work off) and must not call back into the same
//     component synchronously.

// ---------------------------------------------------------------------------------------------
// Storage (A1 implements; A1, A2 and A3 use), architecture.md §5.2
// ---------------------------------------------------------------------------------------------

// ByteRange selects Length bytes from Offset; Length <= 0 means to the end of the blob.
type ByteRange struct {
	Offset int64
	Length int64
}

// BlobSource is a blob to upload; Open may be called more than once (retries).
type BlobSource struct {
	SHA256 string
	Size   int64
	Open   func() (io.ReadCloser, error)
}

// IndexOptions are the query of GET /v1/ns/{ns}/index.
type IndexOptions struct {
	Prefix string
	Cursor string
	Limit  int // 0 = router default
	// Within is a server's list of projects (server-projects.md §1): only what belongs to it. nil: everything.
	Within []string
}

// ChangesOptions are the query of GET /v1/ns/{ns}/changes.
type ChangesOptions struct {
	Limit   int // 0 = router default
	Compact bool
	Within  []string // as in IndexOptions; NextSince counts what was left out too
}

// HistoryOptions are the query of GET /v1/ns/{ns}/history.
type HistoryOptions struct {
	Path      string
	BeforeSeq int64 // 0 = latest
	Limit     int   // ≤ HistoryPageMax; 0 = router default
}

// DeletedOptions are the query of GET /v1/ns/{ns}/deleted.
type DeletedOptions struct {
	Prefix string
	Cursor string
	Limit  int
	// Chunks asks for the entries with their chunks. An older router leaves them out.
	Chunks bool
}

// Storage is the device's HTTP client for files and blobs. It adds the device token, retries
// retryable errors after retryAfterMs (or with backoff, at most until ctx ends) and resends the same
// idempotencyKey on every retry of a commit or restore. Non-retryable router errors are returned as
// *Error unchanged.
type Storage interface {
	// MissingBlobs returns the subset of hashes the router lacks, in request order; it splits the
	// query into calls of at most BlobMissingQueryMax (Free: FreeBlobMissingQueryMax).
	MissingBlobs(ctx context.Context, hashes []string) ([]string, error)
	// PutBlobs uploads blobs with single PUTs or batches, UploadConcurrency at a time. It returns
	// after every blob is stored; digest_mismatch means that the source of the blob details.sha256
	// changed or could not be read.
	PutBlobs(ctx context.Context, blobs []BlobSource) error
	// GetBlob streams a blob or a range of it; whole-blob reads are verified against the hash
	// (digest_mismatch on Close or the final Read). The caller closes the reader.
	GetBlob(ctx context.Context, sha256 string, r *ByteRange) (io.ReadCloser, error)
	// Index reads one page of the full index (entries with chunks), files-api.md §7.1.
	Index(ctx context.Context, ns string, opts IndexOptions) (IndexPage, error)
	// Changes reads the change feed after since; feed_expired means the caller re-reads the index.
	Changes(ctx context.Context, ns string, since int64, opts ChangesOptions) (ChangesPage, error)
	// Commit applies a commit (state.md §4); conflict, locked, mass_delete_guard, stale_epoch, …
	// come back as *Error with their details.
	Commit(ctx context.Context, ns string, req CommitRequest) (CommitResult, error)
	// Locks lists the locks under prefix ("" = all); token is set only for this device's locks.
	Locks(ctx context.Context, ns, prefix string) ([]Lock, error)
	AcquireLock(ctx context.Context, ns string, req CreateLockRequest) (Lock, error)
	RefreshLock(ctx context.Context, ns, lockID string, req RefreshLockRequest) (Lock, error)
	// ReleaseLock deletes a lock; force needs an owner principal (not a device).
	ReleaseLock(ctx context.Context, ns, lockID string, force bool) error
	// History lists the versions of a path; their entries have no chunks.
	History(ctx context.Context, ns string, opts HistoryOptions) (HistoryPage, error)
	// EntryAt is the entry at path, with its chunks, as it was right after commit atSeq; not_found when there was none
	// or it is not kept any more (files-api.md §7.3).
	EntryAt(ctx context.Context, ns, path string, atSeq int64) (Entry, error)
	Restore(ctx context.Context, ns string, req RestoreRequest) (CommitResult, error)
	Deleted(ctx context.Context, ns string, opts DeletedOptions) (DeletedPage, error)
}

// ---------------------------------------------------------------------------------------------
// Syncer (A1 implements; A3 uses), architecture.md §5.3
// ---------------------------------------------------------------------------------------------

// UnsentFile is one file of Syncer.Unsent. A path that ends in "/" is a folder of which nobody knows the files.
type UnsentFile struct {
	Path  string
	Bytes int64
	// Moving: it changed while it was read or sent, so the router has an older version of it, or none.
	Moving bool
	// Held: it does not go up by itself. The owner has to decide, or to change its name, its size or its rights.
	Held bool
	// Why is JobResultNoRoom or JobResultDay for one that goes by itself once the router takes it, with Held when no flush waits for it,
	// and JobResultTooLarge with Held.
	Why JobResultWhy
	// Older, with Why: the router has an older version of it.
	Older bool
	// Database: it is a SQLite database that a program has open, or that waits for its -wal, or it is that -wal (state.md §8.3).
	// It goes up by itself when the program closes it, which can be days from now. With Held it is the folder of a database
	// server, which stays here. No start and no end of a command waits for one (jobs.md §13.4, §13.9).
	Database bool
	// Unfinished: of such a database, no program has it open, but one was killed in the middle of a change to it. It goes up after the
	// next program that opens it has put that right.
	Unfinished bool
	// Router is which version of that database the router has.
	Router DatabaseVersion
	// Secret: it is a Claude settings file that holds a secret, so it never leaves this device (state.md §10.3). Held is set too. No
	// start waits for one.
	Secret bool
	// Waits: its folder is new and can be a copy of one that is kept on this computer, so it goes once nobody has written in it for a
	// moment (keep-here.md §3).
	Waits bool
	// Deleted: it is gone here, and its delete waits for the owner's yes, so the router and every other device have it (state.md §18.7).
	// Held is set too. Only StaysHere has these.
	Deleted bool
	// Command: it waits until no command keeps the files of its project any more (state.md §8.4), and then goes by itself.
	Command bool
}

// DatabaseVersion is what the others have of a SQLite database that a program on this device has open. "": none of it.
type DatabaseVersion string

const (
	// DatabaseOlder: the one from before what changed here.
	DatabaseOlder DatabaseVersion = "older"
	// DatabaseOther: another device made one meanwhile, which waits here for the program.
	DatabaseOther DatabaseVersion = "other"
)

// LostLease is a session lease that this device lost while a turn ran under it (state.md §8.2).
type LostLease struct {
	SessionID string
	Epoch     int64
	// SpaceID and Cwd (space-relative) are the session's folder.
	SpaceID, Cwd string
	// LastAck is the wall time of the lease's last acknowledged renew. Until is when the turn's agent was
	// gone, zero while it may still write.
	LastAck, Until time.Time
}

// Syncer keeps the space folders and the space namespaces in sync (state.md §3–§12).
type Syncer interface {
	// Start scans, watches, pulls and uploads; it returns once the first scan is queued and keeps
	// working until Stop. After Stop it starts again with the spaces and profile given then (space
	// folders that moved, D-337). Start while running, or before a Stop has ended, fails with
	// invalid_state.
	Start(ctx context.Context, spaces []LocalSpace, profile PathProfile) error
	// Stop stops watching; pending work stays queued on disk for the next Start. Until then the
	// spaces are unknown (not_found); a Stop whose ctx ended first is finished by the next Stop.
	Stop(ctx context.Context) error
	// OnHead is the sync.head hint: pull now. Never blocks.
	OnHead(ns string, seq int64)
	// Flush commits every pending local change of ns now (no debounce) and returns this device's
	// last committed seq, or its applied seq when it never committed (handoff.md §2.1 R4–R5).
	// Changes at or under the first paths (namespace-relative: the cut turn's paths) go out in the
	// first commits, the rest after them in the usual phase order (CR-7). A put blocked by another
	// principal's lock becomes a conflict copy (outside .git) and is listed by PendingPaths.
	Flush(ctx context.Context, ns string, first ...string) (seq int64, err error)
	// FlushRest is the short second flush of a release, once the agent is gone (D-608): it commits what
	// changed since the last Flush. Where a watcher runs it looks only at the paths that the watcher named,
	// never at the whole folder. The seq is as Flush's.
	FlushRest(ctx context.Context, ns string) (seq int64, err error)
	// PendingPaths are the namespace-relative paths whose latest local change is not committed at
	// that path: still pending (a lock-blocked .git put, a refused path), without room in the router
	// (state.md §2.5), committed as a conflict copy by the latest Flush, or never sent (UnsentPaths).
	// Sorted; a path leaves the list once it is committed at its path. No ignored, never-synced or
	// temporary names.
	// Feeds continuation.pendingPaths (handoff.md §2.1, §11 rule 8).
	PendingPaths(ns string) []string
	// UnsentPaths are those of PendingPaths whose latest bytes are nowhere but here: a file that changed
	// while it was read, one that left its round, one that the watcher named since, and on a Windows PC one
	// that a program keeps from being read, with what waits for it (D-424). Any of them makes a release's
	// spaceComplete false (handoff.md §2.1 R4). Sorted.
	UnsentPaths(ns string) []string
	// Unsent are the files of ns on this disk that the router does not have, or not in this version, as of the last look
	// and less what was committed since: what is lost when the disk goes away now (power.md §11.3). What the owner left
	// out of the sync is not on the list. whole is false when the last Flush did not get as far as to look at everything.
	Unsent(ns string) (files []UnsentFile, whole bool)
	// WaitApplied returns once the local tree reflects at least seq (handoff.md §2.2 A2).
	WaitApplied(ctx context.Context, ns string, seq int64) error
	AppliedSeq(ns string) int64
	// DownloadedBytes is the running total of blob bytes that came for ns since Start, over the line or from this disk (state.md §5.5). The new
	// holder counts growth of AppliedSeq or DownloadedBytes as progress (handoffSyncStallMs).
	DownloadedBytes(ns string) int64
	// Status is the per-namespace state for device.status and the control socket.
	Status() []NamespaceSyncStatus
	// Warnings are the current sync warnings of every space (invalid_name, unsafe_path,
	// settings_contains_secret, lease_lost_edits, …) for device.status warnings.
	Warnings() []Warning
	// Guards are the local guards (root_missing, batch_threshold and router-held confirmations)
	// for device.status sync.guards and DaemonStatus.
	Guards() []LocalGuard
	// OnGuardResolved restores local files unless the decision is confirmed (state.md §9).
	OnGuardResolved(msg GuardResolvedMsg)
	// OnLockChanged refreshes the lock view (state.md §11).
	OnLockChanged(msg LockChangedMsg)
	// Pause stops uploading and applying ns (reason: "user" for the owner's pause through
	// `lunafold sync pause` or the tray, "protected_review", or a session PausedReason); local
	// changes are found and counted, and stay queued. The pause ends by itself at until, unless that is zero. One for
	// "user" outlives a restart (config.md §3, D-681). Resume undoes it. Neither blocks.
	Pause(ns, reason string, until time.Time)
	// Paused is the reason of the pause that ns is in now, "" for none: right after Pause and Resume, once a pause has ended by
	// itself, and from the return of Start on for one that an earlier process kept. Never blocks.
	Paused(ns string) string
	Resume(ns string)
	// SettingsChanged says that SyncDeps.Settings gives other values now, a raised limit perhaps: refused uploads are
	// tried again at once (config.md §3). It never blocks.
	SettingsChanged()
	// Use brings the project that folder (namespace-relative) lies in to this device, whole or not at all, and returns once
	// it looked at this disk and all of it is there; what a commit brings later is WaitApplied's. It returns at once where the
	// device has everything: on a computer, and on a server without SyncDeps.OnlyUsed. It may be called again at any time.
	// Errors (server-projects.md §3): insufficient_storage {spaceBytes, freeBytes, limitName}, not_found, already_exists,
	// too_large {limitName: serverProjectsMaxChars}, invalid_state {path} when somebody has to do something on this device
	// first, and a retryable one while something of the project still waits.
	Use(ctx context.Context, ns, folder string) error
	// Rescan runs a full scan of ns now (after a wake, `lunafold sync rescan`).
	Rescan(ctx context.Context, ns string) error
	// Apply pulls ns to the router head now and returns the applied seq. A new holder calls it
	// until resumeFrom is reached and reports sync_timeout when the applied seq and the download
	// byte count make no progress for HandoffSyncStallMs (handoff.md §2.2 A2).
	Apply(ctx context.Context, ns string) (appliedSeq int64, err error)
	// OnLeaseLost reports a session lease lost involuntarily (expiry, self-fence, superseded) while a
	// turn ran, at most twice per loss (modes.md §5.5). With a zero Until the turn's agent may still
	// write; with Until it was gone then. Until SettleLoss nothing under Cwd is committed, renamed,
	// restored or deleted (state.md §8.2). It never blocks.
	OnLeaseLost(l LostLease)
	// OpenLosses are the reported losses that no SettleLoss has named yet, also those that an earlier
	// process left: the last Start loaded them. It never blocks.
	OpenLosses() []LostLease
	// SettleLoss says whether the session stayed here after the lease of that epoch (kept: no other
	// device had it since). Then every change under Cwd is ordinary. Else what changed after LastAck and
	// up to Until becomes conflict copies and the deletes seen by then are undone, once the router
	// answers, with warning lease_lost_edits {spaceId, cwd, paths}; everything later is ordinary (inside
	// .git the §12.3 rules apply instead). It never blocks.
	SettleLoss(sessionID string, epoch int64, kept bool)

	// The five of a folder that is kept on one computer (keep-here.md §4, §7). The rule itself is the space's Kept.

	// Keep takes the rule for path, which the entry in Kept has by now: with KeepStopping nothing of it goes up from here on,
	// with KeepKept nothing comes either. It returns once no commit with a name of it is on its way any more.
	Keep(ctx context.Context, ns, path string, phase KeepState) error
	// Settle ends the doubt about a commit whose answer was lost and pulls ns to the router's head; seq is that position.
	Settle(ctx context.Context, ns string) (seq int64, err error)
	// AtRouter says whether the router has a file at or below path, by what this device has seen of the feed.
	AtRouter(ns, path string) bool
	// Coming says whether something at or below path is still on its way here. What this disk cannot hold and a big file that
	// the router has only the record of do not count.
	Coming(ns, path string) bool
	// Lift takes the rule away: it compares the router's index at the places of l with the records, calls l.Drop and lets the
	// folder sync. Only what somebody deleted at the router leaves this disk.
	Lift(ctx context.Context, ns string, l Lift) error
}

// ---------------------------------------------------------------------------------------------
// AgentStateSync (A2 implements; A3 uses), architecture.md §5.4
// ---------------------------------------------------------------------------------------------

// FlushResult feeds ResumeFrom: AgentSeq is the seq of this device's last commit in the agent
// namespace (persisted across restarts), else its applied seq; Transcript is the transcript entry it
// committed (nil when the session has no transcript yet).
type FlushResult struct {
	AgentSeq   int64
	Transcript *TranscriptRef
}

// Upload scopes of session.upload_request.
const (
	UploadResume = "resume"
	UploadFull   = "full"
)

// AgentStateSync syncs the agent namespace (agt_<kind>) by class rules (state.md §13).
type AgentStateSync interface {
	// Start returns at once; a background loop finds, tails and uploads sessions until ctx ends.
	// Calling Start twice, or with a dependency missing from both AgentDeps and the arguments,
	// fails with invalid_state.
	Start(ctx context.Context, adapter AgentAdapter, tok Tokenizer, leases LeaseOracle, events EventSink) error
	// Stopped is closed once the loop of Start ended (its ctx ended and the pass in flight
	// finished and saved its state); nil before Start. The runtime waits for it before exiting.
	Stopped() <-chan struct{}
	// Registrations are what A3 sends as session.register (stream.md §7.5).
	Registrations(ctx context.Context) ([]SessionRegistration, error)
	// SyncConfig pulls and materializes the config and shared classes (machine at start); a laptop
	// uploads its own changes of the config class (state.md §13.7) and syncs shared both ways
	// (§13.1). It holds the agent state lock only for short steps and waits for a config
	// materialization that is already running, so it returns only when nothing is left to copy
	// (§13.6). When ctx ends it returns within 5 s; its records are saved by then, or as soon as
	// its pass has the lock again.
	SyncConfig(ctx context.Context) error
	// FlushSession tails to the last complete line, sends the remaining canonical events and
	// commits the resume set with epochs[sessionID] = epoch (handoff.md §2.1 R4–R5).
	FlushSession(ctx context.Context, sessionID string, epoch int64) (FlushResult, error)
	// PrepareSession waits for from.AgentSeq and the transcript version, then commits a strictly
	// appended local tail when lastHolder, else materializes; divergent files go to a conflict
	// branch (handoff.md §2.2 A2–A3, state.md §13.3–§13.4). sync_timeout after HandoffSyncStallMs
	// without progress.
	PrepareSession(ctx context.Context, sessionID string, epoch int64, from ResumeFrom, lastHolder bool) error
	// Apply pulls the agent namespace to the router head now, materializes the shared class and at
	// most the first group of the config class, and returns the applied seq (handoffs, and on a
	// machine before a prompt or a new session, state.md §14.6). It never
	// waits for a config materialization: while one runs it skips the config class, else it leaves
	// what is beyond the first group to the background pass (state.md §13.6).
	Apply(ctx context.Context) (appliedSeq int64, err error)
	// Upload answers session.upload_request (scope UploadResume or UploadFull). A session this
	// device may not write (not its lease, not its registration) fails with not_lease_holder.
	Upload(ctx context.Context, sessionID, scope string) error
	// OnStaleEpoch moves local changes to a conflict branch, then re-materializes (state.md §13.4).
	OnStaleEpoch(ctx context.Context, sessionID string, currentEpoch int64) error
	// OnHead is the sync.head hint for the agent namespace. Never blocks.
	OnHead(ns string, seq int64)
	// Status is the agent namespace state for device.status.
	Status() []NamespaceSyncStatus
	// Warnings are the current agent-state warnings (session_large, conflict_branch, …) for
	// device.status warnings.
	Warnings() []Warning
	// InFolder pulls the agent namespace to the router's head and says what it has of a folder of a space: known is a
	// conversation that worked in it, its memory or its entry in the stored settings; coming is one of them that is still on
	// its way here (keep-here.md §4). What the agent of this device no longer keeps is not coming.
	InFolder(ctx context.Context, spaceID, path string) (known, coming bool, err error)
	// Opens is called before a folder syncs again, while it is still kept: the records of its memory files that are not on this
	// disk are forgotten, so that a file that went meanwhile comes again and is no delete (keep-here.md §7).
	Opens(ctx context.Context, spaceID, folder string) error
}

// ---------------------------------------------------------------------------------------------
// AgentAdapter (A2 implements; A3 and AgentStateSync use), agents.md §1
// ---------------------------------------------------------------------------------------------

// AgentCaps are an agent's capabilities (Claude: all true).
type AgentCaps struct {
	ACPResume           bool
	ACPLoad             bool
	ACPList             bool
	ElicitationForm     bool
	TUIHooks            bool
	BuiltInContinuation bool
}

// AgentCredential is the one credential passed to a machine agent (agents.md §2.2). Never log it.
type AgentCredential struct {
	Kind  AuthKind // AuthSubscription (CLAUDE_CODE_OAUTH_TOKEN) or AuthAPIKey (ANTHROPIC_API_KEY)
	Value string
}

// SpawnOptions start one adapter process. Credential is nil on the laptop (the agent inherits the
// user's login). The user the agent runs as (luna on the machine, agents.md §2.2) is fixed when
// the adapter is constructed, not per spawn.
type SpawnOptions struct {
	Cwd string
	// Untrusted: nobody trusted the folder's own files here, so a machine puts nothing of the project on the agent's PATH
	// (environment.md §10.5).
	Untrusted  bool
	Credential *AgentCredential
	LogDir     string
	// Executable is the absolute path of the agent CLI (CLAUDE_CODE_EXECUTABLE, agents.md §2.1).
	Executable string
	// Home, ConfigDir and TmpDir are the HOME, CLAUDE_CONFIG_DIR and CLAUDE_CODE_TMPDIR values;
	// empty means "do not set" (agents.md §2.2).
	Home      string
	ConfigDir string
	TmpDir    string
	// LogName is the stderr log file name inside LogDir. The runtime passes agent-<sessionId>.log
	// (agent-<requestId>.log while a session.create has no session id yet); empty means
	// agent-<ULID>.log.
	LogName string
	// ExtraEnv are additional KEY=VALUE pairs (ContinuationEnv, tests); never credentials.
	ExtraEnv []string
}

// LocalSession is a session found on this device's disk (agents.md §3.1).
type LocalSession struct {
	SessionID string
	CwdAbs    string
	// StartAbs is the folder the session was started in; "" when it is not known.
	StartAbs       string
	TranscriptPath string
	CreatedAt      int64
	UpdatedAt      int64
	Title          string
	StateBytes     int64
	// WorkedIn are the folders that lines of the transcript name, its subagents' too, as they stand there, each with the time
	// of its newest line (keep-here.md §2). Nil: the agent's record names one folder, and that is CwdAbs. Nil too in ListLocal of
	// an agent that is an agentstate.WorkLister: only ListWorked and LocalSession read a session to its end.
	WorkedIn map[string]int64
}

// SessionFiles are a session's device paths, found by scanning (never by computing enc).
type SessionFiles struct {
	Transcript     string
	SessionDir     string
	FileHistoryDir string
	UploadsDir     string
	ScratchpadDir  string
}

// State file sets (state.md §13.2).
const (
	StateSetResume = "resume"
	StateSetLazy   = "lazy"
)

// StateFile maps a logical agent-namespace path to a device path (state.md §13.2).
type StateFile struct {
	LogicalPath string
	DevicePath  string
	Class       SyncClass
	Tokenize    bool
	Set         string // StateSetResume or StateSetLazy
	// Skip is set for a folder, file or symlink of the config trees that a path rule skips
	// (state.md §13.5): it is listed once, not entered and never uploaded.
	Skip SkipReason
}

// TailCheckpoint is where a transcript tail stopped. State is adapter-owned (block ordinals per
// message id, …); callers persist the checkpoint as is.
type TailCheckpoint struct {
	Offset   int64
	TailHash string
	State    json.RawMessage
}

// TailResult is one Tail step. Rewritten means the file shrank or its tail changed: the events
// were recomputed from the whole file and the caller compares keys with EventSink.KnownKeys.
type TailResult struct {
	Events     []CanonicalEventInput
	Checkpoint TailCheckpoint
	Rewritten  bool
}

// HookInstaller edits the agent's user settings without clobbering them (agents.md §4.2).
type HookInstaller interface {
	// Install adds or replaces Lunafold's hook groups pointing at executable, which must be an
	// absolute path whose base name is lunafold.
	Install(ctx context.Context, executable string) error
	// Uninstall removes only Lunafold's hook groups.
	Uninstall(ctx context.Context) error
	// Check reports the doctor checks of agents.md §4.6 (hooks part).
	Check(ctx context.Context) ([]DoctorCheck, error)
}

// AgentAdapter is everything agent-specific; nothing outside it may assume Claude.
type AgentAdapter interface {
	Kind() string
	Capabilities() AgentCaps
	// Spawn starts one adapter process in its own process group (agents.md §2.1–§2.3).
	Spawn(ctx context.Context, opts SpawnOptions) (AgentProcess, error)
	// ClientCapabilities is the ACP clientCapabilities JSON to advertise (agents.md §2.4).
	ClientCapabilities() json.RawMessage
	ListLocal(ctx context.Context) ([]LocalSession, error)
	// Locate finds a session's files; not_found when the transcript is missing.
	Locate(ctx context.Context, sessionID string) (SessionFiles, error)
	StateMap(ctx context.Context, sessionID string) ([]StateFile, error)
	SharedAndConfigMap(ctx context.Context, spaces []LocalSpace) ([]StateFile, error)
	// Sanitize removes secrets before upload (state.md §14); it never fails open: an unparsable
	// file is an error.
	Sanitize(logicalPath string, data []byte) ([]byte, []Redaction, error)
	ProjectDirName(cwdAbs string) string
	// Tail reads complete lines after cp from r (size bytes long) and maps them to events
	// (agents.md §3.3). Pure: no I/O besides r.
	Tail(r io.ReaderAt, size int64, cp TailCheckpoint) (TailResult, error)
	TurnState(ctx context.Context, sessionID string) (TurnState, error)
	// Title is the display title or "" (agents.md §3.5).
	Title(ctx context.Context, sessionID string) (string, error)
	// AuthStatus is what the agent says about its own sign-in (agents.md §3.6). The end of ctx never cuts a check
	// short: the check goes on, and the caller gets the last answer, or an error while there is none (D-357).
	AuthStatus(ctx context.Context) (AgentAuthStatus, error)
	// ContinuationEnv are KEY=value pairs set on every agent start (agents.md §3.7).
	ContinuationEnv() []string
	// ContinuationPrompt is the handoff.md §11 prompt for sessionID, including the stopped
	// subagents read from the session's transcript tail (§11 rule 9); without a readable
	// transcript that sentence is left out.
	ContinuationPrompt(ctx context.Context, sessionID string, c Continuation) string
	// TUIResumeArgv is the command that resumes a session in a terminal that had it open here, prompt optional. Nobody types
	// it, so it names the permission mode: the one that this device's own hooks saw there last, never one that needs the
	// owner's yes on the word of a transcript, which the router can write (modes.md §6.1).
	TUIResumeArgv(sessionID, prompt string) []string
	// Hooks returns nil when the agent has no TUI hooks.
	Hooks() HookInstaller
	// SessionMeta is the `_meta` of ACP session/new and session/resume, nil for none. picked is the mode of OwnerYesModes
	// that the owner picked for the session, "" for every other mode: the agent is opened for it, and for the modes before
	// it in that list. Every other mode in which a model or nothing answers a permission question is off inside the agent,
	// whatever a transcript, a settings file or a subagent names (agents.md §2.4, D-347, D-375).
	SessionMeta(picked string) json.RawMessage
	// SessionMode is the permission mode the session's last prompt ran in, from its transcript; "" when that is unknown.
	SessionMode(ctx context.Context, sessionID string) string
	// FolderTrust lists what the files of the session folder cwdAbs can make the agent run, read from this device's disk
	// only (it never runs git), and whether the agent itself trusts the folder here (agents.md §3.9, D-344). rootAbs is
	// the space's folder, which a digest's folder is relative to. picked is the owner's pick as in SessionMeta: in a mode
	// whose second model reads the folder's standing instructions as the owner's word, those are listed too. Required: a
	// device without it cannot start a session from the web.
	FolderTrust(ctx context.Context, rootAbs, cwdAbs, picked string) (FolderTrust, error)
}

// ToolSetup is implemented by adapters that install the laptop's tools on the machine (agents.md
// §5): the runner calls SetupTools once per start, in the background after the first
// AgentStateSync.SyncConfig (machine.md §1.5), never while LUNAFOLD_ACP_AGENT_COMMAND is set, and
// adds the returned warnings (tool_install_failed, machine_setup_failed) to device.status.
// Laptops never call it.
type ToolSetup interface {
	SetupTools(ctx context.Context) []Warning
}

// ListedModel is one row of an agent's own list of models.
type ListedModel struct {
	Value       string
	Name        string
	Description string
}

// ModelNamer is implemented by adapters that know the exact names of their agent's models (agents.md §3.13). Without it
// a session shows the agent's own words.
type ModelNamer interface {
	// ModelName is the name people read, with its version ("Opus 5.6"), of a row of the agent's list, or of a model that
	// its records name when only Value is set. What the adapter does not know keeps the agent's own word: never a guess.
	ModelName(m ListedModel) string
	// LastModel is the model of the session's last reply, by the agent's own records; "" when they do not say.
	LastModel(ctx context.Context, sessionID string) string
}

// PhoneModes is implemented by adapters whose modes are not Claude's: the modes in which a web page may start a session
// on this device (agents.md §3.12). A session that names no mode starts in the first; none: it starts from no page.
type PhoneModes interface {
	PhoneModes() []AgentModeName
}

// AgentSignIn is implemented by adapters whose agent signs in by itself on a machine (agents.md §3.10, D-355).
// `lunafold agent login` and `lunafold agent logout` call it in the machine's container; laptops never do. Both methods
// run the agent's own program as the agent user, in the adapter's Home, with the agents' environment but no
// credential in it. stdin, stdout and stderr go to that program as they are (a terminal's *os.File makes it the
// program's terminal). What it reads and shows is never kept or logged and is in no error.
type AgentSignIn interface {
	// SignIn opens the agent's sign-in for at most AgentLoginWaitMs, then asks the agent about its login and returns that
	// status, whose LoginExpiresAt is the login's latest end. With ifNeeded it asks first and opens nothing when there is
	// a login. An error (agent_auth_missing) means that this sign-in did not happen: it was left, refused or ran out of
	// time, or the agent says afterwards that it has no login of its own. A login from before stays as it was.
	SignIn(ctx context.Context, ifNeeded bool, stdin io.Reader, stdout, stderr io.Writer) (AgentAuthStatus, error)
	// SignOut ends the agent's own login on this machine; nil once there is none.
	SignOut(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) error
}

// AgentProcess is a running adapter process.
type AgentProcess interface {
	// Stdin and Stdout carry newline-delimited JSON-RPC (no line limit). Read Stdout continuously.
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Pid() int
	// Wait waits for exit; it may be called from one goroutine only.
	Wait() error
	// Signal signals the whole process group.
	Signal(sig os.Signal) error
	// Kill sends SIGKILL to the process group.
	Kill() error
}

// ---------------------------------------------------------------------------------------------
// ACP client (A3 implements over AgentProcess), agents.md §2.4
// ---------------------------------------------------------------------------------------------

// JSON-RPC error codes used with ACP.
const (
	ACPMethodNotFound   = -32601
	ACPInvalidParams    = -32602
	ACPInternalError    = -32603
	ACPResourceNotFound = -32002 // session/resume of an unknown session
)

// ACPError is a JSON-RPC error returned by the agent.
type ACPError struct {
	Code    int
	Message string
	Data    json.RawMessage
}

func (e *ACPError) Error() string { return "acp error " + strconv.Itoa(e.Code) + ": " + e.Message }

// ACPClient is the hand-written ACP client (no SDK). Requests are matched to responses by id; the
// client keeps reading while requests are in flight and dispatches agent requests and
// notifications to its ACPHandler. Agent errors are *ACPError; a dead process is agent_crashed.
type ACPClient interface {
	Initialize(ctx context.Context, params AcpInitializeParams) (json.RawMessage, error)
	// NewSession is session/new {cwd, mcpServers: []}; the session id is the transcript stem.
	NewSession(ctx context.Context, cwd string) (sessionID string, result json.RawMessage, err error)
	// ResumeSession is session/resume; *ACPError with ACPResourceNotFound when unknown.
	ResumeSession(ctx context.Context, sessionID, cwd string) (json.RawMessage, error)
	// Prompt runs one turn and returns the ACP stopReason. It returns when the turn ends; updates
	// arrive on the handler meanwhile.
	Prompt(ctx context.Context, sessionID string, content []AcpContentBlock) (stopReason string, err error)
	// Cancel sends session/cancel (a notification); the running Prompt then ends with cancelled.
	Cancel(sessionID string) error
	SetMode(ctx context.Context, sessionID, modeID string) error
	CloseSession(ctx context.Context, sessionID string) error
	// Close answers open agent requests cancelled and closes stdin.
	Close() error
}

// ACPHandler serves the agent side of ACP. fs/* and terminal/* are answered "method not found" by
// the client itself.
type ACPHandler interface {
	// SessionUpdate receives session/update notifications in order. Must not block.
	SessionUpdate(sessionID string, update AcpSessionUpdate)
	// RequestPermission blocks until a viewer, the terminal or a cancellation decides.
	RequestPermission(ctx context.Context, sessionID string, toolCall AcpToolCallUpdate, options []AcpPermissionOption) (AcpRequestPermissionOutcome, error)
	// CreateElicitation answers elicitation/create (form mode); params are the raw request params.
	CreateElicitation(ctx context.Context, params json.RawMessage) (AcpCreateElicitationResponse, error)
}

// ---------------------------------------------------------------------------------------------
// LeaseOracle (A3 implements; A2 uses), architecture.md §5.6
// ---------------------------------------------------------------------------------------------

// LeaseChangeKind (modes.md §5.5).
type LeaseChangeKind string

const (
	LeaseChangeGranted  LeaseChangeKind = "granted"
	LeaseChangeReleased LeaseChangeKind = "released"
	LeaseChangeLost     LeaseChangeKind = "lost"
	// LeaseChangeFenced: self-fenced, or suspended after a wake until welcome confirms the lease.
	LeaseChangeFenced LeaseChangeKind = "fenced"
	// LeaseChangeResumed: a suspended lease was confirmed again.
	LeaseChangeResumed LeaseChangeKind = "resumed"
)

// LeaseChange is one lease transition on this device.
type LeaseChange struct {
	SessionID string
	Epoch     int64
	Kind      LeaseChangeKind
	At        time.Time
}

// LeaseOracle answers "may this device write session state now?".
type LeaseOracle interface {
	// Held is ok only while the lease is granted or active here and not self-fenced.
	Held(sessionID string) (epoch int64, ok bool)
	// LastHolder is ok when this device released or lost the lease at epoch and has seen no higher
	// grant; the router has the final word (stale_epoch).
	LastHolder(sessionID string) (epoch int64, ok bool)
	// Registrar is true while the session has never been leased (epoch 0) and this device's
	// session.register created it: fencing rule (c) of modes.md §5.3 lets it upload with epoch 0.
	Registrar(sessionID string) bool
	// Watch calls fn for every change until cancel is called.
	Watch(fn func(LeaseChange)) (cancel func())
}

// ---------------------------------------------------------------------------------------------
// EventSink (A3 implements; A2 and the ACP client use), architecture.md §5.7
// ---------------------------------------------------------------------------------------------

// EventSink sends session events and state to the router.
type EventSink interface {
	// Canonical sends session.events in order, at most EventsPageMax per message, and returns one
	// seq per event after the ack. stale_epoch and not_lease_holder are returned as *Error.
	Canonical(ctx context.Context, sessionID string, epoch int64, events []CanonicalEventInput) ([]int64, error)
	// Ephemeral never blocks: events are coalesced every EphemeralFlushIntervalMs and dropped
	// while offline.
	Ephemeral(sessionID string, epoch int64, events []EphemeralEvent)
	// State sends session.state.
	State(ctx context.Context, msg SessionStateMsg) error
	// KnownKeys returns what the router already has (GET /v1/sessions/{id}/event-keys, all
	// pages), so a new holder's tailer skips identical events and re-emits changed ones.
	KnownKeys(ctx context.Context, sessionID string) (map[string]EventKeyInfo, error)
}

// ---------------------------------------------------------------------------------------------
// Tokenizer (A2 implements and uses), architecture.md §5.8
// ---------------------------------------------------------------------------------------------

// Tokenizer converts device paths to path tokens and back (state.md §15). Pure and lossless:
// DetokenizeFile(TokenizeFile(x)) == x on one device.
type Tokenizer interface {
	Profile() PathProfile
	// TokenizeFile handles JSONL and JSON line by line, other text by string transform; binary
	// files are returned untouched.
	TokenizeFile(logicalPath string, data []byte) ([]byte, error)
	DetokenizeFile(logicalPath string, data []byte) ([]byte, error)
	TokenizeString(s string) string
	DetokenizeString(s string) string
}

// ---------------------------------------------------------------------------------------------
// Runtime seams inside A3 (router client, port tunnel, power events, Keychain, clock)
// ---------------------------------------------------------------------------------------------

// ConnState is the router connection state.
type ConnState string

const (
	ConnConnecting   ConnState = "connecting"
	ConnReady        ConnState = "ready" // welcome received
	ConnDisconnected ConnState = "disconnected"
)

// MessageHandler handles a router→device message. For messages with an id the client sends an
// ack with result (nil = no result) or an error frame when err is non-nil.
type MessageHandler func(ctx context.Context, msg Message) (result any, err error)

// RouterClient is the device WebSocket client of /v1/ws/device (stream.md). It reconnects with
// backoff (ReconnectBaseMs × ReconnectFactor up to ReconnectMaxMs), sends hello and the heartbeat,
// and never has more than WsMaxInFlight unacked requests in flight.
type RouterClient interface {
	// Call stamps msg with a new id, sends it and waits for the ack (AckTimeoutMs, then
	// unavailable). It returns the ack result (nil when none); an error frame becomes *Error.
	Call(ctx context.Context, msg Message) (json.RawMessage, error)
	// Send stamps and sends a message that gets no ack; it fails with unavailable while offline.
	Send(msg Message) error
	// Handle registers the handler of a router→device message type (one per type).
	Handle(msgType string, h MessageHandler)
	// Welcome returns the latest welcome of the current connection.
	Welcome() (DeviceWelcomeMsg, bool)
	State() ConnState
	// OnState calls fn on every state change until cancel is called.
	OnState(fn func(ConnState)) (cancel func())
}

// Announcer is a RouterClient that can write one request ahead of everything else: outside the
// WsMaxInFlight limit, before any frame asked for after Announce returns (only a frame being
// written at that moment goes first), without holding the caller for the network. wait returns the
// ack as Call does. A laptop sends presence.sleeping and presence.awake this way: the network may be
// gone a moment after a sleep is announced, and the router's sleep deadline needs only that frame
// (handoff.md §3, D-185).
type Announcer interface {
	Announce(ctx context.Context, msg Message) (wait func() (json.RawMessage, error), err error)
}

// CallResult calls msg and decodes the ack result into R.
func CallResult[R any](ctx context.Context, c RouterClient, msg Message) (R, error) {
	var r R
	raw, err := c.Call(ctx, msg)
	if err != nil {
		return r, err
	}
	if RawIsNull(raw) {
		return r, NewError(CodeInvalidMessage, msg.MsgType()+": ack without result")
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return r, NewError(CodeInvalidMessage, msg.MsgType()+": "+err.Error())
	}
	return r, nil
}

// PortConn is a connection that a program of this laptop made to a forwarded port: a *net.TCPConn, or
// one that checks its first bytes as they are read (stream.md §12.4).
type PortConn interface {
	net.Conn
	// SetLinger(0) makes Close a reset.
	SetLinger(sec int) error
}

// PortTunnel carries such connections to the laptop's machines (stream.md §12.2).
type PortTunnel interface {
	// Connect joins conn to port on machineID and returns when the connection is over, with conn
	// closed: by a FIN after the machine's program closed its side, else by a reset. It waits
	// TunnelDialTimeoutMs for a tunnel (else unavailable) and for a free stream as long as it takes;
	// forbidden and not_found are the machine's 403 and 502. The end of ctx resets the connection.
	Connect(ctx context.Context, machineID string, port int, conn PortConn) error
}

// PowerEventKind is a system power transition.
type PowerEventKind string

const (
	// PowerWillSleep: the system asks to sleep. Every subscriber must call Allow once it has
	// flushed (or SleepFlushBudgetMs passed); sleep proceeds after all allowed or the budget ends.
	PowerWillSleep PowerEventKind = "will_sleep"
	// PowerDidWake: the system woke fully (display on or user activity); leases are suspended
	// until confirmed (modes.md §5.5) and the laptop claims presence again.
	PowerDidWake PowerEventKind = "did_wake"
	// PowerDarkWake: a maintenance (dark) wake: leases are suspended as for PowerDidWake, the
	// device may sync, but it does not send presence.awake (modes.md §2, CR-36).
	PowerDarkWake PowerEventKind = "dark_wake"
	// PowerWillShutdown: the system or user is shutting down; Allow as for PowerWillSleep.
	PowerWillShutdown PowerEventKind = "will_shutdown"
	// PowerDisplayOff: a PC with Modern Standby turned its display off, perhaps to sleep soon:
	// waiting uploads start at once, nothing else changes (D-429). No Allow.
	PowerDisplayOff PowerEventKind = "display_off"
)

// PowerEvent is one power transition. Allow is nil for PowerDidWake and safe to call twice.
// Unannounced marks a PowerDidWake that no system event announced: the freeze watch of Linux and
// Windows found that the computer did not run for FreezeDetectMs (D-186). The socket is dead after
// such a pause, so the device closes it before it reconnects.
type PowerEvent struct {
	Kind        PowerEventKind
	At          time.Time
	Allow       func()
	Unannounced bool
}

// PowerEvents delivers power transitions (IOKit on macOS; logind and the freeze watch on Linux; a
// hidden window and the freeze watch on Windows; nothing on the machine).
type PowerEvents interface {
	Subscribe(fn func(PowerEvent)) (cancel func())
}

// ErrSecretNotFound is returned by SecretStore.Get for a missing item.
var ErrSecretNotFound = errors.New("contract: secret not found")

// SecretStore keeps device secrets: the macOS Keychain under service KeychainService on the laptop
// (config.md §2), the environment on the machine. Values are never logged.
type SecretStore interface {
	Get(ctx context.Context, account KeychainAccount) (string, error)
	Set(ctx context.Context, account KeychainAccount, value string) error
	// Delete is a no-op for a missing item.
	Delete(ctx context.Context, account KeychainAccount) error
}

// Clock is time for code that tests drive with a fake.
type Clock interface {
	Now() time.Time
	NewTimer(d time.Duration) Timer
	NewTicker(d time.Duration) Ticker
}

// RouterClock is the router's clock as a device knows it from a welcome. The zero value is the device's own clock.
type RouterClock struct{ serverTime, at time.Time }

// NewRouterClock is the clock of a router that said serverTime when this device's clock said at.
func NewRouterClock(serverTime int64, at time.Time) RouterClock {
	return RouterClock{time.UnixMilli(serverTime), at}
}

// Now is the router's time when this device's clock says now. What passed since the welcome is the longer of the two ways
// to count it: the wall clock goes back when it is put right, and Go's own one stands still while a computer sleeps.
func (c RouterClock) Now(now time.Time) time.Time {
	if c.at.IsZero() {
		return now
	}
	return c.serverTime.Add(max(now.Sub(c.at), now.Round(0).Sub(c.at.Round(0))))
}

// Timer is a time.Timer.
type Timer interface {
	C() <-chan time.Time
	Stop() bool
	Reset(d time.Duration) bool
}

// Ticker is a time.Ticker.
type Ticker interface {
	C() <-chan time.Time
	Stop()
	Reset(d time.Duration)
}

// SystemClock is the real Clock.
var SystemClock Clock = systemClock{}

type systemClock struct{}

func (systemClock) Now() time.Time                   { return time.Now() }
func (systemClock) NewTimer(d time.Duration) Timer   { return sysTimer{time.NewTimer(d)} }
func (systemClock) NewTicker(d time.Duration) Ticker { return sysTicker{time.NewTicker(d)} }

type sysTimer struct{ t *time.Timer }

func (t sysTimer) C() <-chan time.Time        { return t.t.C }
func (t sysTimer) Stop() bool                 { return t.t.Stop() }
func (t sysTimer) Reset(d time.Duration) bool { return t.t.Reset(d) }

type sysTicker struct{ t *time.Ticker }

func (t sysTicker) C() <-chan time.Time   { return t.t.C }
func (t sysTicker) Stop()                 { t.t.Stop() }
func (t sysTicker) Reset(d time.Duration) { t.t.Reset(d) }
