package daemon

import (
	"context"
	"crypto/tls"
	"errors"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/agents/manager"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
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
	ConfigErr      error
	ConfigWarn     []string
	Secrets        contract.SecretStore
	// Adapter is nil when it could not be built (the error is AdapterErr).
	Adapter    contract.AgentAdapter
	AdapterErr error
	Probes     DoctorProbes
	DaemonUp   bool
	// RouterErr is nil when the router is reachable with the Lunafold User-Agent.
	RouterErr error
	// SpaceFS says why linked folders are not synced: they are on a refused file system (D-190).
	SpaceFS []string
	// ServerKeys are the servers whose key somebody has to look at (values.md §3.3).
	ServerKeys []values.MachineReport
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
		add("config", false, "error", "config.json: "+in.ConfigErr.Error(), "re-run the Lunafold setup")
	} else {
		add("config", true, "info", "config.json is valid", "")
	}
	for _, w := range in.ConfigWarn {
		add("config.overrides", false, "warn", w, "")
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
		add("keychain", false, "error", exposed.Error(), "revoke this device in Lunafold (Devices), then set this computer up again")
	case errors.Is(err, secrets.ErrNoCredentials):
		add("keychain", false, "warn", err.Error(), "")
	case err != nil && named:
		add("keychain", false, "error", "the device token is missing or unreadable in "+place, "lunafold keychain set device-token")
	case err != nil:
		add("keychain", false, "error", "the device-token Keychain item is missing or unreadable", "lunafold keychain set device-token")
	case private:
		add("keychain", true, "info", "the device token is in "+place+", readable only by you", "")
	case named:
		add("keychain", true, "info", "the device token is in "+place, "")
	default:
		add("keychain", true, "info", "the device-token Keychain item is present", "")
	}
	out = append(out, agentChecks(ctx, in)...)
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
		add("daemon", true, "info", "the daemon is running", "")
	} else {
		add("daemon", false, "error", "the daemon is not running", "lunafold daemon start")
	}
	if in.Power != "" {
		add("power", false, "error", in.Power, "run lunafold daemon stop, then lunafold daemon start")
	}
	out = append(out, in.PC.checks()...)
	now := time.Now()
	if rests, day := restsLine(in.RouterErr, now); rests != "" {
		if day {
			rests += " There is nothing to do."
		}
		add("router", false, "warn", rests, "")
	} else if clockWrong(in.RouterErr, now) {
		add("router", false, "error", "this computer's clock looks wrong, so its secure connection to the hub fails", "set the clock")
	} else if in.RouterErr != nil {
		add("router", false, "error", "router unreachable: "+in.RouterErr.Error(), "check the network and routerUrl in ~/.lunafold/config.json")
	} else {
		add("router", true, "info", "the router is reachable", "")
	}
	for _, m := range in.ServerKeys {
		switch m.Key {
		case values.KeyChanged:
			add("server_key", false, "warn", m.Name+" has another key than the one this computer read from it, so no environment values are sealed for it",
				"if you set it up again or gave it a new disk, run lunafold values trust --ssh [user@]host; if not, somebody may be in its place")
		case values.KeyRemoved:
			add("server_key", false, "warn", "your hub said that "+m.Name+" was removed, and lists it again, so no environment values are sealed for it",
				"remove it and connect it again; if you never removed it, somebody may be in your hub")
		case values.KeySigned:
			add("server_key", true, "info", m.Name+" gets environment values because you allowed it on your phone; this computer has not read its key itself",
				"if you do not know this server, remove it; else run lunafold values trust --ssh [user@]host")
		}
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

// restsLine says that Cloudflare stopped the hub, when err is that, and whether it is for the day: then it goes on by itself.
func restsLine(err error, now time.Time) (line string, day bool) {
	var e *contract.Error
	if !errors.As(err, &e) {
		return "", false
	}
	w, body := statustext.Words{Now: now}, e.Body()
	_, day = w.Rests(&body)
	return w.RestsLine(&body), day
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
	in := DoctorInput{BackgroundOnly: d.opts.BackgroundOnly, ConfigWarn: d.warn, Secrets: d.opts.Secrets, Adapter: d.Node.Adapter, Probes: d.opts.Doctor, DaemonUp: true,
		SpaceFS: d.refusals(), SpaceWarn: SpaceWarnings(d.spaces(), d.longestPath(ctx)), Power: d.powerFault, PC: d.pcFacts(ctx),
		Agents: manager.OnComputer(d.opts.Paths.Root, d.opts.Paths.StateDir)}
	if d.Node.WS.State() != contract.ConnReady {
		pctx, cancel := context.WithTimeout(ctx, doctorStepTimeout)
		_, err := d.Node.API.GetMode(pctx)
		cancel()
		in.RouterErr = err
	} else {
		in.RouterErr = stoppedForTheDay(d.Node.Status(), statustext.Words{Now: time.Now()})
	}
	sctx, cancel := context.WithTimeout(ctx, doctorStepTimeout)
	defer cancel()
	in.ServerKeys, _ = d.values.Computer.Doubtful(sctx) // without an answer the check of the router says why
	for _, dev := range d.Node.Devices(sctx) {
		if dev.RevokedAt == nil {
			in.GPUs = append(in.GPUs, dev.GPU)
		}
	}
	return append(Doctor(ctx, in), d.servers.checks(ctx)...)
}

func (d *Daemon) clockNow() time.Time {
	if d.opts.Clock != nil {
		return d.opts.Clock.Now()
	}
	return time.Now()
}
