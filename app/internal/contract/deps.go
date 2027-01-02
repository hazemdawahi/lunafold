package contract

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
)

// Wiring between builders (architecture.md §5): A3 constructs every component through these
// dependency structs and constructor types, so A1 and A2 can be built and tested in isolation.

// ServerProjectLists: a server holds only the projects that are used on it (server-projects.md). It is off: a server holds
// the whole folder, and the code of the lists sleeps. Only the tests of that code turn it on.
var ServerProjectLists = false

// SyncDeps are the dependencies of A1's Syncer.
type SyncDeps struct {
	Storage Storage
	Router  RouterClient
	Clock   Clock
	// Leases is not needed for space commits (they are not epoch-fenced, state.md §8.2); the
	// Syncer may ignore it.
	Leases   LeaseOracle
	Role     DeviceKind
	StateDir string // ~/.lunafold/state or /data/state
	// Settings returns the current deployment settings (welcome, settings.changed).
	Settings func() Settings
	// Spaces returns this laptop's spaces with their neverSyncOverrides (machine: nil).
	Spaces func() []LocalSpace
	// OnlyUsed: this device holds only the projects that are used on it (server-projects.md). True only while
	// ServerProjectLists is, for a server where BackgroundOnly is; false: the whole linked folder.
	OnlyUsed bool
	// Overrides are the laptop's config.md §1 overrides (fileSyncDebounceMs,
	// fullRescanIntervalS, uploadConcurrency; downloads use uploadConcurrency too); nil fields
	// and the zero value mean the config.md §9 defaults (the machine passes the zero value).
	Overrides Overrides
	// Owner is set by a machine runner that runs as root: the agent user, owner of every file and
	// directory the Syncer creates (machine.md §1.2). nil keeps the process's own.
	Owner *FileOwner
	// Rules knows the agent's files of rules in a project; nil: there are none.
	Rules RuleFiles
	// Data is the data layer of this device, and the Syncer is a SyncerData then. nil: big files are ordinary files, as they
	// were before there was one.
	Data SyncData
	// InUse says which programs have a file open, for a SQLite database that another device's version is about to replace
	// (state.md §8.3). nil: only SQLite's own locks are asked.
	InUse DataUse
	// Held are the folders of ns in which a command runs that keeps the files of its project (state.md §8.4, SyncerHold). It is
	// asked at the beginning of each round, under no lock of the Syncer, and has the right answer from the first one on. It must
	// not call the Syncer. nil: nothing is ever held.
	Held func(ns string) []string
	// Book has this device's day key and the list of machines: every change that comes is checked with it, and every one that
	// goes out is signed (state.md §18). nil: neither, as before there was a list. The launch always has one.
	Book ChangeBook
	// Runs reports whether a command of a start runs in the project around path: a result that came for a place there waits for its
	// end (state.md §10.5). nil: none does.
	Runs func(ns, path string) bool
	// HoldsKey reports whether the text of a file with this name has a key in it: such a file does not come home as a result when
	// only the folder around it was named (state.md §10.5). The text can be the bytes of a model. nil: only the names of files are looked at.
	HoldsKey func(name, text string) bool
	// EnvFiles takes the environment files that are in a space, as its paths: after the first look at the disk, and each time when they
	// are others. They never go with the files, and the part that carries their values goes by it (values.md §4.5). It must return at
	// once and not call the Syncer. nil: nobody has to know.
	EnvFiles func(spaceID string, files []string)
	// Logger receives the Syncer's log lines (paths and codes, never file contents or tokens): the
	// daemon's or the runner's log, with the component set (D-324). nil discards them.
	Logger *slog.Logger
	// OnStatus is called after what Status, Warnings or Guards says of ns has changed, at once for a state and at most
	// once a second for counts. It runs outside every lock of the Syncer and must not block. nil: nobody listens.
	OnStatus func(ns string)
}

// ChangeBook is what the Syncer asks of the keys and the lists. signing.Disk is one.
type ChangeBook interface {
	// Me is this machine's id; "" while it is on no list. Then nothing is taken and nothing sent.
	Me() string
	// List is the newest list that was taken; one with N 0: none.
	List() MachineList
	// Place is how many machines came onto the lists before this one. It stays the same for good, also when one of them leaves.
	Place() int
	// Since gives the lists that this machine follows from the one with this number and hash on, that one first; nil: it is none
	// of them, or they cannot be read now. 0 and "" give all of them.
	Since(n int64, hash string) []TakenList
	// Fresh asks the hub for newer lists. An error leaves what is known.
	Fresh(ctx context.Context) error
	// SignChangeAt signs an entry, or a delete (an entry with its path and the kind ChangeGone), over what had the stamp before.
	SignChangeAt(ns string, e Entry, before, stamp int64) (ChangeSigned, error)
	// CheckChange gives the machine that made a change. Its stamps are for the caller to compare.
	CheckChange(ns string, e Entry, s ChangeSigned) (Machine, error)
	// Ever reports whether a machine of any list that this one follows signed the change, also one that has left since.
	Ever(ns string, e Entry, s ChangeSigned) bool
	// Sign and Check are for texts: the comparison with another machine, and the owner's yes to many deletes.
	Sign(purpose SignedPurpose, text string) (Signed, error)
	Check(purpose SignedPurpose, s Signed) (Machine, error)
}

// TakenList is a list of machines that was taken, with the hash of its signed bytes and the machine that signed it.
type TakenList struct {
	MachineList
	Hash string
	By   string
}

// RuleFiles is implemented by the adapter of an agent that keeps what its owner allows it in files of the project
// (state.md §10.4).
type RuleFiles interface {
	// HasRules: the file at this path of a space is one.
	HasRules(path string) bool
	// TakesBack: now, nil when the file is gone, lacks a rule that before has.
	TakesBack(before, now []byte) bool
	// PutBack is taken, a laptop's version that took a rule back, with what own, this machine's copy, added to base
	// itself. nil: nothing.
	PutBack(taken, own, base []byte) ([]byte, error)
}

// FileOwner is the uid and gid A1 and A2 give the files and directories they create below the
// agent's directories (machine.md §1.2: the agent user `luna` on a root runner). They set it on
// the new entry's own descriptor, never by path, since the agent controls the tree.
type FileOwner struct {
	UID int
	GID int
}

// NewSyncer is A1's constructor.
type NewSyncer func(deps SyncDeps) (Syncer, error)

// AgentDeps are the dependencies of A2's AgentStateSync.
type AgentDeps struct {
	Storage   Storage
	Router    RouterClient
	Clock     Clock
	Leases    LeaseOracle
	Events    EventSink
	Tokenizer Tokenizer
	Adapter   AgentAdapter
	Role      DeviceKind
	StateDir  string
	// Overrides as in SyncDeps (transcriptSyncDebounceMs, uploadConcurrency, configDeleteWaitMs).
	Overrides Overrides
	// Owner as in SyncDeps, for what agent state materializes on the device.
	Owner *FileOwner
	// KeepOut has Tokenizer replace the values of environment files from then on (values.md §6.7): those of the project that
	// folder, an absolute path, is in, and those right in folder. It is called before the first text of that project goes up,
	// and before the text of a typed conversation for each folder in which it was at work. "" is what is new around the
	// projects of the linked folders, also in one that the router does not list, and the sign-in of Codex: an agent can read
	// any of these files. Any goroutine may call it. nil: nobody reads them here.
	KeepOut func(ctx context.Context, folder string)
	// Logger as in SyncDeps, for the agent state sync's log lines (codes and logical paths).
	Logger *slog.Logger
	// BackgroundOnly: no sessions of our own (config.md §3); the zero value is with them.
	BackgroundOnly bool
	// OnStatus as in SyncDeps, for the namespace of the agent.
	OnStatus func(ns string)
}

// NewAgentStateSync is A2's constructor.
type NewAgentStateSync func(deps AgentDeps) (AgentStateSync, error)

// NewAgentAdapter is A2's adapter constructor (one per agent kind).
type NewAgentAdapter func(role DeviceKind, executable, configDir string) (AgentAdapter, error)

// HookHandler answers `lunafold hook <Event>` calls that the daemon control socket receives
// (agents.md §4.1, §4.3). A2 implements it; A3 serves it. The pid of the calling claude process
// travels in ctx through the adapter package's own helper (claude.WithHookCaller), set by the
// composition root; malformed or late input fails open.
type HookHandler interface {
	Handle(ctx context.Context, event string, input json.RawMessage) (HookReply, error)
}

// LeaseRequester asks the router for a lease for a terminal session (A3 implements; A2's hook
// handler and the wrapper use it). reason is tui_started, tui_prompt, local_new or local_resume.
type LeaseRequester interface {
	RequestLease(ctx context.Context, sessionID string, kind RunnerKind, reason string) (Lease, error)
	// AskLease is RequestLease with the whole answer: with the lease comes what is stored of the conversation. anyway: the
	// person sent the message again after why = behind (modes.md §6).
	AskLease(ctx context.Context, sessionID string, kind RunnerKind, reason string, anyway bool) (LeaseRequestResult, error)
	ReleaseLease(ctx context.Context, sessionID string, epoch int64) error
}

// WakeTeller is a LeaseRequester that knows when this computer last woke from a sleep, zero: not since the start. Callers
// find it with a type assertion.
type WakeTeller interface {
	WokeAt() time.Time
}

// PermissionRelay relays a terminal permission prompt to viewers and waits for the first answer
// (A3 implements; A2's PermissionRequest hook uses it). Ask assigns the per_<ulid> requestId,
// emits permission.requested and returns when a viewer answers or ctx ends. While the lease is only
// suspended it waits on; once the lease really ended it fails with not_lease_holder, and the hook then gives no
// decision, or refuses when another device has the session (modes.md §5.5, D-685). toolCall.toolCallId must be set: the hook's tool_use_id, else
// lf_perm_<ULID>. Resolve reports an answer given in the terminal itself for the open Ask whose
// toolCall.toolCallId is toolCallID ("" = every open terminal request of the session): the
// runtime emits permission.resolved {by, outcome: {outcome: "cancelled"}} because the terminal's
// choice is unknown (stream.md §8.3); unknown_request when no such Ask is open.
type PermissionRelay interface {
	Ask(ctx context.Context, sessionID string, epoch int64, toolCall AcpToolCallUpdate, options []AcpPermissionOption) (AcpRequestPermissionOutcome, error)
	Resolve(sessionID, toolCallID, by string) error
}
