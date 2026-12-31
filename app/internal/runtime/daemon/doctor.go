package daemon

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/agents/manager"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// nodeMinVersion is the Node.js the ACP adapter needs (agents.md §4.6).
const nodeMinVersion = "22.19.0"

// doctorStepTimeout bounds each external probe.
const doctorStepTimeout = 10 * time.Second

// adapterFix: setup installs the pinned adapter on the laptop (agents.md §2.1, D-111); `lunafold setup --adapter`
// (`init --adapter`) runs only that step. A daemon of this version needs no restart: it looks for the adapter at each
// session start.
const adapterFix = "run lunafold setup --adapter: it installs only @agentclientprotocol/claude-agent-acp@" + contract.ClaudeAgentAcpVersion + " with npm, without the rest of setup"

// DoctorProbes run external programs for `lunafold doctor`; tests replace them.
type DoctorProbes struct {
	// Command runs name with args and returns its stdout (node --version).
	Command func(ctx context.Context, name string, args ...string) (string, error)
}

// DoctorInput is what the checks look at; the daemon fills it from its state and the CLI from
// disk when the daemon is down.
type DoctorInput struct {
	// BackgroundOnly: no sessions of our own (config.md §3): nothing that only those need is looked at.
	BackgroundOnly bool
	// Sleeping are the features that this version does not have (launch.md): nothing of them is looked at.
	Sleeping   contract.Sleeping
	ConfigErr  error
	ConfigWarn []string
	Secrets    contract.SecretStore
	// Adapter is nil when it could not be built (the error is AdapterErr).
	Adapter    contract.AgentAdapter
	AdapterErr error
	Probes     DoctorProbes
	DaemonUp   bool
	// RouterErr is nil when the router is reachable with the Lunafold User-Agent.
	RouterErr error
	// Machine is why this computer has no place in the workspace (NoPlace); "" when it has one.
	Machine string
	// SpaceFS says why linked folders are not synced: they are on a refused file system (D-190).
	SpaceFS []string
	// SpaceWarn are the warnings about folders that are synced (D-426).
	SpaceWarn []SpaceWarning
	// Power is why Windows gives this PC no notices of sleep (D-429); "" when it does, and elsewhere.
	Power string
	// PC is what only a Windows PC is asked; nil elsewhere, and while the daemon is down.
	PC *PCFacts
	// GPUs are the graphics cards of the servers, as they say it (machine.md §7.11).
	GPUs []*contract.GPUReport
	// Agents are the folders of the agents that the owner added.
	Agents manager.Folders
}

// Doctor runs the checks of agents.md §4.6 plus config, Keychain, daemon and router.
func Doctor(ctx context.Context, in DoctorInput) []contract.DoctorCheck {
	var out []contract.DoctorCheck
	add := func(id string, ok bool, sev, msg, fix string) {
		c := contract.DoctorCheck{ID: id, OK: ok, Severity: sev, Message: msg}
		if fix != "" {
			c.Fix = &fix
		}
		out = append(out, c)
	}
	if in.ConfigErr != nil {
		add("config", false, "error", "Lunafold's settings cannot be used: "+in.ConfigErr.Error(), contract.SetupCommand(""))
	} else {
		add("config", true, "info", "Lunafold's settings are in order", "")
	}
	for _, w := range in.ConfigWarn {
		add("config.overrides", false, "warn", w, "")
	}
	if in.Machine != "" {
		add("machine", false, "error", in.Machine, "")
	}
	for _, msg := range in.SpaceFS {
		add("space_fs", false, "error", msg, "")
	}
	for _, w := range in.SpaceWarn {
		add("space_fs", false, "warn", w.Message, w.Fix)
	}
	file, private := in.Secrets.(secrets.FileStore)
	private = private && file.Private
	place := secrets.Where(in.Secrets)
	named := private || place == secrets.CredentialManager // a Mac's texts name the Keychain's item
	var exposed *secrets.ExposedError
	switch _, err := in.Secrets.Get(ctx, contract.KeychainDeviceToken); {
	case errors.As(err, &exposed):
		// D-189: a token another user could open counts as leaked; a chmod does not undo a copy.
		add("keychain", false, "error", exposed.What(), exposed.WayOut())
	case errors.Is(err, secrets.ErrNoCredentials):
		add("keychain", false, "warn", err.Error(), "")
	case errors.Is(err, contract.ErrSecretNotFound):
		add("keychain", false, "error", "the key of this computer is not in "+place+" any more", contract.SetupCommand(""))
	case err != nil && !named:
		add("keychain", false, "error", "the Keychain does not give Lunafold the key of this computer. It is locked, or this window came over SSH", "unlock it on the Mac itself, then try again")
	case err != nil:
		add("keychain", false, "error", "the key of this computer cannot be read in "+place+": "+err.Error(), "")
	case private:
		add("keychain", true, "info", "the key of this computer is in "+place+", and only you can read it", "")
	case named:
		add("keychain", true, "info", "the key of this computer is in "+place, "")
	default:
		add("keychain", true, "info", "the key of this computer is in the Keychain", "")
	}
	if in.Sleeping.Awake(contract.FeatureAgentState) {
		out = append(out, agentChecks(ctx, in)...)
	}
	if _, own := in.Adapter.(doctorChecker); own || in.BackgroundOnly {
		// The adapter checked Node.js itself, or nothing here needs it.
	} else if v, err := runProbe(ctx, in.Probes, "node", "--version"); err != nil {
		add("node", false, "error", "node not found: the ACP adapter needs Node.js ≥ "+nodeMinVersion, "install Node.js "+nodeMinVersion+" or later")
	} else if !versionAtLeast(v, nodeMinVersion) {
		add("node", false, "error", "node "+firstField(v)+" is older than "+nodeMinVersion, "install Node.js "+nodeMinVersion+" or later")
	} else {
		add("node", true, "info", "node "+firstField(v), "")
	}
	if in.Agents.State != "" && !in.BackgroundOnly {
		for _, a := range manager.Standings(in.Agents.State) {
			switch {
			case a.Problem == contract.ProblemOwnFileWrong: // below, with what is wrong
			case a.State == contract.AgentReady || a.State == contract.AgentInstalling:
				add("agent."+a.Kind, true, "info", a.Name+": "+a.String(), "")
			case a.State == contract.AgentNeedsSignIn:
				add("agent."+a.Kind, false, "warn", a.Name+" needs a sign-in", "lunafold agent login "+a.Kind)
			default:
				add("agent."+a.Kind, false, "warn", a.Name+": "+a.String(), "")
			}
		}
		for _, p := range manager.OwnFileProblems(in.Agents) {
			add("agent_file", false, "warn", p.File+": "+p.Err.Error(), "")
		}
	}
	if in.DaemonUp {
		add("daemon", true, "info", "Lunafold runs on this computer", "")
	} else {
		add("daemon", false, "error", "Lunafold does not run on this computer", "lunafold daemon start")
	}
	if in.Power != "" {
		add("power", false, "error", in.Power, "run lunafold daemon stop, then lunafold daemon start")
	}
	out = append(out, in.PC.checks()...)
	now := time.Now()
	if rests, day := restsLine(in.RouterErr, now); rests != "" {
		severity := "warn"
		if day {
			rests += " There is nothing to do."
		} else if hubGone(in.RouterErr) {
			severity = "error"
		}
		add("router", false, severity, rests, "")
	} else if clockWrong(in.RouterErr, now) {
		add("router", false, "error", "this computer's clock looks wrong, so its secure connection to the hub fails", "set the clock")
	} else if in.RouterErr != nil {
		msg, fix := noHub(in.RouterErr)
		add("router", false, "error", msg, fix)
	} else {
		add("router", true, "info", "your hub answers", "")
	}
	for _, g := range in.GPUs {
		if g = contract.TakeGPU(g); g == nil {
			continue
		}
		wrong := g.State == contract.GPURestart || g.State == contract.GPUUnavailable
		add("gpu", !wrong, map[bool]string{true: "warn", false: "info"}[wrong], g.Line, "")
	}
	return out
}

// noHub says why the hub was not reached, and what to do.
func noHub(err error) (msg, fix string) {
	if _, bad := errors.AsType[*tls.CertificateVerificationError](err); bad {
		return "something between this computer and your hub breaks the secure connection, such as the network of a company", "try another network"
	}
	if routerapi.Unreachable(err) || errors.Is(err, context.DeadlineExceeded) || contract.IsCode(err, contract.CodeUnavailable) {
		return "this computer has no connection to your hub", "check its internet connection, then look again"
	}
	if contract.IsCode(err, contract.CodeUnauthorized) {
		return statustext.TakenOff, ""
	}
	return "your hub was not reached: " + err.Error(), ""
}

func hubGone(err error) bool {
	e, ok := errors.AsType[*contract.Error](err)
	if !ok {
		return false
	}
	body := e.Body()
	return statustext.HubGone(&body)
}

// restsLine says that Cloudflare stopped the hub, or that nobody is at its address any more, when err is that, and whether it is
// for the day: then it goes on by itself.
func restsLine(err error, now time.Time) (line string, day bool) {
	var e *contract.Error
	if !errors.As(err, &e) {
		return "", false
	}
	w, body := statustext.Words{Now: now}, e.Body()
	_, day = w.Rests(&body)
	return w.NoHub(&body), day
}

// clockWrong reports whether err is a certificate of the hub that is not valid yet, or no more, at now. The dates tell: on a
// Mac the system checks the certificate, and Go has no error of its own for each case.
func clockWrong(err error, now time.Time) bool {
	var bad *tls.CertificateVerificationError
	if !errors.As(err, &bad) || len(bad.UnverifiedCertificates) == 0 {
		return false
	}
	c := bad.UnverifiedCertificates[0]
	return now.Before(c.NotBefore) || now.After(c.NotAfter)
}

// stoppedForTheDay is the error of a folder, or of an agent's files, that the connected hub refused for the used-up day.
func stoppedForTheDay(st contract.DaemonStatus, w statustext.Words) error {
	var all []*contract.ErrorBody
	for _, s := range st.Spaces {
		all = append(all, s.LastError)
	}
	for _, s := range st.AgentFiles {
		all = append(all, s.LastError)
	}
	for _, e := range all {
		if _, rests := w.Rests(e); rests {
			return contract.ErrorFromBody(*e, 0)
		}
	}
	return nil
}

// doctorChecker is an adapter that answers its part of `lunafold doctor` itself (A2's
// DoctorChecks, agents.md §4.6: hooks, claude, claude-agent-acp, Node.js, npm globals).
type doctorChecker interface {
	DoctorChecks(ctx context.Context) []contract.DoctorCheck
}

func agentChecks(ctx context.Context, in DoctorInput) []contract.DoctorCheck {
	var out []contract.DoctorCheck
	add := func(id string, ok bool, sev, msg, fix string) {
		c := contract.DoctorCheck{ID: id, OK: ok, Severity: sev, Message: msg}
		if fix != "" {
			c.Fix = &fix
		}
		out = append(out, c)
	}
	if in.Adapter == nil {
		msg := "the Claude adapter is unavailable"
		if in.AdapterErr != nil {
			msg += ": " + in.AdapterErr.Error()
		}
		add("claude", false, "error", msg, "install Claude Code")
		return out
	}
	if dc, ok := in.Adapter.(doctorChecker); ok {
		dctx, cancel := context.WithTimeout(ctx, doctorStepTimeout)
		out = append(out, dc.DoctorChecks(dctx)...)
		cancel()
		if in.BackgroundOnly {
			return out
		}
		actx, cancel := context.WithTimeout(ctx, doctorStepTimeout)
		st, err := in.Adapter.AuthStatus(actx)
		cancel()
		switch {
		case err == nil && st.OK:
			add("agent_auth", true, "info", "Claude is signed in", "")
		case err == nil:
			add("agent_auth", false, "warn", "Claude is not signed in or its login failed", "run claude and sign in")
		}
		return out
	}
	if h := in.Adapter.Hooks(); h != nil {
		hctx, cancel := context.WithTimeout(ctx, doctorStepTimeout)
		checks, err := h.Check(hctx)
		cancel()
		if err != nil {
			add("hooks", false, "error", "hook check failed: "+err.Error(), "lunafold hooks install")
		}
		out = append(out, checks...)
	}
	if in.BackgroundOnly {
		return out
	}
	actx, cancel := context.WithTimeout(ctx, doctorStepTimeout)
	st, err := in.Adapter.AuthStatus(actx)
	cancel()
	switch {
	case err != nil || st.CLIVersion == nil:
		add("claude", false, "error", "claude not found", "install Claude Code "+contract.ClaudeCodeMinVersion+" or later")
	case !versionAtLeast(*st.CLIVersion, contract.ClaudeCodeMinVersion):
		add("claude", false, "error", "claude "+*st.CLIVersion+" is older than "+contract.ClaudeCodeMinVersion, "update Claude Code")
	default:
		add("claude", true, "info", "claude "+*st.CLIVersion, "")
	}
	if err == nil {
		switch {
		case st.AdapterVersion == nil:
			add("adapter", false, "error", "the ACP adapter is not installed", adapterFix)
		case firstField(*st.AdapterVersion) != contract.ClaudeAgentAcpVersion:
			add("adapter", false, "warn", "the ACP adapter is "+*st.AdapterVersion+", not the pinned "+contract.ClaudeAgentAcpVersion, adapterFix)
		default:
			add("adapter", true, "info", "ACP adapter "+contract.ClaudeAgentAcpVersion, "")
		}
		if st.OK {
			add("agent_auth", true, "info", "Claude is signed in", "")
		} else {
			add("agent_auth", false, "warn", "Claude is not signed in or its login failed", "run claude and sign in")
		}
	}
	return out
}

func runProbe(ctx context.Context, p DoctorProbes, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, doctorStepTimeout)
	defer cancel()
	if p.Command != nil {
		return p.Command(ctx, name, args...)
	}
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		var ee *exec.Error
		if errors.As(err, &ee) {
			return "", ee
		}
		return "", err
	}
	return string(out), nil
}

func firstField(s string) string {
	f := strings.Fields(s)
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

// versionAtLeast compares "v22.22.0", "2.1.347 (Claude Code)" and similar against min.
func versionAtLeast(have, min string) bool {
	v := strings.TrimPrefix(firstField(have), "v")
	if !semver.IsValid("v" + v) {
		return false
	}
	return semver.Compare("v"+v, "v"+min) >= 0
}

// doctor runs the checks with the daemon's own state.
func (d *Daemon) doctor(ctx context.Context) []contract.DoctorCheck {
	in := DoctorInput{BackgroundOnly: d.opts.BackgroundOnly, Sleeping: d.opts.Sleeping, ConfigWarn: d.warn, Secrets: d.opts.Secrets, Adapter: d.Node.Adapter, Probes: d.opts.Doctor, DaemonUp: true,
		SpaceFS: d.refusals(), SpaceWarn: SpaceWarnings(d.spaces(), d.longestPath(ctx)), Power: d.powerFault, PC: d.pcFacts(ctx),
		Agents: manager.OnComputer(d.opts.Paths.Root, d.opts.Paths.StateDir)}
	if d.Node.WS.State() != contract.ConnReady {
		pctx, cancel := context.WithTimeout(ctx, doctorStepTimeout)
		_, err := d.Node.API.GetMode(pctx)
		cancel()
		in.RouterErr = err
		if last := d.Node.WS.Status().LastError; err != nil && statustext.HubGone(last) { // only the connection knows since when
			in.RouterErr = contract.ErrorFromBody(*last, 0)
		}
	} else {
		in.RouterErr = stoppedForTheDay(d.Node.Status(), statustext.Words{Now: time.Now()})
	}
	st := d.Node.Status()
	var stopped *contract.ErrorBody
	if st.Router.Stopped {
		stopped = cmp.Or(st.Router.LastError, &contract.ErrorBody{Code: contract.CodeUnauthorized})
	}
	in.Machine = NoPlace(d.book, stopped)
	for _, s := range st.Spaces {
		if s.State == contract.SyncPausedRootMissing {
			in.SpaceFS = append(in.SpaceFS, statustext.Words{Now: time.Now(), Home: filepath.Dir(d.opts.Paths.Root)}.NoFolder(s))
		}
	}
	sctx, cancel := context.WithTimeout(ctx, doctorStepTimeout)
	defer cancel()
	for _, dev := range d.Node.Devices(sctx) {
		if dev.RevokedAt == nil {
			in.GPUs = append(in.GPUs, dev.GPU)
		}
	}
	if !d.opts.Sleeping.Awake(contract.FeaturePower) {
		return Doctor(ctx, in)
	}
	return append(Doctor(ctx, in), d.servers.checks(ctx)...)
}

func (d *Daemon) clockNow() time.Time {
	if d.opts.Clock != nil {
		return d.opts.Clock.Now()
	}
	return time.Now()
}
