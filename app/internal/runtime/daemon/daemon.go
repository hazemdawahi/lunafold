// Package daemon is `lunafold daemon` on the laptop: config.json and the Keychain device token,
// the runtime stack (node), power events, the control socket and the graceful stop
// (config.md §1–§3, handoff.md §3, modes.md §2).
package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agents/manager"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/jobhost"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/portproc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/power"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/starts"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// Options configure the laptop daemon.
type Options struct {
	Paths config.Paths
	// Home is the user's home directory (path profile).
	Home    string
	UID     int
	Version string
	// Executable is this program, which holds the forwarded ports in a process of its own; "" keeps them inside (tests).
	Executable string
	// BackgroundOnly: no sessions of our own (config.md §3); the zero value is with them.
	BackgroundOnly bool
	// BigFiles wakes the separate way for very large files (config.md §3). The zero value is without it, as people get it.
	BigFiles bool
	// Sleeping are the features that this version does not have (launch.md); the zero value has all.
	Sleeping contract.Sleeping
	// Icon starts Lunafold's icon and keeps it as long as this daemon runs (icon.go): on a Mac whose person sits at its screen.
	Icon bool
	// Components are A1/A2's constructors (cmd/lunafold wire.go).
	Components node.Components
	// Secrets is the login Keychain (tests: fakes.Secrets).
	Secrets contract.SecretStore
	Clock   contract.Clock
	// Logger defaults to JSON lines in Paths.LogFile at config.json's logLevel.
	Logger     *slog.Logger
	HTTPClient *http.Client
	// StartPower starts the OS power source (power.Start) with sleepFlushBudgetMs; nil starts none.
	StartPower func(h *power.Hub, budget time.Duration, log *slog.Logger) (power.Source, error)
	// Apart finds out whether others can read what the owner's other computers send here (values.Apart); nil: nobody.
	Apart func(ctx context.Context) contract.ValuesApart
	// TestHooks enables the control routes that simulate sleep, wake and network loss
	// (LUNAFOLD_TEST_HOOKS=1, test-only).
	TestHooks bool
	// Doctor are the probes of `lunafold doctor`.
	Doctor DoctorProbes
	// Review adapts A1's Syncer to the review routes; nil: `lunafold review` is not available.
	Review func(contract.Syncer) control.ReviewBackend
	// Env is the process environment (CLAUDE_CODE_TMPDIR); nil uses os.Environ.
	Env    []string
	Ready  *ReadyOptions // nil: contract.ComputerReady decides
	Timing engine.Timing
	TuneWS func(*wsclient.Config)
	// SpaceFS tells why a linked folder is not synced, "" when it is (D-190); nil: this system's
	// mount table (Linux), none on macOS.
	SpaceFS func(path string) string

	commands func(*Daemon) (starts.Host, startOptions) // tests: what newCommands gets
	rights   func() (full bool, err error)             // tests: fullRights
}

// Daemon is one running laptop daemon.
type Daemon struct {
	opts Options
	cfg  contract.LaptopConfig
	warn []string
	log  *slog.Logger
	Node *node.Node
	Hub  *power.Hub

	servers *servers  // the owner's servers that this computer can stop and start
	back    *comeback // what is back, on a computer that joined
	tools   *tools
	list    *computerList // what the owner's next computer gets ready with
	ready   *ready        // the projects and Homebrew's tools, on a computer that joined
	jobs    *jobhost.Host // the kept commands (jobs.go); nil on a PC that takes no commands (takes.go)

	data     node.BigFiles         // nil: every file is an ordinary one
	commands *commands             // of the owner's other computers (start.go); nil: none
	takesWhy *contract.DoctorCheck // why this PC takes no commands (takes.go); nil: it does

	ports *portproc.Ports // the forwarded ports
	logs  io.Writer       // the file of log, nil: a test's

	netSwitch  *testNet // test hooks only
	powerFault string   // why Windows gives no notices of sleep (D-429)

	iconBack chan struct{} // brings back the icon that somebody quit (icon.go)

	watch    *broadcaster
	values   *values.Watch
	book     *signing.Disk    // the list of machines, and this computer's key (trust.go)
	joins    joins            // computers that want to join (joins.go)
	waiting  waitingYes       // what else waits for the person (waits.go)
	trust    *signing.Keeper  // keeps both at work
	unsigned signed.Refusals  // commands that none of the owner's computers signed (jobs.md §15.8)
	agents   *manager.Manager // nil without sessions of our own
	found    *foundAgent      // an agent that nobody adds; nil: with sessions of our own
	stopReq  chan string
	stopped  sync.Once

	tmu   sync.Mutex
	token string

	rmu     sync.Mutex // reloadSpaces
	cmu     sync.Mutex
	cfgMod  time.Time
	cfgSize int64
	refused map[string]string // spaceId → why its folder is not synced (D-190)
	kept    *keephere.Store   // the folders that are kept on one computer; every space and the profile have it

	keep sync.Once // onSettings

	hmu  sync.Mutex
	here []contract.HereText // the questions for this computer alone that nobody answered yet (here.go)
}

// ErrNotSetUp means config.json is missing.
var ErrNotSetUp = errors.New("Lunafold is not set up on this computer (no ~/.lunafold/config.json). To set it up: " + contract.SetupCommand(""))

// Run starts the daemon and blocks until ctx ends (SIGTERM: presence.sleeping shutdown) or
// POST /v1/shutdown (reason user); both flush and release every lease first.
func Run(ctx context.Context, opts Options) error {
	if _, err := os.Stat(opts.Paths.ConfigFile); errors.Is(err, os.ErrNotExist) {
		return ErrNotSetUp
	}
	if err := opts.Paths.EnsureDirs(); err != nil {
		return err
	}
	release, err := lockDaemon(opts.Paths.Lock)
	if err != nil {
		return err
	}
	defer release()
	cfg, warns, err := config.Load(opts.Paths.ConfigFile)
	if err != nil {
		return err
	}
	var logs io.Writer
	if opts.Logger == nil {
		lf, err := OpenLog(opts.Paths.LogFile)
		if err != nil {
			return err
		}
		defer lf.Close()
		logs, opts.Logger = lf, slog.New(slog.NewJSONHandler(lf, &slog.HandlerOptions{Level: Level(cfg.LogLevel)}))
	}
	opts.Logger = slog.New(logsafe.Whole(opts.Logger.Handler())) // no path above debug (machine.md §1.8)
	d := &Daemon{opts: opts, cfg: cfg, warn: warns, log: opts.Logger, logs: logs, stopReq: make(chan string, 1)}
	for _, w := range warns {
		d.log.Warn("config warning", "warning", w)
	}
	d.checkSpaces(cfg.Spaces)
	token, err := opts.Secrets.Get(ctx, contract.KeychainDeviceToken)
	if err != nil {
		if !errors.Is(err, contract.ErrSecretNotFound) {
			return err
		}
		if signing.Open(opts.Paths.StateDir).Me() == "" { // else its key gets it one (trust.md §10.2)
			return fmt.Errorf("the key of this computer is not in %s any more: run %s", secrets.Where(opts.Secrets), contract.SetupCommand(""))
		}
	}
	d.token = token
	ln, err := control.Listen(opts.Paths.Socket)
	if err != nil {
		return err
	}
	defer ln.Close()
	if err := d.build(); err != nil {
		return err
	}
	defer d.keepIcon(ctx)()
	return d.serve(ctx, ln)
}

// build assembles the runtime stack.
func (d *Daemon) build() error {
	if err := d.openKept(); err != nil {
		return err
	}
	o, c := d.opts, d.cfg
	clock := o.Clock
	if clock == nil {
		clock = contract.SystemClock
	}
	exe, err := claude.Program(c, d.env())
	if err != nil { // the daemon syncs without it, and doctor says that it is missing
		d.log.Warn("an agent's program was not found", "error", err.Error())
	}
	cfgDir, _ := c.Agents.Claude.ConfigDir.Get()
	httpClient := o.HTTPClient
	if o.TestHooks {
		d.netSwitch, httpClient = newTestNet(o.HTTPClient)
	}
	// The power source starts before the stack: it decides sleep_events and the sleep budget
	// (D-184, D-186). An event before the engine subscribed delays nothing. Under test hooks only
	// POST /v1/test/power moves the test laptop, never the real computer's sleep or its keyboard, and
	// the laptop claims sleep_events as a Mac does.
	d.Hub = power.NewHub(clock)
	timing, announces := o.Timing, o.TestHooks
	var ownerIdle func(pids []int64) (time.Duration, bool)
	if o.StartPower != nil && !o.TestHooks {
		ownerIdle = power.OwnerIdle
		src, err := o.StartPower(d.Hub, d.sleepBudget(), d.log.With("component", "power"))
		if err != nil {
			d.log.Warn("power events unavailable", "error", err.Error())
		}
		d.log.Info("power source", "source", src.Name, "sleepEvents", src.Announces, "budgetMs", src.Budget.Milliseconds())
		announces, d.powerFault = src.Announces, src.Fault
		if src.Announces && src.Budget > 0 && timing.SleepBudget <= 0 {
			timing.SleepBudget = src.Budget // a stop keeps sleepFlushBudgetMs (serve)
		}
	}
	if contract.HostOS() == contract.OSWindows {
		timing = windowsTiming(timing)
	}
	caps := []contract.Capability{contract.CapabilityACP, contract.CapabilityTUIHooks, contract.CapabilityWrapper}
	if announces {
		caps = append(caps, contract.CapabilitySleepEvents)
	}
	caps = append(caps, contract.CapabilityAgentMode, contract.CapabilityOwnerYes, contract.CapabilityAgents, contract.CapabilityValues)
	if contract.HostOS() != contract.OSWindows { // D-762, D-529
		caps = append(caps, contract.CapabilityPower, contract.CapabilityForwards)
	}
	if o.BackgroundOnly { // stream.md §5.1
		caps = slices.DeleteFunc(caps, func(c contract.Capability) bool {
			return c == contract.CapabilityACP || c == contract.CapabilityAgentMode || c == contract.CapabilityOwnerYes || c == contract.CapabilityAgents
		})
	}
	d.makeTrust(httpClient, clock)
	d.jobs = d.newJobs(clock)
	d.commands = d.newCommands(d.jobs.ForStarts(), d.forStarts(), clock)
	take, why := d.takes()
	caps, d.takesWhy = append(append(caps, contract.CapabilityKeepHere), take...), why
	d.makeValues(clock)
	d.back, d.tools = openBack(d, clock), newTools(d, clock)
	d.list, d.ready = newComputerList(d, clock), newReady(d, clock)
	d.data = d.bigFiles(caps, clock)
	n, err := node.New(node.Config{Role: contract.DeviceLaptop, Version: o.Version, RouterURL: c.RouterURL, Components: o.Components,
		DeviceID: c.DeviceID, Token: d.currentToken, OnUnauthorized: d.reloadToken, Secrets: []string{d.token},
		StateDir: o.Paths.StateDir, AgentLogDir: filepath.Join(o.Paths.LogDir, "agents"), Executable: exe, ConfigDir: cfgDir,
		Profile: d.profile(), Capabilities: caps, BackgroundOnly: o.BackgroundOnly, Sleeping: o.Sleeping,
		Spaces:      d.spaces,
		Data:        d.data,
		RemoteModes: func() []string { return config.RemoteModes(d.modes()) },
		OwnerModes:  func() []string { return config.OwnerModes(d.modes()) },
		Overrides:   overrides(c), OnSettings: d.onSettings, Clock: clock, Logger: d.log, Warnings: d.warnings,
		SealKey: d.sealKey, ValuesApart: d.values.Apart,
		OnValuesChanged: d.values.Changed, OnTrust: d.askTrust, Values: engine.Values{Send: d.values.Flush}, KeepOut: d.keepOut,
		Powers:   func() []contract.PowerAdopted { return d.servers.powers() },
		Unsigned: func() []string { return d.trustLines(clock.Now()) },
		Restore:  d.back.forRouter, Spawn: d.ready.spawn,
		Jobs:       d.jobs,
		Held:       d.commands.held, // join comes later, and before Run
		Runs:       d.commandRuns,
		EnvFile:    d.values.Search,
		KeepHere:   d.keepHere(),
		Book:       d.book, // no file syncs that nobody of the list signed (state.md §18)
		HTTPClient: httpClient, OwnerIdle: ownerIdle, Timing: timing, TuneWS: o.TuneWS})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(o.Paths.LogDir, "agents"), 0o700); err != nil {
		return fmt.Errorf("daemon: %w", err)
	}
	d.Node = n
	if s := d.commands.join(); s != nil && d.jobs != nil {
		d.jobs.Starts = s
	}
	d.joinValues()
	if !o.BackgroundOnly {
		d.keepAgents(clock)
	}
	start := portproc.Command(o.Executable, d.logs)
	if o.Executable == "" {
		start = portproc.Inside(portproc.ServeOptions{HTTPClient: httpClient, Clock: clock, Logger: d.log})
	}
	d.ports = portproc.New(portproc.Config{Start: start, RouterURL: c.RouterURL, UserAgent: n.API.UserAgent, LogLevel: Level(c.LogLevel),
		Token: d.currentToken, API: n.API, Clock: clock, Logger: d.log.With("component", "ports"),
		Listening: func(ctx context.Context, m *contract.ForwardListeningMsg) error {
			_, err := n.WS.Call(ctx, m)
			return err
		}})
	n.OnForwards(d.ports.Set, d.ports.Drop)
	n.Engine.AttachPower(d.jobs.Behind(d.Hub, d.sleepBudget())) // the jobs first: it ends the connection
	d.servers = newServers(d)
	d.watch = newBroadcaster()
	n.Engine.OnStatusChange(d.watch.notify)
	n.WS.OnState(func(s contract.ConnState) {
		if s == contract.ConnReady {
			_ = d.book.SetCopy(false) // the hub took it, so it is the only one now
		}
		d.watch.notify()
	})
	d.makeFound(clock)
	return nil
}

// onSettings tells the values that the settings changed, and asks the agent to keep its old conversations here once the
// owner keeps older work on his computers (agents.md §4.7). That once a start: a settings file that cannot be written now
// is tried again with the next one.
func (d *Daemon) onSettings(s contract.Settings, _ contract.Caps) {
	d.values.Changed()
	if s.OlderWork != contract.OlderWorkMachines || !d.opts.Sleeping.Awake(contract.FeatureAgentState) {
		return
	}
	d.keep.Do(func() {
		k, ok := d.Node.Adapter.(contract.SessionKeeper)
		if !ok {
			return
		}
		go func() { // the socket does not wait for the disk
			if err := k.KeepSessions(context.Background()); err != nil {
				d.log.Warn("the agent still deletes old conversations here by itself", "error", err.Error())
			}
		}()
	})
}

// overrides are config.json's overrides for A1 and A2 (config.md §1); none: the defaults.
func overrides(c contract.LaptopConfig) contract.Overrides {
	if c.Overrides == nil {
		return contract.Overrides{}
	}
	return *c.Overrides
}

// windowsTiming is t with the short budgets of Windows (D-867): a sign-out has its own, and a release keeps no more than
// half of a budget for its own message. Without a power source, as under test hooks, a sleep has what the shorter notice
// of Windows leaves.
func windowsTiming(t engine.Timing) engine.Timing {
	t.HalfMargin = true
	if t.SleepBudget <= 0 {
		t.SleepBudget = power.SleepBudget(contract.SleepFlushBudgetMs*time.Millisecond, contract.WindowsSuspendNoticeMs*time.Millisecond)
	}
	if t.ShutdownBudget <= 0 {
		t.ShutdownBudget = contract.WindowsShutdownBudgetMs * time.Millisecond
	}
	return t
}

func (d *Daemon) sleepBudget() time.Duration {
	if d.opts.Timing.SleepBudget > 0 {
		return d.opts.Timing.SleepBudget
	}
	return time.Duration(contract.SleepFlushBudgetMs) * time.Millisecond
}

func (d *Daemon) serve(ctx context.Context, ln net.Listener) error {
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	srv := &control.Server{Backend: &backend{d: d}, Here: hereDoor{d}, Icon: d.bringIcon, Sleeping: d.opts.Sleeping, Logger: d.log.With("component", "control")}
	if d.opts.Review != nil {
		if r := d.opts.Review(d.Node.Syncer); r != nil {
			srv.Review = guardedReview{d: d, ReviewBackend: keptReviews{r, d.commands.keeper}}
		}
	}
	if d.opts.TestHooks {
		srv.Test = testHooks{d: d}
		d.log.Warn("test hooks enabled (LUNAFOLD_TEST_HOOKS=1)")
	}
	srvDone := make(chan error, 1)
	go func() { srvDone <- srv.Serve(runCtx, ln) }()
	valuesDone := make(chan struct{})
	go func() { defer close(valuesDone); d.values.Run(runCtx) }()
	go d.followAsked(runCtx)
	serversDone := make(chan struct{})
	go func() {
		if d.opts.Sleeping.Awake(contract.FeaturePower) {
			d.servers.run(runCtx)
		}
		close(serversDone)
	}()
	// Its own context: a stop ends npm at once, beside the last sync.
	toolsCtx, stopTools := context.WithCancel(runCtx)
	defer stopTools()
	backDone, toolsDone, commandsDone, jobsDone := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() { defer close(commandsDone); d.commands.run(runCtx) }()
	go func() { defer close(jobsDone); _ = d.jobs.Run(runCtx) }()
	go func() { defer close(backDone); d.back.run(runCtx) }()
	go func() { defer close(toolsDone); d.tools.run(toolsCtx) }()
	listDone := make(chan struct{})
	go func() {
		defer close(listDone)
		if d.getsReady() {
			d.list.run(toolsCtx)
		}
	}()
	readyCtx, stopReady := context.WithCancel(runCtx) // so does an install
	defer stopReady()
	readyDone := make(chan struct{})
	go func() {
		defer close(readyDone)
		if d.getsReady() {
			d.ready.run(readyCtx)
		}
	}()
	nodeDone := make(chan error, 1)
	go func() { nodeDone <- d.Node.Run(runCtx) }()
	go d.trust.Hand(runCtx)
	var ports sync.WaitGroup
	if d.opts.Sleeping.Awake(contract.FeaturePorts) {
		ports.Go(func() { _ = d.ports.Run(runCtx) })
	}
	if err := d.Node.StartSync(runCtx); err != nil {
		d.log.Error("sync did not start", "code", string(contract.CodeOf(err)))
	}
	if d.agents != nil {
		d.agents.Start()
	}
	defer d.followFound(runCtx)()
	d.log.Info("daemon started", "version", d.opts.Version)
	var reason string
	for reason == "" {
		select {
		case <-ctx.Done():
			reason = "shutdown"
		case reason = <-d.stopReq:
		case err := <-nodeDone:
			// The router stopped this device (revoked token, another instance): keep the control
			// socket so `lunafold status` shows why, until stopped.
			if stop, ok := errors.AsType[*wsclient.StopError](err); ok && stop.Reason == wsclient.StopDuplicateInstance {
				if err := d.book.SetCopy(true); err != nil { // `npx lunafold` reads it (trust.md §1)
					d.log.Error("that this computer is a copy could not be kept", "error", err.Error())
				}
			}
			d.log.Error("router connection stopped", "error", errString(err))
			nodeDone = nil
			d.ports.Set(contract.ForwardsChangedMsg{}) // no list comes any more: give the ports back
		}
	}
	d.log.Info("daemon stopping", "reason", reason)
	stopTools()
	stopReady()
	go d.servers.endAll() // beside the last sync, which it must not hold up
	go d.Node.StopData(context.Background())
	d.jobs.Say(d.sleepBudget())
	d.Node.Engine.Sleep(contract.ContinuationShutdown, reason, d.sleepBudget())
	d.jobs.Said()
	cancel()
	if nodeDone != nil {
		<-nodeDone
	}
	ports.Wait()
	<-srvDone
	<-valuesDone
	<-serversDone
	<-backDone
	<-toolsDone
	<-listDone
	<-readyDone
	<-commandsDone
	<-jobsDone
	if d.agents != nil {
		d.agents.Close()
	}
	return nil
}

func errString(err error) string {
	if err == nil {
		return "stopped"
	}
	return err.Error()
}

// Shutdown requests the graceful stop of POST /v1/shutdown (presence.sleeping reason user).
func (d *Daemon) Shutdown() {
	d.stopped.Do(func() { d.stopReq <- "user" })
}

func (d *Daemon) currentToken(context.Context) (string, error) {
	d.tmu.Lock()
	defer d.tmu.Unlock()
	if d.token == "" {
		return "", contract.NewError(contract.CodeUnauthorized, "no device token")
	}
	return d.token, nil
}

// reloadToken re-reads the Keychain after a 401/4401, as often as it takes until that is open; a changed token is retried at once. Else a computer of the list of
// machines signs for a new one, and waits until it has it (trust.md §10.2).
func (d *Daemon) reloadToken(ctx context.Context) bool {
	v, err := d.opts.Secrets.Get(ctx, contract.KeychainDeviceToken)
	for err != nil && !errors.Is(err, contract.ErrSecretNotFound) { // locked: it says nothing of this computer
		if d.trust == nil || !d.trust.Wait(ctx) {
			return false
		}
		v, err = d.opts.Secrets.Get(ctx, contract.KeychainDeviceToken)
	}
	d.tmu.Lock()
	changed := err == nil && v != d.token
	if changed {
		d.token = v
	}
	d.tmu.Unlock()
	return changed || d.trust != nil && d.trust.Unauthorized(ctx)
}

// spaces are config.json's spaces, re-read when the file changed (`lunafold spaces allow-secret`
// edits neverSyncOverrides while the daemon runs), less those on a refused file system (D-190).
func (d *Daemon) spaces() []contract.LocalSpace {
	d.reloadSpaces()
	d.cmu.Lock()
	defer d.cmu.Unlock()
	out := make([]contract.LocalSpace, 0, len(d.cfg.Spaces))
	for _, s := range d.cfg.Spaces {
		if d.refused[s.SpaceID] == "" {
			out = append(out, s)
		}
	}
	return out
}

// modes is config.json for remoteSessionModes, re-read as the spaces are: the laptop's own list is the one switch for the
// web's modes that needs no router, so it counts as soon as it is written (config.md §1).
func (d *Daemon) modes() contract.LaptopConfig {
	d.reloadSpaces()
	d.cmu.Lock()
	defer d.cmu.Unlock()
	return contract.LaptopConfig{RemoteSessionModes: d.cfg.RemoteSessionModes}
}

func (d *Daemon) reloadSpaces() {
	d.rmu.Lock() // one reload at a time: no caller reads the old lists while another one loads the file
	defer d.rmu.Unlock()
	st, err := os.Stat(d.opts.Paths.ConfigFile)
	if err != nil {
		return
	}
	d.cmu.Lock()
	same := st.ModTime().Equal(d.cfgMod) && st.Size() == d.cfgSize
	first := d.cfgMod.IsZero()
	d.cfgMod, d.cfgSize = st.ModTime(), st.Size()
	d.cmu.Unlock()
	if same || first {
		return
	}
	cfg, _, err := config.Load(d.opts.Paths.ConfigFile)
	if err != nil {
		d.log.Warn("config.json changed but is invalid; keeping the previous spaces", "error", err.Error())
		return
	}
	d.checkSpaces(cfg.Spaces)
	d.cmu.Lock()
	cfg.Spaces = withKept(cfg.Spaces, d.kept)
	modes := !slices.Equal(d.cfg.RemoteSessionModes, cfg.RemoteSessionModes) || (d.cfg.RemoteSessionModes == nil) != (cfg.RemoteSessionModes == nil)
	d.cfg.Spaces, d.cfg.RemoteSessionModes = cfg.Spaces, cfg.RemoteSessionModes
	d.cmu.Unlock()
	if d.Node != nil {
		d.Node.Redactor.SetSpaces(cfg.Spaces)
		if modes {
			// Not here: a session's lock may be held, and ending a pick takes it.
			go d.Node.Engine.EndYes()
		}
	}
	d.log.Info("config.json spaces reloaded", "spaces", len(cfg.Spaces), "remoteSessionModes", modes)
}

// profile is this laptop's PathProfile (stream.md §5).
func (d *Daemon) profile() contract.PathProfile {
	p := contract.PathProfile{Home: d.opts.Home, Spaces: map[string]string{}, ClaudeConfigDir: config.ClaudeConfigDir(d.cfg, d.opts.Home),
		UID: int64(max(d.opts.UID, 0)), TmpRoot: claude.TmpRoot(d.env(), d.opts.UID), Kept: d.kept} // Windows has no uid: os.Getuid gives -1 (D-420)
	for _, s := range d.cfg.Spaces {
		p.Spaces[s.SpaceID] = s.Path
	}
	return p
}

func (d *Daemon) env() []string {
	if d.opts.Env != nil {
		return d.opts.Env
	}
	return os.Environ()
}
