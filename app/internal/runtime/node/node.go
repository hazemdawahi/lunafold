// Package node assembles the runtime stack that the laptop daemon and the machine runner share
// (architecture.md §5.1): router socket, leases, events, storage, A1's Syncer, A2's adapter,
// tokenizer and AgentStateSync, the engine and, on laptops, A2's TUI hook handler.
package node

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/data/inuse"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/events"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hardware"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hoststop"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/jobhost"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/leases"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/owner"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// Components are the other builders' constructors. cmd/lunafold wires the real ones (wire.go);
// tests pass app/internal/contract/fakes.
type Components struct {
	Storage   func(StorageOptions) (contract.Storage, error)
	Syncer    contract.NewSyncer
	AgentSync contract.NewAgentStateSync
	// Adapter builds the adapter of the agent that is always here, and whose sessions the terminals of a laptop have.
	Adapter contract.NewAgentAdapter
	// AgentAdapter builds the same adapter with this device's agent paths; it wins over Adapter. The
	// machine needs it: its agents run with the agent user's HOME, not the runner's.
	AgentAdapter func(AdapterOptions) (contract.AgentAdapter, error)
	// Agents builds the adapters of the other agents that this device has at its start; nil: none. Later ones come and go
	// with Node.AddAgent and Node.RemoveAgent.
	Agents    func(AdapterOptions) ([]contract.AgentAdapter, error)
	Tokenizer func(profile contract.PathProfile, secrets ...string) (contract.Tokenizer, error)
	// Hooks builds the TUI hook handler (laptop only); nil leaves hooks unanswered (fail-open).
	Hooks func(HookDeps) (HookHandler, error)
	// RedactText replaces value-detector matches with [redacted:<detector>] (A2's
	// agentstate.RedactText, state.md §14.3); nil: only the device's own secrets are replaced.
	RedactText func(string) (string, bool)
	// ReplaceKeys also takes what stands beside a secret's name out of the title of a session (A2's
	// agentstate.ReplaceKeysText, state.md §13.3); nil: a title is like any other text.
	ReplaceKeys func(string) (string, int)
	// Handovers reads the conversations of other agents for a session that goes on with one (handoff.md §13), with this
	// device's paths of the moment; the node adds the folder and its owner. nil: such a session does not start here.
	Handovers func(profile func() contract.PathProfile) engine.Handovers
}

// AdapterOptions are the agent's paths: HOME, Claude config dir and temp root come from the
// path profile (on the machine the agent user's, agents.md §2.2); DataDir is the machine's data
// volume (tool setup, npm globals on the agents' PATH; "" on laptops).
type AdapterOptions struct {
	Role       contract.DeviceKind
	Executable string
	// ConfigDir is the CLAUDE_CONFIG_DIR the owner set on the laptop (else ""), the agent user's
	// Claude config dir on the machine.
	ConfigDir string
	Home      string
	TmpRoot   string
	DataDir   string
	// AgentHome is HOME of the machine's tool setup ("": the adapter's default, the image's agent user).
	AgentHome string
}

// StorageOptions configure the router storage client (A1's sync.NewStorage).
type StorageOptions struct {
	BaseURL    string
	UserAgent  string
	Token      func(ctx context.Context) (string, error)
	HTTPClient *http.Client
	Clock      contract.Clock
	Caps       func() contract.Caps
	// UploadConcurrency is the config.md §1 uploadConcurrency override (blob PUTs at a time);
	// 0: the default.
	UploadConcurrency int
}

// HookDeps are what A2's hook handler needs from the runtime (agents.md §4.1).
type HookDeps struct {
	Adapter      contract.AgentAdapter
	Leases       contract.LeaseRequester
	Oracle       contract.LeaseOracle
	Events       contract.EventSink
	Permissions  contract.PermissionRelay
	Router       contract.RouterClient
	Registration func(ctx context.Context, sessionID string) (*contract.SessionRegistration, error)
	Profile      func() contract.PathProfile
	DeviceName   func(deviceID string) string
	Wrapped      func(pid int64) bool
	Returning    func(sessionID string, epoch int64) bool
	// Waiting is the attachment of a terminal that waits for a session to come back from the cloud
	// machine (stop in_cloud, D-129); nil when none does.
	Waiting func(sessionID string) *contract.RegistrationAttached
	// Closed gives back the terminal lease of a session at epoch after an unwrapped claude exited (D-128).
	Closed       func(sessionID string, epoch int64)
	OnAuthFailed func(sessionID string)
	// OnReply is told when a terminal turn that ended by itself began.
	OnReply func(began time.Time)
	// Ahead knows whether another computer said more in a session than the copy here has; nil: nobody does.
	Ahead contract.StoredAhead
	Clock contract.Clock
}

// HookHandler answers one `lunafold hook <Event>` call; tuiPID is the claude process that ran the
// hook (0 when unknown).
type HookHandler interface {
	Handle(ctx context.Context, event string, input json.RawMessage, tuiPID int64) (contract.HookReply, error)
	// Turn is the reply that runs in a session's terminal (engine.Deps.TerminalTurn).
	Turn(sessionID string) (turnID string, known bool)
	// Ready is told when the connection to the router is back.
	Ready()
}

// Config configures a Node.
type Config struct {
	Role       contract.DeviceKind
	Version    string
	RouterURL  string
	Components Components
	// DeviceID is the configured device id (laptop config.json); the welcome's id wins.
	DeviceID string
	// Book has this machine's keys and the signed list of machines (trust.md §3): the file sync takes and sends nothing without it.
	// nil: nothing is signed, as before there was a list.
	Book contract.ChangeBook
	// Token returns the device token for every request and upgrade.
	Token func(ctx context.Context) (string, error)
	// OnUnauthorized runs on an upgrade 401 or close 4401; true retries at once.
	OnUnauthorized func(ctx context.Context) bool
	// Secrets are this device's own secret values the tokenizer replaces (device token, agent credential).
	Secrets []string
	// StateDir is ~/.lunafold/state or /data/state.
	StateDir string
	// AgentLogDir receives the agents' stderr logs.
	AgentLogDir string
	// Executable is the agent CLI ("" = the adapter's default); ConfigDir the CLAUDE_CONFIG_DIR the
	// owner set on the laptop ("" otherwise).
	Executable string
	ConfigDir  string
	// Profile is this device's path profile at start (hello.paths, tokenizer).
	Profile contract.PathProfile
	// PathMode is the machine's path mode; nil on laptops.
	PathMode *contract.PathMode
	// Setup is the machine's hello.setup (stream.md §5): running until the runner's start-up set-up has ended. nil on
	// laptops, whose hello leaves the field out.
	Setup func() contract.SetupState
	// SealKey is the public half of this device's seal key for hello (values.md §3.1, §10.1), "" while it has none. ValuesApart
	// says why a computer takes no values by itself (§10.4), "" when it does; nil on machines.
	SealKey      func() string
	ValuesApart  func(ctx context.Context) contract.ValuesApart
	Capabilities []contract.Capability
	// Held is contract.SyncDeps.Held: the folders in which commands run that keep their files. It is asked from the first round of
	// the file sync on, and not before Run. nil: there are none.
	Held func(ns string) []string
	// BackgroundOnly: no sessions of our own (config.md §3); the zero value is with them.
	BackgroundOnly bool
	// Sleeping are the features that this version does not have (launch.md); the zero value has all.
	Sleeping contract.Sleeping
	// Spaces returns the local spaces (laptop: config.json; machine: welcome spaces by path mode).
	Spaces func() []contract.LocalSpace
	// SyncSpaces are the spaces A1 materializes (machine: without the ones too large for its
	// disk); nil: Spaces.
	SyncSpaces func() []contract.LocalSpace
	// SpaceCheck refuses a grant whose space this device cannot hold (engine.Deps.SpaceCheck).
	SpaceCheck func(spaceID string) error
	// KeepHere keeps folders on one computer; nil: this device does not, and has no capability for it.
	KeepHere *KeepConfig
	// Data is the data layer of this device; nil: every file is an ordinary one.
	Data BigFiles
	// Overrides are config.json's overrides for A1 and A2 (zero on the machine).
	Overrides contract.Overrides
	// DataDir is the machine's LUNAFOLD_DATA ("" on laptops).
	DataDir string
	// AgentHome is HOME of the machine's tool setup (AdapterOptions.AgentHome).
	AgentHome string
	// Owner is the owner of what A1 and A2 create (SyncDeps.Owner): the agent user on a root
	// runner, nil otherwise.
	Owner *contract.FileOwner
	// Spawn completes an agent's spawn options (machine: HOME, temp dir, credential, executable).
	Spawn func(opts contract.SpawnOptions) (contract.SpawnOptions, error)
	// Prepare is step A4 on the machine (Claude Code version); nil on laptops.
	Prepare func(ctx context.Context) error
	// Values is engine.Deps.Values.
	Values engine.Values
	// Ready is engine.Deps.Ready: only a machine that makes projects ready has it (contract.ProjectReady).
	Ready func(ctx context.Context, r engine.ReadyRequest, say func(engine.ReadyStep)) error
	// RemoteModes is engine.Deps.RemoteModes. OwnerModes returns the modes of contract.OwnerYesModes that this device takes
	// once the owner's yes covers them (modes.md §6.1); nil: none. Both are read each time, so a laptop's own list counts
	// as soon as it is written. OwnerCredential is what a machine's environment gave it to sign in with, "" elsewhere
	// (owner.Open).
	RemoteModes     func() []string
	OwnerModes      func() []string
	OwnerCredential string
	// AcceptWelcome runs first on every welcome. Returning false closes that socket before any
	// pushed message is dispatched and reconnects at once (changed mirror paths, stream.md §5).
	AcceptWelcome func(w contract.DeviceWelcomeMsg) bool
	// OnSettings runs after welcome and settings.changed with the new settings.
	OnSettings func(s contract.Settings, c contract.Caps)
	// OwnerIdle is engine.Deps.OwnerIdle; nil on machines.
	OwnerIdle func(pids []int64) (time.Duration, bool)
	// OnValuesChanged runs on values.changed: this device asks the router again (values.md §4.3). It must return at once.
	OnValuesChanged func()
	// OnTrust runs at every welcome and on trust.changed: there may be a newer list of machines (trust.md §3.2). It must
	// return at once.
	OnTrust func()
	// KeepOut is contract.AgentDeps.KeepOut.
	KeepOut func(ctx context.Context, folder string)
	// MoreTrust is what a machine asks the owner besides the agent's own list of a session's folder, whose space is at root
	// (values.md §5.6); nil on laptops, which never ask. It must not wait for the router.
	MoreTrust func(ctx context.Context, root, cwd string) []contract.TrustItem
	// Hints is engine.Deps.Hints; nil on laptops, where the owner looks at his files.
	Hints engine.Hints
	// Power and Powers are engine.Deps.Power and Powers.
	Power  func() *contract.PowerReport
	Powers func() []contract.PowerAdopted
	// Restore is engine.Deps.Restore.
	Restore func() *contract.RestoreReport
	// GPU is engine.Deps.GPU.
	GPU func() *contract.GPUReport
	// Jobs are the kept commands of this device (jobs.md §12); nil: it keeps none.
	Jobs *jobhost.Host
	// Unsigned are the sentences of DaemonStatus.Unsigned; nil: none.
	Unsigned func() []string
	// Runs is contract.SyncDeps.Runs.
	Runs func(spaceID, path string) bool
	// EnvFiles is contract.SyncDeps.EnvFiles.
	EnvFiles func(spaceID string, files []string)
	// Ports are the machine's listening ports for device.status; nil on laptops.
	Ports func() []contract.ListeningPort
	// Warnings (device.status) and AgentWarnings (agent auth status) of this device; nil: none.
	Warnings      func() []contract.Warning
	AgentWarnings func() []contract.WarningCode
	Clock         contract.Clock
	Logger        *slog.Logger
	HTTPClient    *http.Client
	Timing        engine.Timing
	// TuneWS adjusts router-socket timings (tests).
	TuneWS func(*wsclient.Config)
}

// Node is one assembled runtime stack.
type Node struct {
	cfg Config
	log *slog.Logger

	WS        *wsclient.Client
	API       *routerapi.Client
	Leases    *leases.Manager
	Events    *events.Sink
	Storage   contract.Storage
	uploads   interface{ LineDied() } // Storage, when it can be told of a dead line
	Meter     *hoststop.Meter         // on a machine: Storage, which says what gets through; nil with a storage that cannot
	Adapter   contract.AgentAdapter
	Tokenizer *Tokenizer
	Syncer    contract.Syncer
	Agent     contract.AgentStateSync
	Engine    *engine.Engine
	Hooks     HookHandler
	Redactor  *events.Redactor

	instance string
	started  time.Time
	welcomed chan struct{}
	// wholeFolder: the last welcome said the person's yes to the whole folder on this server (whole-folder.md §2).
	wholeFolder atomic.Bool
	welcOnce    sync.Once
	owner       *owner.Record
	keeps       *Keeper // nil without Config.KeepHere

	mu       sync.Mutex
	profile  contract.PathProfile
	pathMode *contract.PathMode
	settings contract.Settings
	caps     contract.Caps
	hasSet   bool
	deviceID string
	names    map[string]contract.Device
	namesAt  time.Time
	asked    chan struct{} // closed once the last question for the names ended (askDevices)
	askedAt  time.Time
	syncing  bool
	// deployment is the deploymentId of the last welcome.
	deployment string
	// helloAt is this computer's wall clock right before the last hello left, clock the router's time less that (Offset).
	helloAt  time.Time
	clock    *time.Duration
	hardware atomic.Pointer[contract.Hardware] // nil until readHardware has it
	// agentStop ends the AgentStateSync loop StartSync started.
	agentStop context.CancelFunc
	// syncMu orders StartSync, RestartSync and stopSync; syncRoots are the space roots A1 last started with.
	syncMu    sync.Mutex
	syncRoots map[string]string
	// more are the agents beside Adapter; syncCtx is that of the agents' state syncs, nil while they do not run. Both are
	// guarded by syncMu.
	more    []*moreAgent
	syncCtx context.Context

	keeper atomic.Pointer[AgentKeeper]
}

// New builds the stack in dependency order; nothing runs until Run.
func New(cfg Config) (*Node, error) {
	if cfg.Clock == nil {
		cfg.Clock = contract.SystemClock
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Spaces == nil {
		cfg.Spaces = func() []contract.LocalSpace { return nil }
	}
	if err := checkComponents(cfg); err != nil {
		return nil, err
	}
	if cfg.BackgroundOnly && cfg.Book == nil {
		return nil, errors.New("node: the list of machines is missing, and without it every file of the hub would count")
	}
	if !cfg.BackgroundOnly && cfg.Book != nil && cfg.Book.Me() == "" {
		cfg.Book = nil // sessions of our own are asleep, and the workspaces of their tests have no list
	}
	if !cfg.Sleeping.Awake(contract.FeatureAgentState) {
		cfg.Components.AgentSync, cfg.Components.Hooks = agentstate.Asleep, nil
	}
	if !cfg.Sleeping.Awake(contract.FeaturePower) {
		cfg.Power, cfg.Powers = nil, nil
	}
	if !cfg.Sleeping.Awake(contract.FeaturePorts) {
		cfg.Ports = nil
	}
	if !cfg.Sleeping.Awake(contract.FeaturePush) { // nothing asks when somebody used this computer last
		cfg.OwnerIdle = nil
	}
	n := &Node{cfg: cfg, log: cfg.Logger, instance: contract.NewULID(cfg.Clock.Now()), started: cfg.Clock.Now(),
		welcomed: make(chan struct{}), profile: cfg.Profile, pathMode: cfg.PathMode, deviceID: cfg.DeviceID, settings: defaultSettings(),
		caps: contract.CapsFor(contract.PlanFree), owner: owner.Open(cfg.StateDir, cfg.RouterURL, cfg.OwnerCredential, cfg.Logger.With("component", "owner"))}
	ua := contract.UserAgent(cfg.Version, contract.HostOS(), hostArch(), cfg.Role)

	wsCfg := wsclient.Config{URL: cfg.RouterURL, Token: cfg.Token, UserAgent: ua, Hello: n.hello, OnHello: func() { n.Leases.HelloSent() }, OnWelcome: n.onWelcome,
		OnUnauthorized: cfg.OnUnauthorized, OnConnError: n.onConnError, OnReplaced: n.onReplaced, OnSilent: n.lineDied, Outgoing: n.redactTitle, Sleeping: cfg.Sleeping, Clock: cfg.Clock, HTTPClient: cfg.HTTPClient,
		Logger: cfg.Logger.With("component", "router")}
	if cfg.TuneWS != nil {
		cfg.TuneWS(&wsCfg)
	}
	n.WS = wsclient.New(wsCfg)
	n.API = &routerapi.Client{BaseURL: cfg.RouterURL, UserAgent: ua, HTTP: cfg.HTTPClient, Token: cfg.Token}
	if cfg.OnUnauthorized != nil && cfg.Book != nil {
		f := &refusedToken{token: cfg.Token, reconnect: n.WS.Reconnect, clock: cfg.Clock}
		n.API.HTTP = f.client(*n.API.HTTPClient())
		cfg.HTTPClient = f.client(*cmp.Or(cfg.HTTPClient, &http.Client{})) // no time limit of its own: a big file takes long
	}
	var keptHere func() *int
	if cfg.KeepHere != nil {
		n.keeps = newKeeper(n, *cfg.KeepHere)
		if cfg.Role == contract.DeviceLaptop {
			keptHere = n.keeps.Count
		}
	}
	n.Leases = leases.New(leases.Config{Router: n.WS, Clock: cfg.Clock, StateDir: cfg.StateDir, Logger: cfg.Logger.With("component", "leases")})

	var err error
	var uploads int
	if v := cfg.Overrides.UploadConcurrency; v != nil && *v > 0 {
		uploads = int(*v)
	}
	if n.Storage, err = cfg.Components.Storage(StorageOptions{BaseURL: cfg.RouterURL, UserAgent: ua, Token: cfg.Token,
		HTTPClient: cfg.HTTPClient, Clock: cfg.Clock, Caps: n.Caps, UploadConcurrency: uploads}); err != nil {
		return nil, wrap("storage", err)
	}
	n.uploads, _ = n.Storage.(interface{ LineDied() })
	if s, ok := n.Storage.(hoststop.Storage); ok && cfg.Role == contract.DeviceMachine {
		n.Meter = hoststop.NewMeter(s)
		n.Storage = n.Meter
	}
	paths := AdapterOptions{Role: cfg.Role, Executable: cfg.Executable, ConfigDir: cfg.ConfigDir, Home: cfg.Profile.Home,
		TmpRoot: cfg.Profile.TmpRoot, DataDir: cfg.DataDir, AgentHome: cfg.AgentHome}
	if mk := cfg.Components.AgentAdapter; mk != nil {
		n.Adapter, err = mk(paths)
	} else {
		n.Adapter, err = cfg.Components.Adapter(cfg.Role, cfg.Executable, cfg.ConfigDir)
	}
	if err != nil {
		return nil, wrap("agent adapter", err)
	}
	if n.Tokenizer, err = newTokenizer(cfg.Components.Tokenizer, cfg.Profile, cfg.Secrets); err != nil {
		return nil, wrap("tokenizer", err)
	}
	n.Redactor = events.NewRedactor(cfg.Profile.Home, cfg.Spaces())
	n.Redactor.Text, n.Redactor.Open = n.redactText, n.Tokenizer.OpenSecret
	n.Events = events.New(events.Config{Router: n.WS, Leases: n.Leases, Storage: n.Storage, Keys: n.API, Clock: cfg.Clock,
		Redact: n.Redactor, Logger: cfg.Logger.With("component", "events"), StateDir: cfg.StateDir, BackgroundOnly: cfg.BackgroundOnly})
	rules, _ := n.Adapter.(contract.RuleFiles)
	syncData, bigFiles := n.data()
	if n.Syncer, err = cfg.Components.Syncer(contract.SyncDeps{Storage: n.Storage, Router: n.WS, Clock: cfg.Clock, Leases: n.Leases,
		Role: cfg.Role, StateDir: cfg.StateDir, Settings: n.Settings, Spaces: n.laptopSpaces, Overrides: cfg.Overrides, Owner: cfg.Owner,
		Runs: cfg.Runs, EnvFiles: cfg.EnvFiles, HoldsKey: agentstate.HoldsKey, Rules: rules, Book: cfg.Book, Data: syncData, InUse: filesInUse(cfg.Owner), Held: cfg.Held, Logger: componentLog(cfg.Logger, "sync"), OnStatus: n.syncChanged,
		OnlyUsed: contract.ServerProjectLists && cfg.BackgroundOnly && cfg.Role == contract.DeviceMachine}); err != nil {
		return nil, wrap("syncer", err)
	}
	if n.Agent, err = cfg.Components.AgentSync(n.agentDeps(n.Adapter, cfg.StateDir)); err != nil {
		return nil, wrap("agent state sync", err)
	}
	var report func(contract.ReportText) *contract.Signed
	if cfg.Jobs != nil {
		report = cfg.Jobs.Report
	}
	setOnline := func(on bool) {
		if !on {
			cfg.Jobs.Said()
		}
		n.WS.SetOnline(on)
	}
	n.Engine = engine.New(engine.Deps{Role: cfg.Role, BackgroundOnly: cfg.BackgroundOnly, Version: cfg.Version, DeviceID: n.DeviceID, Router: n.WS, Leases: n.Leases,
		Events: n.Events, Syncer: n.Syncer, Agent: n.Agent, Adapter: withMoreTrust(n.Adapter, cfg.MoreTrust), Clock: cfg.Clock, Logger: cfg.Logger.With("component", "engine"),
		StateDir: cfg.StateDir, Spaces: cfg.Spaces, SpawnOptions: n.spawnOptions, Prepare: cfg.Prepare, Values: cfg.Values, Ready: cfg.Ready, SpaceCheck: cfg.SpaceCheck,
		RemoteModes: cfg.RemoteModes, Covers: n.covers, YesUnknown: n.yesUnknown,
		Settings: n.Settings, SetOnline: setOnline, Storage: n.Storage, HolderOf: n.holderOf, TerminalTurn: n.terminalTurn, Offset: n.Offset,
		Sessions: n.API.ListSessions, Session: n.API.Session, OwnerIdle: cfg.OwnerIdle, Warnings: n.warnings, AgentWarnings: cfg.AgentWarnings, AgentStates: n.agentStates, Timing: cfg.Timing,
		RedactText: n.redactText, Handovers: n.handovers(), BigFiles: bigFiles, MovingBig: n.movingBig, Hints: cfg.Hints, Power: cfg.Power, Powers: cfg.Powers, Restore: cfg.Restore, GPU: cfg.GPU, Report: report, KeptHere: keptHere, Ports: cfg.Ports, Hardware: n.hardware.Load, DiskFree: func() *int64 { return hardware.FreeDisk(n.diskFolder()) }})
	n.handleData()
	n.handleKept()
	if h := cfg.Jobs; h != nil {
		n.WS.Handle(contract.TypeJobRead, h.Take)
		n.WS.Handle(contract.TypeJobStop, h.Take)
	}
	n.WS.Handle(contract.TypeSettingsChanged, n.onSettingsChanged)
	n.WS.Handle(contract.TypeStateCompare, n.onCompare)
	if cfg.BackgroundOnly {
		n.WS.Handle(contract.TypeAgentSignIn, engine.RefuseOrder)
		n.WS.Handle(contract.TypeAgentSignInCancel, engine.RefuseOrder)
	} else {
		n.WS.Handle(contract.TypeAgentSignIn, n.onAgentSignIn)
		n.WS.Handle(contract.TypeAgentSignInCancel, n.onAgentSignInCancel)
	}
	if changed := cfg.OnValuesChanged; changed != nil {
		n.WS.Handle(contract.TypeValuesChanged, func(context.Context, contract.Message) (any, error) {
			changed()
			if n.cfg.Data != nil { // the owner removed a device, or something else changed: the key for a server that is gone goes (data-moves.md §10)
				go n.refreshDevices(context.Background())
			}
			return nil, nil
		})
	}
	if ask := cfg.OnTrust; ask != nil {
		n.WS.Handle(contract.TypeTrustChanged, func(context.Context, contract.Message) (any, error) {
			ask()
			return nil, nil
		})
		n.WS.Handle(contract.TypeJoinsChanged, func(context.Context, contract.Message) (any, error) {
			ask() // a computer that wants to join waits for this one's answer (trust.md §15.3)
			return nil, nil
		})
	}
	n.WS.OnState(func(s contract.ConnState) {
		if s == contract.ConnReady {
			if ask := cfg.OnTrust; ask != nil {
				ask()
			}
			n.Leases.RenewNow() // the welcome gave the leases only what they had left
			n.Engine.OnReady()
			if n.Hooks != nil {
				n.Hooks.Ready()
			}
		} else {
			n.Engine.OnDisconnect()
		}
	})
	if cfg.Components.Hooks != nil {
		ahead, _ := n.Agent.(contract.StoredAhead)
		if n.Hooks, err = cfg.Components.Hooks(HookDeps{Adapter: n.Adapter, Leases: n.Engine, Oracle: n.Leases, Events: n.Events,
			Permissions: n.Engine, Router: n.WS, Registration: n.registration, Profile: n.Profile, DeviceName: n.DeviceName,
			Wrapped: n.Engine.Wrappers().IsChild, Returning: n.Engine.Wrappers().Returning, Waiting: n.Engine.Wrappers().Waiting,
			Closed: n.Engine.TerminalExited, OnAuthFailed: n.onTUIAuthFailed, OnReply: n.Engine.AuthWorked, Ahead: ahead, Clock: cfg.Clock}); err != nil {
			return nil, wrap("hook handler", err)
		}
	}
	if mk := cfg.Components.Agents; mk != nil {
		more, err := mk(paths)
		if err != nil {
			return nil, wrap("agent adapters", err)
		}
		for _, ad := range more {
			if err := n.AddAgent(ad); err != nil {
				return nil, wrap("agent "+ad.Kind(), err)
			}
		}
	}
	return n, nil
}

func (n *Node) terminalTurn(sid string) (string, bool) {
	if n.Hooks == nil {
		return "", false
	}
	return n.Hooks.Turn(sid)
}

// OnForwards passes the router's lists of forwards to set, and calls drop whenever the connection to the router ends: the
// tunnels end with it (stream.md §12).
func (n *Node) OnForwards(set func(contract.ForwardsChangedMsg), drop func()) {
	n.WS.Handle(contract.TypeForwardsChanged, func(_ context.Context, msg contract.Message) (any, error) {
		if m, ok := msg.(*contract.ForwardsChangedMsg); ok {
			set(*m)
		}
		return nil, nil
	})
	n.WS.OnState(func(s contract.ConnState) {
		if s != contract.ConnReady {
			drop()
		}
	})
}

func checkComponents(cfg Config) error {
	c := cfg.Components
	if c.Storage == nil || c.Syncer == nil || c.AgentSync == nil || (c.Adapter == nil && c.AgentAdapter == nil) || c.Tokenizer == nil {
		return contract.NewError(contract.CodeInvalidState, "runtime: components are not wired")
	}
	if cfg.RouterURL == "" || cfg.Token == nil {
		return contract.NewError(contract.CodeInvalidRequest, "runtime: router URL and token are required")
	}
	return nil
}

// filesInUse tells the Syncer which programs have a file open: those of this user, or on a machine whose runner is root the
// agents' (inuse.Look).
func filesInUse(owner *contract.FileOwner) contract.DataUse {
	if owner == nil {
		return inuse.Look(-1, -1)
	}
	return inuse.Look(owner.UID, owner.GID)
}

// componentLog is the node's log for A1 or A2 (D-324). They log file paths, which this device's
// log takes only below info (machine.md §1.8, SEC-24: a machine's log leaves the machine, a
// laptop's goes into bug reports): logsafe drops them from the lines at info and above.
func componentLog(log *slog.Logger, component string) *slog.Logger {
	return slog.New(logsafe.Handler(log.Handler())).With("component", component)
}

func wrap(what string, err error) error {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return contract.Errorf(ce.Code, "%s: %s", what, ce.Message)
	}
	return contract.Errorf(contract.CodeInternal, "%s: %v", what, err)
}

func defaultSettings() contract.Settings {
	return contract.Settings{Mode: contract.ModeLaptop, PathMode: contract.PathModeMirror,
		AwaitingInputMaxS: contract.AwaitingInputMaxS, TurnMaxDurationS: contract.TurnMaxDurationS}
}

func hostArch() contract.Arch {
	if runtime.GOARCH == "arm64" {
		return contract.ArchARM64
	}
	return contract.ArchAMD64
}

// onConnError receives router error frames that answer no request (late grant acks); it runs
// off the socket's read loop, which must not wait for the engine.
func (n *Node) onConnError(e *contract.Error) {
	if n.Engine != nil {
		go n.Engine.OnConnError(e)
	}
}

// syncChanged is OnStatus of the file sync and of the agents' state syncs. They start after New, so the engine is there.
func (n *Node) syncChanged(ns string) {
	n.followPause(ns)
	if n.Engine != nil {
		n.Engine.SyncChanged(ns)
	}
}

// lineDied: the device's socket heard nothing for offlineAfterMs, so what goes up on older connections gets no extra time any more
// (files-api.md §1, D-1491).
func (n *Node) lineDied() {
	if n.uploads != nil {
		n.uploads.LineDied()
	}
}

// onReplaced: another process connected as this device (4409); its hello ended this process's
// leases (modes.md §2 Instances, CR-4).
func (n *Node) onReplaced() {
	if n.Engine != nil {
		n.Engine.OnReplaced()
	}
}

// redactText is the SEC-2 text redaction of events (stream.md §8.7): value detectors, then this
// device's own secrets become their @@LF_SECRET tokens.
func (n *Node) redactText(s string) string {
	if f := n.cfg.Components.RedactText; f != nil {
		s, _ = f(s)
	}
	return n.Tokenizer.RedactOwnSecrets(s)
}

// CheckValuesYes checks the owner's signature on a yes to a project's values with the passkeys that this device keeps since
// its first contact (values.md §5.5). Without one of them no yes passes.
func (n *Node) CheckValuesYes(y contract.ValuesYes) error {
	s, err := contract.ParseValuesYesStatement(y.Statement)
	if err != nil {
		return err
	}
	return n.owner.Check(y.Statement, s.PasskeyID, y.ClientDataJSON, y.AuthenticatorData, y.Signature)
}

// CheckSigned does so for a statement of any kind, whose form the caller checked (owner.Record.Check).
func (n *Node) CheckSigned(statement, passkeyID, clientDataJSON, authenticatorData, signature string) error {
	return n.owner.Check(statement, passkeyID, clientDataJSON, authenticatorData, signature)
}

// laptopSpaces feeds SyncDeps.Spaces: the laptop's spaces; nil on the machine (contract).
func (n *Node) laptopSpaces() []contract.LocalSpace {
	if n.cfg.Role != contract.DeviceLaptop {
		return nil
	}
	return n.cfg.Spaces()
}

// spawnOptions are the engine's agent spawn options (agents.md §2.2). The program, the config folder and the credential of
// the config are those of Adapter: no other agent gets them.
func (n *Node) spawnOptions(agent, sessionID, cwd string, trusted bool) (opts contract.SpawnOptions, err error) {
	opts = contract.SpawnOptions{Cwd: cwd, Untrusted: !trusted, LogDir: n.cfg.AgentLogDir, Executable: n.cfg.Executable, ConfigDir: n.cfg.ConfigDir,
		LogName: "agent-" + filepath.Base(sessionID) + ".log"}
	if n.cfg.Spawn != nil {
		opts, err = n.cfg.Spawn(opts)
	}
	if agent != n.Adapter.Kind() {
		opts.Executable, opts.ConfigDir, opts.Credential = "", "", nil
	}
	return opts, err
}
