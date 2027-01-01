package contract

import "fmt"

// Types of contracts/schema/state.json (state.md).

// Chunk is one content-addressed piece of a file (state.md §2).
type Chunk struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// EntryKind (state.json EntryKind).
type EntryKind string

const (
	EntryFile    EntryKind = "file"
	EntryDir     EntryKind = "dir"
	EntrySymlink EntryKind = "symlink"
)

// ConflictOf marks a conflict copy (state.md §8).
type ConflictOf struct {
	Path       string `json:"path"`
	DeviceName string `json:"deviceName"`
	At         int64  `json:"at"`
}

// Entry is one path in a namespace (state.md §2.3). EntryWithChunks is the same type with Chunks set.
type Entry struct {
	// Path is relative, NFC; "" is the root directory.
	Path    string    `json:"path"`
	Kind    EntryKind `json:"kind"`
	Version int64     `json:"version"`
	Size    int64     `json:"size"`
	MtimeMs int64     `json:"mtimeMs"`
	Exec    bool      `json:"exec"`
	Chunks  []Chunk   `json:"chunks,omitzero"`
	CRC32   string    `json:"crc32,omitempty"`
	// ContentID is set for files and symlinks (state.md §2.3).
	ContentID string `json:"contentId,omitempty"`
	// Etag is the quoted content id; null for directories.
	Etag   *string `json:"etag"`
	Target string  `json:"target,omitempty"`
	// DeviceID is the writer: dev_…, apw_…, wss_… or router.
	DeviceID    string      `json:"deviceId"`
	DeviceName  string      `json:"deviceName"`
	CommittedAt int64       `json:"committedAt"`
	ConflictOf  *ConflictOf `json:"conflictOf"`
	// Data (only in the router's answers): the file is a big file by now, and this entry stays as it was for devices that do
	// not know those (data-moves.md §4.5). A device with the capability data leaves it alone.
	Data bool `json:"data,omitempty"`
	// DataOn (only beside Data, from a router where the way for big files is asleep): the name of a machine that has a newer
	// version of this file, and whose program is an earlier one or that was removed. This entry is the older one (data-moves.md §2.1).
	DataOn string `json:"dataOn,omitempty"`
	// WasData (only in the router's answers): a big file had this path, and ended as this version, with this entry or before it
	// (data-moves.md §4.5). nil: the router knows of none.
	WasData *int64 `json:"wasData,omitempty"`
	// NeverSyncOverride: a laptop committed this never-synced-list path under its per-space
	// override (state.md §10.3).
	NeverSyncOverride bool `json:"neverSyncOverride,omitempty"`
	// Result: a command's result that was asked for by its name. A device writes it although git ignores the path (state.md §10.5).
	Result bool `json:"result,omitempty"`
	// Cut, only with Result: its command was cut off soon after it wrote it, so it can be half of a file. A device keeps the one before.
	Cut bool `json:"cut,omitempty"`
	// Wal: this SQLite database went up with its -wal, in one commit and with one stamp. Without the two together nobody has all its rows.
	Wal bool `json:"wal,omitempty"`
	// BytesFrom is whose bytes these are, when the writer only renamed, copied or touched the file (state.md §4.1).
	BytesFrom string `json:"bytesFrom,omitempty"`
	// Signed is what the machine that wrote it signed (state.md §18), and stays as it came. nil: nothing did.
	Signed *ChangeSigned `json:"signed,omitempty"`
}

// EntryWithChunks is an Entry whose Chunks are present (index and change feed).
type EntryWithChunks = Entry

// Base is a commit precondition (state.md §4.1): exactly one of Version, Etag, Absent, Any.
type Base struct {
	Version *int64 `json:"version,omitzero"`
	Etag    string `json:"etag,omitempty"`
	Absent  bool   `json:"absent,omitempty"`
	Any     bool   `json:"any,omitempty"`
}

// BaseVersion requires the path's current version.
func BaseVersion(v int64) *Base { return &Base{Version: &v} }

// BaseEtag requires the path's current etag.
func BaseEtag(etag string) *Base { return &Base{Etag: etag} }

// BaseAbsent requires the path to be unmapped.
func BaseAbsent() *Base { return &Base{Absent: true} }

// BaseAny accepts any current state.
func BaseAny() *Base { return &Base{Any: true} }

// ClientGuard asks the router to hold the commit for confirmation (state.md §9).
type ClientGuard struct {
	Reason string `json:"reason"` // "batch_threshold"
}

// OnConflict (state.json OnConflict).
type OnConflict string

const (
	OnConflictFail         OnConflict = "fail"
	OnConflictConflictCopy OnConflict = "conflict_copy"
)

// CommitOptions (state.md §4.1).
type CommitOptions struct {
	AutoParents *bool                 `json:"autoParents,omitzero"`
	Force       *bool                 `json:"force,omitzero"`
	LockTokens  []string              `json:"lockTokens,omitzero"`
	ClientGuard Optional[ClientGuard] `json:"clientGuard,omitzero"`
	OnConflict  OnConflict            `json:"onConflict,omitempty"`
	// AllowProtected: web session with a fresh step-up only (state.md §10.4).
	AllowProtected bool `json:"allowProtected,omitempty"`
}

// CommitOp (state.json CommitOp).
type CommitOp string

const (
	OpPut    CommitOp = "put"
	OpMkdir  CommitOp = "mkdir"
	OpDelete CommitOp = "delete"
	OpMove   CommitOp = "move"
	OpCopy   CommitOp = "copy"
	// OpSign gives the entry, or the delete, that is there another signature (state.md §18.8).
	OpSign CommitOp = "sign"
)

// Change is one commit change: the union of PutChange, MkdirChange, DeleteChange, MoveChange, CopyChange and
// SignAgainChange, discriminated by Op. Use the constructors; fields that do not belong to Op stay zero.
type Change struct {
	Op CommitOp `json:"op"`
	// Path is set for put, mkdir and delete.
	Path string `json:"path,omitempty"`
	// From and To are set for move and copy.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// Base is required except for copy, where it is optional.
	Base   *Base     `json:"base,omitzero"`
	ToBase *Base     `json:"toBase,omitzero"`
	Kind   EntryKind `json:"kind,omitempty"` // put: file or symlink
	Size   *int64    `json:"size,omitzero"`
	Chunks []Chunk   `json:"chunks,omitzero"`
	CRC32  string    `json:"crc32,omitempty"`
	// ContentID is required for put.
	ContentID string `json:"contentId,omitempty"`
	Exec      *bool  `json:"exec,omitzero"`
	// MtimeMs is required for put and mkdir, optional for move.
	MtimeMs    *int64      `json:"mtimeMs,omitzero"`
	Target     string      `json:"target,omitempty"`
	ConflictOf *ConflictOf `json:"conflictOf,omitzero"`
	Recursive  *bool       `json:"recursive,omitzero"`
	// SeenSeq (recursive delete, and mkdir with MovedFrom): the namespace seq the writer had applied;
	// entries written after it stay (state.md §4.1).
	SeenSeq *int64 `json:"seenSeq,omitzero"`
	// FromData (put): the file was a big file until now, at this version, and is an ordinary one with this commit
	// (data-moves.md §4.5).
	FromData *int64 `json:"fromData,omitzero"`
	// NeverSyncOverride (put, laptops only): state.md §10.3.
	NeverSyncOverride bool `json:"neverSyncOverride,omitempty"`
	// Result and Cut (put, devices only): state.md §10.5.
	Result bool `json:"result,omitempty"`
	Cut    bool `json:"cut,omitempty"`
	Wal    bool `json:"wal,omitempty"` // Entry.Wal
	// BytesFrom (put): the other writer whose bytes these are, when this device only renamed, copied or touched the
	// file (state.md §4.1).
	BytesFrom string `json:"bytesFrom,omitempty"`
	// MovedFrom (mkdir): the path this folder had on the device's disk before it was renamed or
	// moved, and MovedFromVersion the version of its entry there as the device knew it; the projects
	// in it keep their ids (state.md §4.1).
	MovedFrom        string `json:"movedFrom,omitempty"`
	MovedFromVersion *int64 `json:"movedFromVersion,omitzero"`
	// Signed (put, mkdir, delete, sign): this device's signature over the change (state.md §18.1).
	Signed *ChangeSigned `json:"signed,omitempty"`
}

// PutFile returns a put of a regular file.
func PutFile(path string, base *Base, chunks []Chunk, crc32 string, mtimeMs int64, exec bool) Change {
	var size int64
	for _, c := range chunks {
		size += c.Size
	}
	if chunks == nil {
		chunks = []Chunk{}
	}
	return Change{Op: OpPut, Path: path, Base: base, Kind: EntryFile, Size: &size, Chunks: chunks, CRC32: crc32,
		ContentID: ContentID(chunks), Exec: &exec, MtimeMs: &mtimeMs}
}

// PutSymlink returns a put of a symlink.
func PutSymlink(path string, base *Base, target string, mtimeMs int64) Change {
	size := int64(len(target))
	return Change{Op: OpPut, Path: path, Base: base, Kind: EntrySymlink, Size: &size,
		ContentID: SymlinkContentID(target), MtimeMs: &mtimeMs, Target: target}
}

// Mkdir returns a mkdir change.
func Mkdir(path string, base *Base, mtimeMs int64) Change {
	return Change{Op: OpMkdir, Path: path, Base: base, MtimeMs: &mtimeMs}
}

// Delete returns a delete change; recursive is needed for non-empty directories.
func Delete(path string, base *Base, recursive bool) Change {
	c := Change{Op: OpDelete, Path: path, Base: base}
	if recursive {
		c.Recursive = &recursive
	}
	return c
}

// SignAgain returns a change that signs again what is at path (state.md §18.8).
func SignAgain(path string, base *Base, signed ChangeSigned) Change {
	return Change{Op: OpSign, Path: path, Base: base, Signed: &signed}
}

// DeleteSeen returns a recursive delete of what its writer saw: entries written after seenSeq, the
// namespace seq the writer had applied, stay with the directories above them (state.md §4.1).
func DeleteSeen(path string, base *Base, seenSeq int64) Change {
	c := Delete(path, base, true)
	c.SeenSeq = &seenSeq
	return c
}

// Move returns a move change; toBase may be nil.
func Move(from, to string, base, toBase *Base) Change {
	return Change{Op: OpMove, From: from, To: to, Base: base, ToBase: toBase}
}

// Copy returns a copy change; base and toBase may be nil.
func Copy(from, to string, base, toBase *Base) Change {
	return Change{Op: OpCopy, From: from, To: to, Base: base, ToBase: toBase}
}

// CommitRequest (state.md §4.1).
type CommitRequest struct {
	IdempotencyKey string   `json:"idempotencyKey"`
	Changes        []Change `json:"changes"`
	// Epochs maps session ids to the epoch the writer holds (agent namespaces, state.md §13.4).
	Epochs map[string]int64 `json:"epochs,omitzero"`
	// Seen maps the ids of sessions that this computer does not hold to the stored version of their transcript that its copy
	// goes on from, 0: none is stored (state.md §13.4). It counts while sessions of our own are off.
	Seen    map[string]int64 `json:"seen,omitzero"`
	Options *CommitOptions   `json:"options,omitzero"`
	Message *string          `json:"message,omitzero"`
}

// CommitResultItem (state.md §4.3).
type CommitResultItem struct {
	Op       CommitOp `json:"op"`
	Path     string   `json:"path"`
	Entry    *Entry   `json:"entry"`
	Previous *Entry   `json:"previous"`
	Affected int64    `json:"affected"`
	// Kept: a recursive delete with seenSeq that left entries in place (then Entry is the
	// directory, which stays).
	Kept *KeptEntries `json:"kept,omitzero"`
}

// KeptEntries are the entries a recursive delete left because they were written after its seenSeq
// (state.md §4.3): how many, and at most KeptPathsMax of their paths.
type KeptEntries struct {
	Count int64    `json:"count"`
	Paths []string `json:"paths"`
}

// KeptPathsMax is the most paths KeptEntries lists.
const KeptPathsMax = 20

// ConflictCopy reports where an onConflict: conflict_copy commit wrote the file.
type ConflictCopy struct {
	RequestedPath string `json:"requestedPath"`
	Path          string `json:"path"`
}

// CommitResult (state.md §4.3).
type CommitResult struct {
	Seq          int64              `json:"seq"`
	CommittedAt  int64              `json:"committedAt"`
	Results      []CommitResultItem `json:"results"`
	ConflictCopy *ConflictCopy      `json:"conflictCopy"`
}

// ChangeItem is one path of a ChangeRecord; Op is put, mkdir or delete.
type ChangeItem struct {
	Path      string   `json:"path"`
	Op        CommitOp `json:"op"`
	Entry     *Entry   `json:"entry"`
	MovedFrom *string  `json:"movedFrom"`
	// WasData, of a delete, is as Entry.WasData: the big file ended before it.
	WasData *int64 `json:"wasData,omitempty"`
	// Signed, of a delete: an entry has its own (state.md §18.6).
	Signed *ChangeSigned `json:"signed,omitempty"`
}

// ChangeRecord is one commit in the change feed (state.md §6).
type ChangeRecord struct {
	Seq         int64        `json:"seq"`
	CommittedAt int64        `json:"committedAt"`
	DeviceID    string       `json:"deviceId"`
	DeviceName  string       `json:"deviceName"`
	Message     *string      `json:"message"`
	Items       []ChangeItem `json:"items"`
}

// ChangesPage (state.md §6, files-api.md §8.2).
type ChangesPage struct {
	Head      int64          `json:"head"`
	Changes   []ChangeRecord `json:"changes"`
	NextSince int64          `json:"nextSince"`
	HasMore   bool           `json:"hasMore"`
	// Kept are the folders of this space that are kept on one computer, only for a server: nothing at or below them is in the
	// answer (keep-here.md §5).
	Kept []string `json:"kept,omitempty"`
}

// HistoryOp (state.json HistoryOp).
type HistoryOp string

const (
	HistoryPut     HistoryOp = "put"
	HistoryMkdir   HistoryOp = "mkdir"
	HistoryDelete  HistoryOp = "delete"
	HistoryMoveIn  HistoryOp = "move_in"
	HistoryMoveOut HistoryOp = "move_out"
	HistoryCopyIn  HistoryOp = "copy_in"
	HistoryRestore HistoryOp = "restore"
)

// HistoryVersion (state.md §7.1).
type HistoryVersion struct {
	Seq         int64     `json:"seq"`
	Op          HistoryOp `json:"op"`
	Entry       *Entry    `json:"entry"`
	DeviceID    string    `json:"deviceId"`
	DeviceName  string    `json:"deviceName"`
	CommittedAt int64     `json:"committedAt"`
	Message     *string   `json:"message"`
	// Signed, of a delete: an entry has its own.
	Signed *ChangeSigned `json:"signed,omitempty"`
}

// HistoryPage (state.md §7.1).
type HistoryPage struct {
	Versions      []HistoryVersion `json:"versions"`
	NextBeforeSeq *int64           `json:"nextBeforeSeq"`
}

// RestoreRequest (files-api.md §8.4).
type RestoreRequest struct {
	IdempotencyKey string `json:"idempotencyKey"`
	Path           string `json:"path"`
	Seq            int64  `json:"seq"`
	To             string `json:"to,omitempty"`
	Recursive      *bool  `json:"recursive,omitzero"`
	Base           *Base  `json:"base,omitzero"`
}

// DeletedItem (files-api.md §8.5).
type DeletedItem struct {
	Path       string `json:"path"`
	DeletedSeq int64  `json:"deletedSeq"`
	DeletedAt  int64  `json:"deletedAt"`
	DeviceName string `json:"deviceName"`
	LastEntry  Entry  `json:"lastEntry"`
	// Signed is the delete's.
	Signed *ChangeSigned `json:"signed,omitempty"`
}

// DeletedPage (files-api.md §8.5).
type DeletedPage struct {
	Items      []DeletedItem `json:"items"`
	NextCursor *string       `json:"nextCursor"`
}

// LockDepth is 0 or "infinity" on the wire.
type LockDepth string

const (
	DepthZero     LockDepth = "0"
	DepthInfinity LockDepth = "infinity"
)

// MarshalJSON encodes 0 or "infinity".
func (d LockDepth) MarshalJSON() ([]byte, error) {
	switch d {
	case DepthZero:
		return []byte("0"), nil
	case DepthInfinity:
		return []byte(`"infinity"`), nil
	}
	return nil, fmt.Errorf("contract: invalid lock depth %q", string(d))
}

// UnmarshalJSON accepts 0 or "infinity".
func (d *LockDepth) UnmarshalJSON(b []byte) error {
	switch string(b) {
	case "0":
		*d = DepthZero
	case `"infinity"`:
		*d = DepthInfinity
	default:
		return fmt.Errorf("contract: invalid lock depth %s", b)
	}
	return nil
}

// LockScope (state.json LockScope).
type LockScope string

const (
	LockExclusive LockScope = "exclusive"
	LockShared    LockScope = "shared"
)

// LockKind (state.json LockKind).
type LockKind string

const (
	LockAdvisory LockKind = "advisory"
	LockWebDAV   LockKind = "webdav"
)

// LockReason (state.json LockReason).
type LockReason string

const (
	LockReasonOpenInApp    LockReason = "open_in_app"
	LockReasonUploading    LockReason = "uploading"
	LockReasonAgentWriting LockReason = "agent_writing"
	LockReasonUser         LockReason = "user"
	LockReasonEditing      LockReason = "editing"
	LockReasonWebDAV       LockReason = "webdav"
)

// LockHolderKind (state.json LockHolderKind).
type LockHolderKind string

const (
	HolderDevice      LockHolderKind = "device"
	HolderAppPassword LockHolderKind = "app_password"
	HolderWebSession  LockHolderKind = "web_session"
	HolderAdmin       LockHolderKind = "admin"
)

// LockHolder (state.md §11.1).
type LockHolder struct {
	Kind LockHolderKind `json:"kind"`
	ID   string         `json:"id"`
	Name string         `json:"name"`
}

// Lock (state.md §11.1). Token is null in listings of other principals' locks.
type Lock struct {
	LockID        string     `json:"lockId"`
	Token         *string    `json:"token"`
	Namespace     string     `json:"namespace"`
	Path          string     `json:"path"`
	Depth         LockDepth  `json:"depth"`
	Scope         LockScope  `json:"scope"`
	Kind          LockKind   `json:"kind"`
	Reason        LockReason `json:"reason"`
	Informational bool       `json:"informational"`
	Holder        LockHolder `json:"holder"`
	Owner         *string    `json:"owner"`
	TimeoutS      int64      `json:"timeoutS"`
	CreatedAt     int64      `json:"createdAt"`
	ExpiresAt     int64      `json:"expiresAt"`
	LockNull      bool       `json:"lockNull"`
	BaseEtag      *string    `json:"baseEtag"`
	// Kept: the router made it for a folder that is kept on one computer; no list has it and no token opens it (§11.3).
	Kept bool `json:"kept,omitempty"`
}

// GuardReason (state.json GuardReason).
type GuardReason string

const (
	GuardServerThreshold      GuardReason = "server_threshold"
	GuardClientBatchThreshold GuardReason = "client_batch_threshold"
	GuardMassChange           GuardReason = "mass_change"
	GuardRecentOtherWriter    GuardReason = "recent_other_writer"
)

// GuardState (state.json GuardState).
type GuardState string

const (
	GuardPending   GuardState = "pending"
	GuardConfirmed GuardState = "confirmed"
	GuardRejected  GuardState = "rejected"
	GuardExpired   GuardState = "expired"
	GuardFailed    GuardState = "failed"
)

// GuardConfirmation is a held mass delete (state.md §9).
type GuardConfirmation struct {
	ConfirmationID string      `json:"confirmationId"`
	Namespace      string      `json:"namespace"`
	Principal      Principal   `json:"principal"`
	Reason         GuardReason `json:"reason"`
	DeleteCount    int64       `json:"deleteCount"`
	TrackedCount   int64       `json:"trackedCount"`
	Threshold      int64       `json:"threshold"`
	SamplePaths    []string    `json:"samplePaths"`
	State          GuardState  `json:"state"`
	CreatedAt      int64       `json:"createdAt"`
	ExpiresAt      int64       `json:"expiresAt"`
	ResolvedSeq    *int64      `json:"resolvedSeq"`
	// ChangeCount (reason mass_change): overwrites counted in the window.
	ChangeCount *int64 `json:"changeCount,omitempty"`
}

// CheckpointManifest describes an index checkpoint (state.md §6).
type CheckpointManifest struct {
	Namespace string   `json:"namespace"`
	Seq       int64    `json:"seq"`
	Parts     []string `json:"parts"`
	CreatedAt int64    `json:"createdAt"`
}

// RedactionReason (state.json RedactionReason).
type RedactionReason string

const (
	RedactionCredentialVar RedactionReason = "credential_var"
	RedactionSecretName    RedactionReason = "secret_name"
	RedactionSecretValue   RedactionReason = "secret_value"
	RedactionDroppedKey    RedactionReason = "dropped_key"
	RedactionLunafoldHook  RedactionReason = "lunafold_hook"
	RedactionURLCredential RedactionReason = "url_credentials"
)

// EncVector is one test vector of the project-directory name encoding (state.md §16).
type EncVector struct {
	Name          string `json:"name"`
	Input         string `json:"input"`
	Output        string `json:"output"`
	LinuxFallback string `json:"linuxFallback,omitempty"`
}

// EncVectors is examples/state/EncVectors.json (normative; A2 MUST pass every vector).
type EncVectors struct {
	Vectors []EncVector `json:"vectors"`
}

// Redaction is one value the sanitizer removed (state.md §14).
type Redaction struct {
	File    string          `json:"file"` // "settings.json" or "claude.json"
	KeyPath string          `json:"keyPath"`
	Reason  RedactionReason `json:"reason"`
}

// Redactions is the sanitizer report.
type Redactions struct {
	GeneratedAt int64       `json:"generatedAt"`
	Items       []Redaction `json:"items"`
}

// SkipReason is why a path of the config-class trees is not synced (state.json SkipReason,
// state.md §13.5).
type SkipReason string

const (
	SkipCacheDir  SkipReason = "cache_dir"
	SkipGitDir    SkipReason = "git_dir"
	SkipMacBinary SkipReason = "mac_binary"
	SkipTooLarge  SkipReason = "too_large"
	SkipHasKey    SkipReason = "has_key" // since D-880; a reader takes one that it does not know as skipped too
)

// SkippedItem is one skipped path: the folder for cache_dir and for a .git folder, else the file
// with its size.
type SkippedItem struct {
	Path   string     `json:"path"`
	Reason SkipReason `json:"reason"`
	Bytes  *int64     `json:"bytes,omitempty"`
}

// SkippedFiles is config/skipped.json: what the laptop's config upload skipped, sorted by path.
type SkippedFiles struct {
	GeneratedAt int64         `json:"generatedAt"`
	Items       []SkippedItem `json:"items"`
}

// SyncClass (state.json SyncClass, state.md §13.2).
type SyncClass string

const (
	ClassSession   SyncClass = "session"
	ClassShared    SyncClass = "shared"
	ClassConfig    SyncClass = "config"
	ClassConflicts SyncClass = "conflicts"
	ClassLocal     SyncClass = "local"
)
