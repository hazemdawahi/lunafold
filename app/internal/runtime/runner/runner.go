package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/manager"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/jobhost"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/ports"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/starts"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/tunnel"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// Options configure the runner; tests replace the probes and timings.
type Options struct {
	Env        Env
	Version    string
	Components node.Components
	Clock      contract.Clock
	// BackgroundOnly: no sessions of our own (config.md §3); the zero value is with them.
	BackgroundOnly bool
	// BigFiles wakes the separate way for very large files (config.md §3). The zero value is without it, as people get it.
	BigFiles bool
	// Sleeping are the features that this version does not have (launch.md); the zero value has all.
	Sleeping contract.Sleeping
	// Logger defaults to JSON lines on stderr at LUNAFOLD_LOG_LEVEL (machine.md §1.8).
	Logger     *slog.Logger
	HTTPClient *http.Client
	// ClaudeImageVersion is the Claude Code version the image's lockfile pins; InstallClaude npm-installs another
	// version into a prefix; InstallLocked installs one of the image's lockfiles (claude-code or acp below
	// ManifestDir, default /opt/lunafold) into a prefix; InstallRetry are the start's waits between attempts.
	ClaudeImageVersion func(ctx context.Context) (string, error)
	InstallClaude      func(ctx context.Context, version, prefix string) error
	InstallLocked      func(ctx context.Context, pkg, prefix string) error
	ManifestDir        string
	InstallRetry       []time.Duration
	// Chown gives new mirror directories to luna (default: when running as root).
	Chown *bool
	// Lchown sets owners (default os.Lchown); FlyDir is Fly's machine API directory (default /.fly).
	Lchown func(path string, uid, gid int) error
	FlyDir string
	// PathRoot prefixes every directory the runner creates for the layout (tests only; default /).
	PathRoot string
	// Mount bind-mounts the directory src on dst and Unmount undoes it: the trees of a Fly machine (machine.md §1.3).
	// Defaults: mount(2) with MS_BIND and umount(2) on Linux, errors.ErrUnsupported elsewhere.
	Mount   func(src, dst string) error
	Unmount func(dst string) error
	// Executable is this program, which names the programs that listen on ports as the agents' user (`runner
	// port-labels`); empty: they stay without names. ReadSockets reads the listening sockets (default: ports.Config.Read's).
	Executable  string
	ReadSockets func() ([]ports.Socket, error)
	// StopBudget defaults to machineStopTimeoutS − 5 s; HealthEvery to runnerHealthIntervalMs;
	// IdleCheck to 1 s.
	StopBudget  time.Duration
	HealthEvery time.Duration
	IdleCheck   time.Duration
	Timing      engine.Timing
	// GPUEvery defaults to gpuStatusIntervalMs. Device says which files are device files (default: character devices).
	GPUEvery time.Duration
	Device   func(os.FileInfo) bool
	TuneWS   func(*wsclient.Config)
	// Exit ends the process at once (default os.Exit).
	Exit func(status int)
	// Project stands in for a server that makes projects ready (tests only).
	Project *ProjectOptions
	// commands stands in for what keeps commands on a server (tests only).
	commands func(*runner) starts.Host
}

// ErrStopped wraps a terminal stop by the router (revoked token, another instance): the process
// exits non-zero and the provider restarts it.
var ErrStopped = errors.New("runner: the router stopped this machine")

type runner struct {
	o        Options
	env      Env
	log      *slog.Logger
	clock    contract.Clock
	data     string
	n        *node.Node
	tok      *tokens
	book     *signing.Disk   // the list of machines, and this server's key (trust.go)
	trust    *signing.Keeper // keeps both at work
	me       string          // this server's id in the list when it started
	unsigned signed.Refusals // commands that none of the owner's computers signed (jobs.md §15.8)
	versions *claudeVersions
	agents   *manager.Manager // nil without sessions of our own (machine.md §1.10)
	values   *values.Machine
	projects *projects
	jobs     *jobhost.Host // the kept commands (jobs.go)
	author   gitAuthor
	commands *commands // of the owner's computers; nil: none starts here
	health   *healthFile
	watcher  *ports.Watcher
	tunnels  *tunnel.Tunnels
	rebuild  chan struct{}
	bg       sync.WaitGroup // tool setup, environment values
	tools    sync.Once
	// asks is set while the hub waits for the owner's yes to this server. otherHub is set once a code brought it to another
	// hub while it is at work: then it ends at once (onUnauthorized).
	asks     atomic.Bool
	otherHub bool
	// installTried is closed after the start's first install attempt (nil with the test agent).
	installTried chan struct{}
	// setupDone is set once step 2 has ended in this process: hello.setup says done from then on (D-133).
	setupDone atomic.Bool

	base      base
	mu        sync.Mutex
	mode      *contract.PathMode // nil until known (first start: provisional rewrite)
	layout    layout
	kept      *keephere.Store // the folders that a computer keeps for itself; every space and the profile have it
	changed   bool            // the layout changed since sync started
	syncedUp  bool
	cur       *node.Node // the node whose welcomes count (nil while it is replaced)
	built     agentPaths // the agent paths the current node's adapter was built with
	toolWarns []contract.Warning
	treeWarns []contract.Warning // trees_not_persistent (mountTrees)
	// moving is closed when file sync has moved to new space folders (restartSync); nil when no move runs. moveMu
	// orders the moves; fatal ends serve when file sync could not move (D-337).
	moving chan struct{}
	moveMu sync.Mutex
	fatal  chan error
	// credential is the value of the environment's agent credential at the start ("": none), one of this device's own
	// secrets even once a sign-in took its place; signInAt is the last sign-in seen (signedIn).
	credential string
	signInAt   int64
	// report is what device.status says of this host's power, nil until it is known; power takes the orders of a stop for
	// the current node (power.go).
	report atomic.Pointer[contract.PowerReport]
	power  *powerStop
	gpu    *gpuCard // the server's graphics card (gpu.go)
	// lastHome is the agents' home of the run before this one ("": unknown, keepHome).
	lastHome string
}

// moveWaitMax bounds how long a grant waits for file sync to move to new space folders.
const moveWaitMax = 3 * time.Minute

// agentPaths are the paths the agent adapter and agent state are built for.
type agentPaths struct{ home, configDir, tmpRoot string }

func agentPathsOf(p contract.PathProfile) agentPaths {
	return agentPaths{home: p.Home, configDir: p.ClaudeConfigDir, tmpRoot: p.TmpRoot}
}

// Run is `lunafold runner`: it returns nil after SIGTERM/SIGINT (ctx) or an acked idle exit.
func Run(ctx context.Context, o Options) error {
	r := &runner{o: o, env: o.Env, data: o.Env.Data, clock: o.Clock, log: o.Logger, rebuild: make(chan struct{}, 1), fatal: make(chan error, 1)}
	if r.clock == nil {
		r.clock = contract.SystemClock
	}
	if r.log == nil {
		r.log = slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: o.Env.LogLevel}))
	}
	r.log = slog.New(logsafe.Whole(r.log.Handler())) // no path above debug (machine.md §1.8)
	if err := setNotDumpable(); err != nil {
		r.log.Warn("could not mark the runner not dumpable", "error", err.Error())
	}
	if err := setNoCoreDumps(); err != nil {
		r.log.Warn("could not turn core files off", "error", err.Error())
	}
	if err := r.makeDataDirs(); err != nil {
		return err
	}
	writeStarting(r.healthPath(), o.Version, r.clock.Now(), false)
	r.mountTrees()
	if err := r.lockFly(); err != nil {
		return err
	}
	attrs := []any{"version", o.Version, "provider", r.env.Provider, "idleExitS", int64(r.env.IdleExit / time.Second)}
	for k, v := range r.env.Fly {
		attrs = append(attrs, k, v)
	}
	if r.env.TestAgentCommand != nil {
		attrs = append(attrs, "testAgentCommand", true)
	}
	r.log.Info("runner starting", attrs...)
	if c := r.env.Credential; c != nil {
		r.credential = c.Value
	}
	r.signedIn() // before anything reads the credential: a restart brings the container's old environment back
	api := &routerapi.Client{BaseURL: r.env.RouterURL, UserAgent: contract.UserAgent(o.Version, contract.OSLinux, hostArch(), contract.DeviceMachine), HTTP: o.HTTPClient}
	tok := newTokens(secrets.FileStore{Dir: r.stateDir()}, r.env, r.enrollment(api), r.log)
	r.book = signing.Open(r.stateDir())
	if r.waitsForList(ctx, tok) {
		if err := r.waitForList(ctx, tok); ctx.Err() != nil {
			return nil
		} else if err != nil {
			return err
		}
	}
	if r.book.Begun() {
		tok.env.EnrollCode = "" // its key gets it a token, and what the hub answers to a code would take its lists away (forgetHub)
	}
	switch err := tok.resolve(ctx); {
	case err != nil && r.book.Me() != "": // its key gets it a token at the first connection (trust.md §10.2)
	case errors.Is(err, ErrRefused), errors.Is(err, ErrExpired):
		// Another code comes with another container (machine.md §6.5). Until then the outer process stays up, and it ends the jobs
		// that a removed server still has.
		return fmt.Errorf("%w: %v", ErrGone, err)
	case err != nil && ctx.Err() != nil: // stopped while it asked
		return nil
	case err != nil:
		return err
	}
	r.tok = tok
	if err := r.initLayout(); err != nil {
		return err
	}
	r.makeValues(*api)
	r.makeTrust(*api)
	r.projects = r.makeProjects()
	defer r.projects.Stop()
	r.health = &healthFile{path: r.healthPath(), open: StatusFile(r.data), version: o.Version, clock: r.clock, probe: r.probe, quiet: r.quiet, sync: r.syncNow}
	r.gpu = r.newCard()
	r.newPorts()
	r.jobs = r.newJobs()
	if err := r.newCommands(r.jobs.ForStarts()); err != nil {
		return err
	}
	r.jobs.Starts = r.commands.jobStarts()
	if err := r.build(ctx, tok); err != nil {
		return err
	}
	defer r.startJobs(ctx)()
	r.gpu.start(r.node())
	defer r.installAtStart(ctx)()
	for {
		err := r.serve(ctx)
		var c copiedError
		if !errors.As(err, &c) {
			return err
		}
		if r.book.Begun() {
			// Only a computer of the owner makes it a server of its own, by a new list. Until then nothing here changes: not its
			// token, its keys or its values (trust.md §3.5). It notes what it is, and waits from its next start on.
			if err := r.book.SetCopy(true); err != nil {
				r.log.Error("that this server is a copy could not be kept", "error", logsafe.Err(err))
			}
			return fmt.Errorf("%w: %v. Add this one anew on a computer with %s", ErrStopped, c, contract.SetupCommand("add"))
		}
		if err := r.enrollAsNew(ctx, c); err != nil {
			return fmt.Errorf("%w: %v", ErrStopped, err)
		}
	}
}

// enrollment takes a code through the hub (Enrollment). While the owner's yes is awaited the server is healthy: Docker must
// not call it anything else. A token of another hub than the last one's comes after the state of that one is gone (D-634).
func (r *runner) enrollment(api *routerapi.Client) func(ctx context.Context, code string) (string, error) {
	e := &Enrollment{Dir: r.stateDir(), Hostname: r.env.HostName, Clock: r.clock, Log: r.log,
		Listed: func() bool { return r.book.Me() != "" },
		Enroll: func(ctx context.Context, code, claim, hostname string) (routerapi.EnrollAnswer, error) {
			ans, err := api.EnrollServer(ctx, contract.EnrollRequest{Code: code, AppVersion: r.o.Version, OS: contract.OSLinux, Arch: hostArch(), Claim: claim, Hostname: hostname})
			r.asks.Store(ans.Waiting != nil)
			if ans.Waiting != nil && r.health == nil { // later the health loop writes it
				writeStarting(r.healthPath(), r.o.Version, r.clock.Now(), true)
			}
			return ans, err
		}}
	return func(ctx context.Context, code string) (string, error) {
		res, err := e.Run(ctx, code)
		r.asks.Store(false)
		if err != nil {
			return "", err
		}
		last, _, err := loadWelcome(filepath.Join(r.stateDir(), "welcome.json"))
		if err == nil && last.DeploymentID != "" && last.DeploymentID != res.DeploymentID {
			r.log.Warn("this server comes to another hub: what it knew of the last one goes")
			r.otherHub = r.health != nil
			err = forgetHub(r.stateDir())
		}
		return res.Token, err
	}
}

// forgetHub deletes what the state directory holds of a hub, before the token of another one is kept (machine.md §1.4,
// D-634). The claim, what `runner who` tells and the environment values are this server's own, and a text in kept/ may be
// nowhere else (D-1699). welcome.json, by which the next start knows that it has to go on after a cut, goes last.
func forgetHub(dir string) error {
	all, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	for _, f := range all {
		switch f.Name() {
		case "claim", "who", "values", "kept", "welcome.json":
		default:
			if err := os.RemoveAll(filepath.Join(dir, f.Name())); err != nil {
				return fmt.Errorf("runner: %w", err)
			}
		}
	}
	// The agents that the last owner added, their keys and their records, which are beside the state (agents.go), and the
	// conversations that one of them got from another.
	of := manager.OnMachine(filepath.Dir(dir))
	for _, gone := range []string{keysDir(filepath.Dir(dir)), of.Records, of.Copies, filepath.Join(filepath.Dir(dir), "handovers")} {
		if err := os.RemoveAll(gone); err != nil {
			return fmt.Errorf("runner: %w", err)
		}
	}
	if err := os.Remove(filepath.Join(dir, "welcome.json")); err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	return nil
}

// copiedError ends serve on a server that runs on a copy of another one's data folder while that one is
// connected; code enrolls it as a server of its own (D-403).
type copiedError struct{ of, code string }

func (c copiedError) Error() string { return "this server runs on a copy of " + c.of }

// stoppedBy is the error of a node that the router stopped for good (*wsclient.StopError).
func (r *runner) stoppedBy(err error) error {
	r.health.set(StateError)
	var st *wsclient.StopError
	if errors.As(err, &st) && st.Copied != nil && st.Copied.EnrollmentCode != nil {
		return copiedError{of: st.Copied.DeviceName, code: *st.Copied.EnrollmentCode}
	}
	if r.tok.isGone() {
		r.commands.stopping() // nothing begins here any more, and what waits would keep every update away (machine.md §6.3)
		if r.book.Removed() {
			return removedHere(err)
		}
		return fmt.Errorf("%w: %v", ErrGone, err)
	}
	return fmt.Errorf("%w: %v", ErrStopped, err)
}

// enrollAsNew makes this server, which has no list of machines, a device of its own (machine.md §1.4): it forgets the leases, the
// claim and `who`, which are the first server's, exchanges the code for a token, keeps that in the state directory and builds the
// runtime again. Its files are checked against the index as at any start.
func (r *runner) enrollAsNew(ctx context.Context, c copiedError) error {
	r.log.Warn("this server runs on a copy of another one, which is connected; it joins as a server of its own", "copyOf", c.of)
	if err := dropFiles(r.stateDir(), "leases.json", "claim", "who"); err != nil {
		return err
	}
	if err := r.tok.enrollAs(ctx, c.code); err != nil {
		return err
	}
	r.setupDone.Store(false)
	r.report.Store(nil) // it names the first server
	r.mu.Lock()
	r.syncedUp, r.changed = false, false
	r.mu.Unlock()
	return r.build(ctx, r.tok)
}

// installAtStart installs the agent software in the background from the start on (machine.md §1.5), never with the
// test agent and never without sessions of our own (§1.10); tool setup waits for its first attempt (installTried), and
// once it succeeds claude is linked on PATH. The returned func stops it and waits.
func (r *runner) installAtStart(ctx context.Context) (stop func()) {
	if r.env.TestAgentCommand != nil || r.o.BackgroundOnly {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	delays := r.o.InstallRetry
	if len(delays) == 0 {
		delays = bootRetry
	}
	v := r.versions
	tried := make(chan struct{})
	r.installTried = tried
	go func() {
		defer close(done)
		v.boot(ctx, delays, func() { close(tried) }, func() {
			r.linkClaude(v.pinnedExecutable(ctx))
			r.node().Engine.RefreshStatus()
		})
	}()
	return func() {
		cancel()
		<-done
	}
}

// linkClaude makes /usr/local/bin/claude a symlink to the pinned claude on the volume once it is installed, so the
// agents' hooks and scripts and machine-setup.sh find claude on PATH as when the image carried it (machine.md §1.7).
// Only as root on a cloud or own machine, never for the local runner.
func (r *runner) linkClaude(exe string) {
	if exe == "" || r.env.Provider == "local" || !r.chown() {
		return
	}
	link := filepath.Join(r.pathRoot(), "usr", "local", "bin", "claude")
	if cur, err := os.Readlink(link); err == nil && cur == exe {
		return
	}
	tmp := link + ".lunafold-new"
	_ = os.Remove(tmp)
	err := os.Symlink(exe, tmp)
	if err == nil {
		err = os.Rename(tmp, link)
	}
	if err != nil {
		_ = os.Remove(tmp)
		r.log.Warn("claude not linked on PATH", "error", logsafe.Err(err))
		r.log.Debug("claude not linked on PATH", "error", err.Error())
	}
}

func (r *runner) stateDir() string { return filepath.Join(r.data, "state") }

func (r *runner) healthPath() string { return filepath.Join(r.stateDir(), "health.json") }

// makeDataDirs recreates the /data layout of machine.md §1.2 at every start, modes and (as root)
// owners included, before anything reads /data. A symlink in the layout is an error.
func (r *runner) makeDataDirs() error {
	chown := r.owner()
	type dir struct {
		path     string
		mode     os.FileMode
		uid, gid int
	}
	dirs := []dir{{r.data, 0o755, 0, 0}, {r.stateDir(), 0o700, 0, 0}, {filepath.Join(r.stateDir(), "values"), 0o700, 0, 0}, {filepath.Join(r.data, "cache"), 0o700, 0, 0},
		{filepath.Join(r.data, "cache", "npm"), 0o700, 0, 0}, {filepath.Join(r.data, "claude"), 0o755, 0, 0},
		{filepath.Join(r.data, "agents"), 0o755, 0, 0}, {filepath.Join(r.data, "agent-records"), 0o711, 0, 0}, {keysDir(r.data), 0o700, 0, 0},
		{filepath.Join(r.data, "handovers"), 0o711, 0, 0},
		{filepath.Join(r.data, "acp"), 0o755, 0, 0}, {filepath.Join(r.data, "logs"), 0o700, 0, 0},
		{filepath.Join(r.data, "logs", "agents"), 0o700, 0, 0}, {filepath.Join(r.data, "npm-global"), 0o755, LunaUID, LunaGID},
		{filepath.Dir(jobsDir(r.data)), 0o755, 0, 0}, {jobsDir(r.data), 0o700, LunaUID, LunaGID}}
	if r.env.Provider == "fly" {
		// The trees mountTrees binds to /Users, /work and /home/luna, with those directories' owners and modes in the
		// image; luna cannot enter them from this side (§1.3, D-132).
		trees := filepath.Join(r.data, "trees")
		dirs = append(dirs, dir{trees, 0o700, 0, 0}, dir{filepath.Join(trees, "Users"), 0o755, 0, 0}, dir{filepath.Join(trees, "work"), 0o755, 0, 0},
			dir{filepath.Join(trees, "home"), 0o755, 0, 0}, dir{filepath.Join(trees, "home", "luna"), 0o700, LunaUID, LunaGID})
	}
	for _, d := range dirs {
		mkdir := os.Mkdir
		if d.path == r.data {
			mkdir = os.MkdirAll
		}
		if err := mkdir(d.path, d.mode); err != nil && !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("runner: %w", err)
		}
		st, err := os.Lstat(d.path)
		if err != nil {
			return fmt.Errorf("runner: %w", err)
		}
		if !st.IsDir() {
			return fmt.Errorf("runner: %s must be a directory, not a symlink or a file", d.path)
		}
		if chown != nil {
			if err := chown(d.path, d.uid, d.gid); err != nil {
				return fmt.Errorf("runner: chown %s: %w", d.path, err)
			}
		}
		if err := os.Chmod(d.path, d.mode); err != nil {
			return fmt.Errorf("runner: %w", err)
		}
	}
	return nil
}

// lockFly makes Fly's machine API directory root:root 0700 so luna cannot call the machine API
// (machine.md §1.2).
func (r *runner) lockFly() error {
	dir := r.o.FlyDir
	if dir == "" {
		dir = "/.fly"
	}
	st, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !st.IsDir()) {
		return nil
	}
	if chown := r.owner(); err == nil && chown != nil {
		err = chown(dir, 0, 0)
	}
	if err == nil {
		err = os.Chmod(dir, 0o700)
	}
	if err == nil {
		return nil
	}
	if r.chown() && r.env.Provider == "fly" {
		return fmt.Errorf("runner: cannot lock %s: %w", dir, err)
	}
	r.log.Warn("machine API directory not locked", "error", logsafe.Err(err))
	return nil
}

// initLayout restores the paths of the last welcome (IM-11) or starts with the rewrite profile. It reads the last run's
// health.json, which this run then overwrites.
func (r *runner) initLayout() error {
	if h, err := readHealth(r.healthPath()); err == nil {
		r.lastHome = h.AgentHome
	}
	ws, ok, err := loadWelcome(filepath.Join(r.stateDir(), "welcome.json"))
	if err != nil {
		return err
	}
	r.mode = r.env.PathMode
	if r.mode == nil && ok && ws.PathMode != "" {
		m := ws.PathMode
		r.mode = &m
	}
	mode := contract.PathModeRewrite
	if r.mode != nil {
		mode = *r.mode
	}
	r.base = machineBase()
	if r.env.Provider == "local" {
		r.base = localBase(r.env.Home, r.data, os.Getuid(), r.env.TmpDir)
		if err := os.MkdirAll(r.base.Tmp, 0o700); err != nil {
			return fmt.Errorf("runner: %w", err)
		}
	}
	if r.kept, err = keephere.Open(r.stateDir()); err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	r.layout = r.layoutFor(mode, ws.LaptopPaths, ws.Spaces)
	if err := r.kept.Find(r.layout.Spaces); err != nil { // the marks hold without the list
		r.log.Warn("the list of folders that stay on one computer was not written", "err", logsafe.Err(err))
	}
	return nil
}

// newVersions installs the agent software and aligns the agents' Claude Code (machine.md §1.7); never with the test
// agent (§1.4) and never without sessions of our own (§1.10).
func (r *runner) newVersions() *claudeVersions {
	manifests := r.o.ManifestDir
	if manifests == "" {
		manifests = manifestDir
	}
	image := r.o.ClaudeImageVersion
	if image == nil {
		image = pinnedClaudeVersion(manifests)
	}
	install := r.o.InstallClaude
	if install == nil {
		install = npmInstall(r.data)
	}
	locked := r.o.InstallLocked
	if locked == nil {
		locked = npmLocked(r.data, manifests)
	}
	return &claudeVersions{dir: filepath.Join(r.data, "claude"), acpDir: filepath.Join(r.data, "acp"), manifests: manifests,
		image: image, install: install, installLocked: locked, primary: r.primaryVersion,
		timeout: time.Duration(contract.ClaudeInstallTimeoutMs) * time.Millisecond, log: r.log.With("component", "claude"),
		skip: r.env.TestAgentCommand != nil || r.o.BackgroundOnly, rests: r.resting}
}

// build makes the node for the current layout; the adapter and agent state get the agent's paths.
func (r *runner) build(ctx context.Context, tok *tokens) error {
	o := r.o
	r.versions = r.newVersions()
	secretValues := []string{}
	for _, s := range []string{tok.cur, r.env.MachineToken, r.credential} {
		if s != "" {
			secretValues = append(secretValues, s)
		}
	}
	mode := r.currentMode()
	l := r.layoutNow()
	agentHome := "" // the image's agent user
	if r.env.Provider == "local" {
		agentHome = l.Profile.Home // the local runner has no /home/luna (machine.md §5)
	}
	caps := []contract.Capability{contract.CapabilityACP, contract.CapabilityAgentMode, contract.CapabilityOwnerYes, contract.CapabilityPower, contract.CapabilityAgents, contract.CapabilityPorts}
	if o.BackgroundOnly {
		caps = []contract.Capability{contract.CapabilityPower, contract.CapabilityPorts}
	}
	if o.BigFiles {
		caps = append(caps, contract.CapabilityData)
	}
	caps = append(caps, contract.CapabilityJobs, contract.CapabilityKeepHere)
	data, hints := r.bigFiles(caps), NewQuiet(ctx, r.clock)
	caps = r.commands.caps(caps)
	var n *node.Node
	var err error
	n, err = node.New(node.Config{Role: contract.DeviceMachine, Version: o.Version, RouterURL: r.env.RouterURL, Components: o.Components, AgentHome: agentHome,
		Owner: r.fileOwner(), Executable: r.versions.pinnedExecutable(context.Background()),
		Token: tok.get, OnUnauthorized: r.onUnauthorized, Secrets: secretValues, StateDir: r.stateDir(),
		OwnerModes: func() []string { return contract.OwnerYesModes }, OwnerCredential: ownerCredential(r.env),
		SealKey: r.values.PublicKey, OnValuesChanged: r.values.Changed, OnTrust: r.askTrust, MoreTrust: r.moreTrust, Ready: r.projects.ready(),
		AgentLogDir: filepath.Join(r.data, "logs", "agents"), Profile: l.Profile, PathMode: &mode, ConfigDir: l.Profile.ClaudeConfigDir,
		DataDir: r.data, Capabilities: caps, Data: data, KeepHere: &node.KeepConfig{Store: r.kept, Changed: r.jobs.Changed},
		BackgroundOnly: o.BackgroundOnly, Sleeping: o.Sleeping, Power: r.report.Load, GPU: r.gpu.said.Load, Jobs: r.jobs, Held: r.commands.held, Runs: r.commands.runs, Unsigned: r.trustLines, Setup: r.setupState, Ports: r.watcher.List, Spaces: r.spaces, Spawn: r.spawn,
		Values:  engine.Values{Ready: r.values.Ready, Missing: r.values.Missing},
		Prepare: r.versions.Prepare, AcceptWelcome: func(w contract.DeviceWelcomeMsg) bool { return r.acceptWelcome(n, w) },
		SpaceCheck: func(id string) error { r.waitMove(); return spaceTooLarge(n, id) }, Warnings: r.warnings, AgentWarnings: r.agentWarnings,
		Book:  r.book, // no file syncs that nobody of the list signed (state.md §18)
		Hints: hints, Clock: r.clock, Logger: r.log, HTTPClient: o.HTTPClient, Timing: o.Timing, TuneWS: o.TuneWS})
	if err != nil {
		return err
	}
	power := r.newPowerStop(n)
	n.OnForwards(func(m contract.ForwardsChangedMsg) { r.watcher.Set(m); r.tunnels.Set(m) }, r.tunnels.Drop)
	r.mu.Lock()
	r.n, r.cur, r.built, r.power = n, n, agentPathsOf(l.Profile), power
	r.mu.Unlock()
	r.commands.on(n, hints, data)
	r.projects.resume()            // a stop that the last node was told of ended with it
	r.keepSecret(r.values.Given()) // before it uploads anything
	if !o.BackgroundOnly {
		r.keepAgents(n, l.Profile.Home)
	}
	return nil
}

// ownerCredential is the SHA-256 of the token and the enrollment code that the environment holds, "" when it holds
// neither: only a start with another one, as after a recovery, trusts the owner's passkeys afresh (machine.md §1.4). The
// router can refuse a token, but it cannot change an own machine's environment.
func ownerCredential(env Env) string {
	if env.MachineToken == "" && env.EnrollCode == "" {
		return ""
	}
	return contract.SHA256Hex([]byte(env.MachineToken + "\n" + env.EnrollCode))
}

func (r *runner) node() *node.Node {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n
}

func (r *runner) probe() (connected bool, leases int, agentHome string) {
	n := r.node()
	return n.WS.State() == contract.ConnReady || r.asks.Load(), n.Leases.Count(), r.layoutNow().Profile.Home
}

// syncNow is what `lunafold runner health` says of this server's sync.
func (r *runner) syncNow() *contract.RunnerSync {
	st := r.node().Status()
	return &contract.RunnerSync{Spaces: st.Spaces, Guards: st.Guards, Warnings: st.Warnings, AgentFiles: st.AgentFiles, Unsigned: st.Unsigned}
}

// quiet reports whether nothing of an agent is under way here (machine.md §7.9): no session at work, no command that runs or
// waits to start, also none that nobody has looked for yet, no program that an agent left running, and no agent that is being
// installed. A sign-in is a command in the container, which the unit sees.
func (r *runner) quiet() bool {
	n := r.node()
	r.mu.Lock()
	agents := r.agents
	r.mu.Unlock()
	return n.Engine.Quiet() && !r.jobsBusy() && len(r.programs(n)) == 0 && (agents == nil || !agents.Busy())
}

// spaceTooLarge reports a space A1 does not materialize because it exceeds machineSpaceMaxPercent
// of the trees' filesystem (machine.md §1.3): the engine sends session.error and releases. A full router is none (D-811).
func spaceTooLarge(n *node.Node, spaceID string) error {
	for _, st := range n.Syncer.Status() {
		if st.Namespace == spaceID && st.LastError != nil && st.LastError.Code == contract.CodeInsufficientStorage && !st.LastError.RouterFull() {
			return engine.SpaceTooLarge(spaceID)
		}
	}
	return nil
}

func (r *runner) currentMode() contract.PathMode {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.mode == nil {
		return contract.PathModeRewrite
	}
	return *r.mode
}

func (r *runner) spaces() []contract.LocalSpace {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]contract.LocalSpace(nil), r.layout.Spaces...)
}

func (r *runner) warnings() []contract.Warning {
	var files []contract.Warning
	if r.values != nil {
		files = r.values.Warnings()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Concat(r.layout.Warnings, r.toolWarns, r.treeWarns, files)
}

// setupState is hello.setup (stream.md §5): running until step 2 has ended in this process.
func (r *runner) setupState() contract.SetupState {
	if r.setupDone.Load() {
		return contract.SetupDone
	}
	return contract.SetupRunning
}

func (r *runner) agentWarnings() []contract.WarningCode {
	r.mu.Lock()
	ws := append([]contract.WarningCode(nil), r.env.CredentialWarns...)
	r.mu.Unlock()
	return append(ws, r.versions.warnings()...)
}

// spawn completes an agent's options on the machine (agents.md §2.2): HOME, the mirror temp dir,
// the one credential (none: Claude Code uses its own login) and the aligned Claude Code; never CLAUDE_CONFIG_DIR.
func (r *runner) spawn(o contract.SpawnOptions) (contract.SpawnOptions, error) {
	r.mu.Lock()
	home := r.layout.Profile.Home
	o.Credential = r.env.Credential
	r.mu.Unlock()
	o.Home, o.ConfigDir, o.TmpDir = home, "", r.base.Tmp
	if r.currentMode() == contract.PathModeMirror {
		o.TmpDir = mirrorTmpDir
	}
	o.Executable = r.versions.executable()
	o.ExtraEnv = append(o.ExtraEnv, r.projects.agentEnv(o.Cwd, !o.Untrusted)...)
	return o, nil
}

// primaryVersion reads the primary laptop's Device.claudeCodeVersion (machine.md §1.7): "" when it reports none, an
// error while the device list is unknown (it always holds this machine).
func (r *runner) primaryVersion(ctx context.Context) (string, error) {
	devices := r.n.Devices(ctx)
	for _, d := range devices {
		if d.Kind == contract.DeviceLaptop && d.Primary && d.ClaudeCodeVersion != nil {
			return *d.ClaudeCodeVersion, nil
		}
	}
	if len(devices) == 0 {
		return "", errors.New("runner: the device list is unknown")
	}
	return "", nil
}

// acceptWelcome persists the welcome's paths; a changed layout is applied and the socket
// reconnects once before anything pushed on it runs (stream.md §5, IM-11). New agent paths
// before set-up replace the node (serve); after it they apply at the next start.
func (r *runner) acceptWelcome(n *node.Node, w contract.DeviceWelcomeMsg) bool {
	defer r.values.Changed() // with the spaces of this welcome
	if err := saveWelcome(filepath.Join(r.stateDir(), "welcome.json"), welcomeState{LaptopPaths: w.LaptopPaths, Spaces: w.Spaces, PathMode: w.Settings.PathMode,
		DeploymentID: w.DeploymentID, DeviceID: w.DeviceID}); err != nil {
		r.log.Warn("welcome.json not saved", "error", logsafe.Err(err))
		r.log.Debug("welcome.json not saved", "error", err.Error())
	}
	if err := SaveWho(r.stateDir(), WhoConnected, w.DeviceID, r.env.EnrollCode); err != nil {
		r.log.Warn("who not saved", "error", logsafe.Err(err))
	}
	r.mu.Lock()
	if n != r.cur {
		r.mu.Unlock()
		return false
	}
	sentMode := contract.PathModeRewrite
	if r.mode != nil {
		sentMode = *r.mode
	} else {
		// First start: the deployment's setting applies before anything is materialized.
		m := w.Settings.PathMode
		if m != contract.PathModeRewrite {
			m = contract.PathModeMirror
		}
		r.mode = &m
	}
	mode := *r.mode
	next := r.layoutFor(mode, w.LaptopPaths, w.Spaces)
	if left := len(w.Spaces) - len(next.Spaces); left > 0 {
		r.log.Warn("spaces left out: the router names no folder below /work for them", "spaces", left)
	}
	if r.syncedUp {
		// Agents may run with the current HOME and config dir.
		next.Profile.Home, next.Profile.ClaudeConfigDir, next.Profile.TmpRoot = r.built.home, r.built.configDir, r.built.tmpRoot
	}
	same := next.equal(r.layout) && mode == sentMode
	r.layout.Warnings = next.Warnings
	if same {
		restart := r.changed && r.syncedUp
		r.changed = false
		var moved chan struct{}
		if restart {
			moved = r.startMove()
		}
		r.mu.Unlock()
		if restart {
			go r.restartSync(next.Profile, mode, moved, false)
		}
		return true
	}
	r.layout, r.changed = next, true
	rebuild := agentPathsOf(next.Profile) != r.built
	if rebuild {
		r.cur = nil
	}
	if r.syncedUp && !rebuild {
		// D-337: after set-up the move runs on this connection, with the old profile in effect until the sessions of
		// the moved spaces are released; then the new profile goes into effect and the runner reconnects with it.
		// Grants wait for the move from now on.
		r.changed = false
		moved := r.startMove()
		r.mu.Unlock()
		r.log.Info("machine paths changed; moving file sync", "pathMode", string(mode), "spaces", len(next.Spaces))
		go r.restartSync(next.Profile, mode, moved, true)
		return true
	}
	r.mu.Unlock()
	if rebuild {
		r.log.Info("agent paths changed; rebuilding the runtime", "pathMode", string(mode), "spaces", len(next.Spaces))
		n.WS.SetOnline(false) // n is given up: until serve stops it, it says no other hello with the old paths
		select {
		case r.rebuild <- struct{}{}:
		default:
		}
		return false
	}
	if err := n.SetProfile(next.Profile); err != nil {
		r.log.Error("path profile rejected", "code", string(contract.CodeOf(err)))
	}
	n.SetPathMode(&mode)
	r.log.Info("machine paths changed; reconnecting", "pathMode", string(mode), "spaces", len(next.Spaces))
	return false
}

// startMove opens a move of file sync (restartSync): from now on a grant waits at its space check until moved is
// closed. Called with r.mu held.
func (r *runner) startMove() chan struct{} {
	moved := make(chan struct{})
	r.moving = moved
	return moved
}

// restartSync moves file sync to the layout of the last welcome, whose profile is profile (D-337): Node.RestartSync
// releases the sessions of the moved spaces with the old profile in effect, commits what is left in their old
// folders, puts the new profile into effect and starts file sync on the new folders; then, with reconnect, the runner
// reconnects so that its hello carries the new profile (IM-11). Until moved is closed a grant waits at its space check
// (waitMove), so no session starts in a new folder before file sync is there. When file sync does not start again the
// runner stops, and the provider starts it again with the new paths (welcome.json): a runner without file sync must
// not go on looking healthy.
func (r *runner) restartSync(profile contract.PathProfile, mode contract.PathMode, moved chan struct{}, reconnect bool) {
	r.moveMu.Lock()
	defer r.moveMu.Unlock()
	defer func() {
		r.mu.Lock()
		if r.moving == moved {
			r.moving = nil
		}
		r.mu.Unlock()
		close(moved)
		r.values.Changed() // it waited for the new folders
	}()
	if err := r.makeDirs(); err != nil {
		r.log.Error("mirror paths not created", "error", logsafe.Err(err))
		r.log.Debug("mirror paths not created", "error", err.Error())
	}
	if err := r.n.RestartSync(context.Background(), profile, &mode); err != nil {
		r.log.Error("file sync did not restart; the runner stops so that it starts again with the new paths", "code", string(contract.CodeOf(err)))
		select {
		case r.fatal <- fmt.Errorf("runner: file sync did not restart: %w", err):
		default:
		}
		return
	}
	r.log.Info("file sync moved to the new paths", "spaces", len(r.layoutNow().Spaces))
	if reconnect {
		r.n.WS.Reconnect()
	}
}

// waitMove holds a grant while file sync moves to new space folders (restartSync), at most moveWaitMax.
func (r *runner) waitMove() {
	r.mu.Lock()
	moving := r.moving
	r.mu.Unlock()
	if moving == nil {
		return
	}
	t := r.clock.NewTimer(moveWaitMax)
	defer t.Stop()
	select {
	case <-moving:
	case <-t.C():
	}
}

func (r *runner) layoutNow() layout {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.layout
}

func (r *runner) pathRoot() string {
	if r.o.PathRoot != "" {
		return r.o.PathRoot
	}
	return "/"
}

func (r *runner) chown() bool {
	if r.o.Chown != nil {
		return *r.o.Chown
	}
	return os.Geteuid() == 0
}

// fileOwner owns what A1 and A2 materialize: the agent user when the runner runs as root
// (machine.md §1.2), nil otherwise.
func (r *runner) fileOwner() *contract.FileOwner {
	if !r.chown() {
		return nil
	}
	return &contract.FileOwner{UID: LunaUID, GID: LunaGID}
}

// owner sets owners when the runner runs as root; nil otherwise.
func (r *runner) owner() func(path string, uid, gid int) error {
	if !r.chown() {
		return nil
	}
	if r.o.Lchown != nil {
		return r.o.Lchown
	}
	return os.Lchown
}
