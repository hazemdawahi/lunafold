// Package cli implements the `lunafold` commands (README §6.3 A3, config.md §3).
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/power"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/winstart"
)

// Env is everything a command touches; main fills it from the process and tests from fakes.
type Env struct {
	Args    []string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Environ []string
	// Home is the user's home directory (~/.lunafold lives there).
	Home    string
	Version string
	// Executable is this binary's absolute path (hooks point at it).
	Executable string
	Components node.Components
	Review     func(contract.Syncer) control.ReviewBackend
	// Secrets is the login Keychain (fakes in tests).
	Secrets contract.SecretStore
	// ReadSecret reads one secret line without echo when stdin is a terminal.
	ReadSecret func(prompt string) (string, error)
	// Interactive reports whether stdin is a terminal (questions are asked only then).
	Interactive bool
	// Live reports whether stdout is a terminal, where a line can be written again.
	Live bool
	// Command runs a program and returns its stdout (`fly tokens create`, doctor probes).
	Command func(ctx context.Context, name string, args ...string) (string, error)
	// RunInput runs a program with stdin and the given output (`ssh` for an own machine).
	RunInput   func(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, name string, args ...string) error
	HTTPClient *http.Client
	// FlyAPI is the Fly Machines API origin (tests: an httptest server).
	FlyAPI string
	// StartPower starts the OS power source for the daemon (power.Start).
	StartPower func(h *power.Hub, budget time.Duration, log *slog.Logger) (power.Source, error)
	Now        func() time.Time

	in *bufio.Reader // stdin lines, shared by every prompt of one command
	// adminPoll, when set, replaces cliPollIntervalMs between admin-token polls (tests).
	adminPoll time.Duration
	// columns, when set, is the width of the terminal (tests). program is the agent's own one, where config.json names none
	// and a command looked for it (back.go).
	columns func() int
	program string
	// startTask, when set, starts the scheduled task that is the service manager of a Windows PC (D-427); Run sets it there.
	startTask func(ctx context.Context) error
	// browse, when set, takes the place of this computer's browser (tests).
	browse func(ctx context.Context, address string, secret bool) (gone func(), err error)
	// machineRoot, when set, is the root of the file system that `agent login` looks at in a container (tests).
	machineRoot string
	// master, when set, is the socket through which the ssh runs of one command share a connection ("": each has its own).
	master string
	// sshOptions are more options for the ssh runs of one command. ssh takes the first word that it gets on something.
	sshOptions []string
}

// exit codes
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

type command struct {
	usage string
	run   func(ctx context.Context, e *Env, args []string) error
}

func commands() map[string]command {
	return map[string]command{
		"daemon":     {"daemon [start [--quiet]|stop]", runDaemon},
		"runner":     {"runner [health|quiet|who|keys|trust]", runRunner},
		"status":     {"status [--watch] [--json]", runStatus},
		"back":       {backUsage, runBack},
		"mode":       {"mode [laptop|cloud]", runMode},
		"machine":    {"machine [status|start|stop|size [small|medium|large]] [--yes] [--json]", runMachine},
		"machines":   {"machines [--json]", runMachines},
		"stop":       {stopUsage + " | stop <job id>", stopWord},
		"start":      {startUsage, powerCommand(runStart)},
		"at-home":    {atHomeUsage, runAtHome},
		"sessions":   {"sessions [--json]", runSessions},
		"projects":   {projectsUsage, runProjects},
		"ports":      {"ports [--json] | ports open|close <port>", runPorts},
		"hooks":      {"hooks install|uninstall", runHooks},
		"hook":       {"hook <Event>", runHook},
		"doctor":     {"doctor [--json]", runDoctor},
		"first-look": {"first-look --cwd <dir> [--folder <dir>] | --projects <dir> | --size <dir> --max-bytes <n> | --hub", runFirstLook},
		"keychain":   {"keychain set device-token", runKeychain},
		"join-check": {"join-check (one JSON object on stdin)", runJoinCheck},
		"agent":      {"agent list | agent login|key|logout <agent> [--on <[user@]host> [--dir <dir>]] [--with <way>] | agent add|remove <agent> | agent login claude --on <[user@]host> [--dir <dir>] [--if-needed] | agent logout claude | agent auth set (--app <fly app> --machine <machine id> [--mint] | --ssh <[user@]host> [--dir <dir>]) [--now]", runAgent},
		"review":     {"review [accept|reject <namespace> <path>]", runReview},
		"spaces":     {"spaces allow-secret <space> <pattern>", runSpaces},
		"bring-back": {"bring-back <sessionId> [--now]", runBringBack},
		"claude":     {"claude [claude args]", runClaude},
		"copies":     {copiesUsage, runCopies},
		"run":        {runUsage, runRun},
		"jobs":       {jobsUsage, runJobs},
		"__running":  {"__running", runRunning},
		"mcp":        {"mcp [--not-kept]", runMCP},
		"tray":       {"tray", runTray}, // brings the icon back; with daemon.IconUntilEOF it is the icon
		"open":       {openUsage, runOpen},
		"sync":       {"sync flush|pause|resume|rescan [id] | sync confirm|reject [confirmationId] | sync pause --for 30m", runSync},
		"history":    {historyUsage, runHistory},
		"restore":    {restoreUsage, runRestore},
		"devices":    {"devices [revoke <deviceId>]", runDevices},
		"data-link":  {dataLinkUsage, runDataLink},
		"values":     {"values send [folder] | values forget [folder] | values bring | values allow <server> [<project>] | values take-back <server> [<project>] | values make NAME... [--file <path>]", runValues},
		"setup":      {"setup [setup options]", runSetup},
		"startup":    {"startup add [--no-modify-path] | startup remove", runStartup},
		"add":        {"add <[user@]host> [add options]", runAdd},
		"version":    {"version [--json]", runVersion},
		"yes":        {yesUsage, runYes},
		"trust":      {trustUsage, runTrust},
		"remove":     {removeUsage, runRemove},
	}
}

// sessionCommands serve only sessions of our own: without them (config.md §3) each answers with noSessions.
var sessionCommands = []string{"mode", "sessions", "agent", "bring-back"}

const noSessions = "This version runs no sessions of its own. Use your agent in its own window."

// testHookSwitches are the harness switches this binary honours under LUNAFOLD_TEST_HOOKS=1
// (docs/integration/harness.md N1-N5).
var testHookSwitches = []string{"power", "network", "secrets_dir", "ca_file", "no_power_source", "local_runner", "boot_id", "idle_pull", "project_url", "data", "values_apart"}

// runVersion is `lunafold version [--json]`; it reads no config, secret or network.
func runVersion(_ context.Context, e *Env, args []string) error {
	switch {
	case len(args) == 0:
		e.printf("lunafold %s\n", e.Version)
		return nil
	case len(args) == 1 && args[0] == "--json":
		hooks := []string{}
		if e.getenv(control.TestHooksEnv) == "1" {
			hooks = testHookSwitches
		}
		return e.printJSON(struct {
			Version   string   `json:"version"`
			TestHooks []string `json:"testHooks"`
		}{e.Version, hooks})
	}
	return usageError{"expected --json"}
}

// usageError is a wrong command line (exit 2).
type usageError struct{ msg string }

func (u usageError) Error() string { return u.msg }

// Run executes one command line and returns the exit code.
func Run(ctx context.Context, e Env) int {
	if e.Now == nil {
		e.Now = time.Now
	}
	if e.startTask == nil && runtime.GOOS == "windows" {
		e.startTask = winstart.Start
	}
	cmds := commands()
	if len(e.Args) == 0 || e.Args[0] == "help" || e.Args[0] == "--help" || e.Args[0] == "-h" {
		e.usage(cmds)
		if len(e.Args) == 0 {
			return exitUsage
		}
		return exitOK
	}
	// `lunafold hook` must never fail a Claude Code hook (fail-open, agents.md §4.3).
	if e.Args[0] == "hook" {
		if asleepCommand(e.sleeping(), e.Args) != "" { // the settings of an earlier version still name it: nothing is read or said
			return exitOK
		}
		return runHookCommand(ctx, &e, e.Args[1:])
	}
	c, ok := cmds[e.Args[0]]
	if !ok {
		fmt.Fprintf(e.Stderr, "lunafold: unknown command %q\n", e.Args[0])
		e.usage(cmds)
		return exitUsage
	}
	if f := asleepCommand(e.sleeping(), e.Args); f == contract.FeatureSessions {
		fmt.Fprintln(e.Stderr, noSessions)
		return exitError
	} else if f != "" {
		fmt.Fprintln(e.Stderr, contract.NotInThisVersion)
		return exitError
	}
	err := c.run(ctx, &e, e.Args[1:])
	var ue usageError
	var es exitStatus
	switch {
	case err == nil:
		return exitOK
	case errors.As(err, &es):
		return int(es)
	case errors.As(err, &ue):
		fmt.Fprintf(e.Stderr, "lunafold: %s\nusage: lunafold %s\n", ue.msg, usageWords(e.sleeping(), c.usage))
		return exitUsage
	case errors.Is(err, errSilent):
		return exitError
	}
	fmt.Fprintf(e.Stderr, "lunafold: %s\n", message(err))
	return exitError
}

// errSilent ends a command with exit 1 after it printed its own report.
var errSilent = errors.New("failed")

// onItsOwn is what the words say once the end of a used-up day has passed. The program does that, a command does not.
const onItsOwn = " It tries again."

func message(err error) string {
	if errors.Is(err, control.ErrDaemonDown) {
		return "the daemon is not running (start it with `lunafold daemon start`)"
	}
	var ce *contract.Error
	if errors.As(err, &ce) {
		body := ce.Body()
		if rests := (statustext.Words{Now: time.Now()}).RestsLine(&body); rests != "" {
			return strings.TrimSuffix(rests, onItsOwn)
		}
		return statustext.Safe(fmt.Sprintf("%s (%s)", ce.Message, ce.Code)) // the hub's words can hold anything
	}
	return err.Error()
}

func (e *Env) usage(cmds map[string]command) {
	fmt.Fprintln(e.Stderr, "usage: lunafold <command>")
	for _, name := range []string{"daemon", "runner", "status", "mode", "machine", "machines", "run", "jobs", "stop", "start", "sessions", "projects", "ports", "hooks", "hook", "doctor", "keychain", "agent",
		"review", "spaces", "bring-back", "claude", "tray", "sync", "history", "restore", "devices", "setup", "add", "remove", "yes", "open", "version"} {
		if _, sleeps := asleepCommands[name]; e.backgroundOnly() && (name == "claude" || slices.Contains(sessionCommands, name)) || sleeps && !e.sleeping().Awake(asleepCommands[name]) {
			continue
		}
		fmt.Fprintf(e.Stderr, "  lunafold %s\n", usageWords(e.sleeping(), cmds[name].usage))
	}
	for _, line := range e.toolLines() {
		fmt.Fprintln(e.Stderr, line)
	}
}

func (e *Env) printf(format string, a ...any) { fmt.Fprintf(e.Stdout, format, a...) }

func (e *Env) printJSON(v any) error {
	raw, err := contract.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(e.Stdout, "%s\n", raw)
	return err
}

func (e *Env) paths() config.Paths {
	return config.PathsIn(filepath.FromSlash(e.Home + "/.lunafold"))
}

func (e *Env) client() *control.Client { return control.NewClient(e.paths().Socket) }

func (e *Env) getenv(key string) string {
	for _, kv := range e.Environ {
		if k, v, ok := strings.Cut(kv, "="); ok && (k == key || runtime.GOOS == "windows" && strings.EqualFold(k, key)) {
			return v
		}
	}
	return ""
}

// backgroundOnly is the word of this process's environment on sessions of our own (config.md §3).
func (e *Env) backgroundOnly() bool { return !contract.SessionsOn(e.Environ) }

// bigFiles is its word on the separate way for very large files, which only a test wakes (config.md §3).
func (e *Env) bigFiles() bool { return contract.BigFilesOn(e.Environ) }

// sleeping are the features that this version does not have (launch.md), by this process's environment.
func (e *Env) sleeping() contract.Sleeping { return contract.SleepingIn(e.Environ) }

// loadConfig reads ~/.lunafold/config.json.
func (e *Env) loadConfig() (contract.LaptopConfig, error) {
	p := e.paths().ConfigFile
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		return contract.LaptopConfig{}, errors.New("lunafold is not set up on this laptop: run " + contract.SetupCommand("init"))
	}
	cfg, _, err := config.Load(p)
	if err != nil {
		return cfg, err
	}
	kept, err := keephere.OpenToRead(e.paths().Root) // each command leaves out what the daemon leaves out
	if err != nil {
		return cfg, err
	}
	for i := range cfg.Spaces {
		cfg.Spaces[i].Kept = kept
	}
	return cfg, nil
}

var errNoToken = errors.New("no device token")

// api is a router client authenticated with the laptop's Keychain device token.
func (e *Env) api(ctx context.Context) (*routerapi.Client, contract.LaptopConfig, error) {
	cfg, err := e.loadConfig()
	if err != nil {
		return nil, cfg, err
	}
	if _, err := e.Secrets.Get(ctx, contract.KeychainDeviceToken); errors.Is(err, contract.ErrSecretNotFound) {
		return nil, cfg, fmt.Errorf("%w in %s: run `%s`", errNoToken, secrets.Where(e.Secrets), contract.SetupCommand(""))
	} else if err != nil {
		return nil, cfg, err
	}
	return e.hubAt(cfg), cfg, nil
}

// hubAt is the router client of api, before anybody looked for the token.
func (e *Env) hubAt(cfg contract.LaptopConfig) *routerapi.Client {
	ua := contract.UserAgent(e.Version, contract.HostOS(), hostArch(), contract.DeviceLaptop)
	return &routerapi.Client{BaseURL: cfg.RouterURL, UserAgent: ua, HTTP: e.HTTPClient, Token: func(ctx context.Context) (string, error) {
		return e.Secrets.Get(ctx, contract.KeychainDeviceToken)
	}}
}

// flags splits --name and --name=value flags from positional arguments.
func flags(args []string, withValue ...string) (map[string]string, []string, error) {
	out, pos := map[string]string{}, []string{}
	takes := map[string]bool{}
	for _, f := range withValue {
		takes[f] = true
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			pos = append(pos, a)
			continue
		}
		name, val, has := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		if !takes[name] && has {
			// A switch is on when present, so --yes=false would mean yes: refuse a value.
			return nil, nil, usageError{"--" + name + " takes no value"}
		}
		if takes[name] && !has {
			if i+1 >= len(args) {
				return nil, nil, usageError{"--" + name + " needs a value"}
			}
			i++
			val = args[i]
		}
		out[name] = val
	}
	return out, pos, nil
}

func onlyFlags(got map[string]string, allowed ...string) error {
	for k := range got {
		ok := false
		for _, a := range allowed {
			ok = ok || a == k
		}
		if !ok {
			return usageError{"unknown flag --" + k}
		}
	}
	return nil
}

func decodeJSON(data []byte, v any) error { return json.Unmarshal(data, v) }
