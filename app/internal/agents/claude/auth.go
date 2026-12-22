package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// CredentialSetAtEnv carries when the machine's agent credential was set (machine.md §1.4).
const CredentialSetAtEnv = "LUNAFOLD_AGENT_CREDENTIAL_SET_AT"

// loginFile holds Claude Code's own login, in the config dir. Lunafold looks at it (lstat) and never opens it.
const loginFile = ".credentials.json"

// ownLogin is the authMethod of a login that Claude Code made itself, with the owner's Claude plan.
const ownLogin = "claude.ai"

// The limits of one check and of one sign-in (config.md §9); tests shorten them.
var (
	authCheckTimeout = time.Duration(contract.AgentAuthCheckTimeoutMs) * time.Millisecond
	loginWait        = time.Duration(contract.AgentLoginWaitMs) * time.Millisecond
)

// authKinds maps `claude auth status` authMethod values to AuthKind (agents.md §3.6).
var authKinds = map[string]contract.AuthKind{
	ownLogin: contract.AuthSubscription, "oauth_token": contract.AuthSubscription,
	"api_key": contract.AuthAPIKey, "api_key_helper": contract.AuthAPIKey,
	"third_party": contract.AuthCloudProvider, "none": contract.AuthNone,
}

// authCheck is one run of `claude auth status`; st and err are set once done is closed.
type authCheck struct {
	key  string // authKey when it started
	done chan struct{}
	st   contract.AgentAuthStatus
	err  error
}

func (c *authCheck) answer() (contract.AgentAuthStatus, error) {
	st := c.st
	st.Warnings = slices.Clone(st.Warnings) // callers append to theirs
	return st, c.err
}

// AuthStatus is what claude says about its sign-in (agents.md §3.6). A check can renew the login, and one that is cut
// short can lose it, so a check never ends with its caller (D-357): a caller whose ctx ends first gets the last
// answer. A machine keeps an answer for agentAuthCheckIntervalMs while authKey stays the same; a laptop asks each
// time.
func (a *Adapter) AuthStatus(ctx context.Context) (contract.AgentAuthStatus, error) {
	for {
		key := a.authKey()
		a.mu.Lock()
		last, run := a.auth, a.authRun
		if last != nil && a.opts.Role == contract.DeviceMachine && last.key == key {
			if age := a.now() - last.st.CheckedAt; age >= 0 && age < contract.AgentAuthCheckIntervalMs {
				a.mu.Unlock()
				return last.answer()
			}
		}
		if run == nil {
			run = &authCheck{key: key, done: make(chan struct{})}
			a.authRun = run
			go a.runCheck(run)
		}
		a.mu.Unlock()
		select {
		case <-run.done:
			if run.key == key {
				return run.answer()
			}
			// It started before the login or the credential changed: ask again.
		case <-ctx.Done():
			if last != nil {
				return last.answer()
			}
			return a.noAuth(), ctxErr(ctx)
		}
	}
}

// authKey is what the answer of a machine's check depends on: the login and claude, both by lstat, and the credential
// in the environment. It is "" on a laptop.
func (a *Adapter) authKey() string {
	if a.opts.Role != contract.DeviceMachine {
		return ""
	}
	env := a.opts.Environ()
	parts := []string{lookupEnv(env, envOAuthToken), lookupEnv(env, envAPIKey), lookupEnv(env, CredentialSetAtEnv)}
	for _, p := range []string{filepath.Join(a.opts.ConfigDir, loginFile), a.opts.Executable} {
		stamp := ""
		if st, err := os.Lstat(p); err == nil {
			stamp = strconv.FormatInt(st.Size(), 10) + "@" + strconv.FormatInt(st.ModTime().UnixNano(), 10)
		}
		parts = append(parts, stamp)
	}
	return strings.Join(parts, "\n")
}

// runCheck runs c for at most agentAuthCheckTimeoutMs and keeps its answer.
func (a *Adapter) runCheck(c *authCheck) {
	ctx, cancel := context.WithTimeout(context.Background(), authCheckTimeout)
	defer cancel()
	c.st, c.err = a.checkAuth(ctx)
	a.mu.Lock()
	a.authRun = nil
	if c.err == nil {
		a.auth = c
	}
	a.mu.Unlock()
	close(c.done)
}

func (a *Adapter) noAuth() contract.AgentAuthStatus {
	return contract.AgentAuthStatus{Agent: Kind, Kind: contract.AuthNone, Warnings: []contract.WarningCode{}, CheckedAt: a.now()}
}

// checkAuth asks claude for its version and its sign-in, with the agent's environment, and adds the agents.md §3.6
// warnings.
func (a *Adapter) checkAuth(ctx context.Context) (contract.AgentAuthStatus, error) {
	st := a.noAuth()
	if a.opts.Role == contract.DeviceMachine {
		env := a.opts.Environ()
		cred, warns := SelectCredential(env)
		st.Warnings = append(st.Warnings, warns...)
		if ms, err := strconv.ParseInt(lookupEnv(env, CredentialSetAtEnv), 10, 64); err == nil && cred != nil {
			st.CredentialSetAt = &ms
			if time.Duration(st.CheckedAt-ms)*time.Millisecond > contract.AgentTokenWarnAfterDays*24*time.Hour {
				st.Warnings = append(st.Warnings, contract.WarnAgentTokenExpiring)
			}
		}
	}
	if a.adapterInstalled() {
		v := contract.ClaudeAgentAcpVersion
		st.AdapterVersion = &v
	}
	exe := a.opts.Executable
	if exe == "" {
		return st, nil
	}
	if v, err := a.CLIVersion(ctx, exe); err == nil {
		st.CLIVersion = &v
		if a.opts.ExpectedCLIVersion != nil {
			if want := a.opts.ExpectedCLIVersion(); want != "" && want != v {
				st.Warnings = append(st.Warnings, contract.WarnClaudeVersionSkew)
			}
		}
	}
	err := a.readAuth(ctx, false, &st)
	return st, err
}

// readAuth fills st with what `claude auth status --json` says (exit 0 = logged in). With own the environment's
// credential does not count: only a login of claude's own does.
func (a *Adapter) readAuth(ctx context.Context, own bool, st *contract.AgentAuthStatus) error {
	cmd, err := a.authCmd(ctx, own, "status", "--json")
	if err != nil {
		return err
	}
	cmd.SysProcAttr.Setsid = true // out of reach of a stop signal to Lunafold's process group and of a terminal's Ctrl-C
	out, err := cmd.Output()
	var exitErr *exec.ExitError
	switch {
	case ctx.Err() != nil: // first: a claude that was asked to stop can exit with 1
		return ctxErr(ctx)
	case err == nil:
		st.OK = true
	case errors.As(err, &exitErr) && exitErr.ExitCode() == 1:
		st.OK = false
	default:
		return contract.Errorf(contract.CodeInternal, "claude auth status: %v", err)
	}
	var res struct {
		AuthMethod     string          `json:"authMethod"`
		LoginExpiresAt json.RawMessage `json:"loginExpiresAt"`
	}
	if json.Unmarshal(out, &res) == nil && res.AuthMethod != "" {
		m := res.AuthMethod
		st.Method = &m
		if k, ok := authKinds[m]; ok {
			st.Kind = k
		} else {
			st.Kind = contract.AuthOther
		}
	} else if st.OK {
		st.Kind = contract.AuthOther
	}
	if st.Kind == contract.AuthAPIKey {
		st.Warnings = append(st.Warnings, contract.WarnAPIKeyBilling)
	}
	st.LoginExpiresAt = loginEnd(res.LoginExpiresAt)
	if a.opts.Role == contract.DeviceMachine && st.LoginExpiresAt != nil &&
		*st.LoginExpiresAt-st.CheckedAt <= contract.AgentLoginWarnBeforeDays*24*time.Hour.Milliseconds() {
		st.Warnings = append(st.Warnings, contract.WarnAgentLoginExpiring)
	}
	return nil
}

// loginEnd reads loginExpiresAt, in ms: RFC 3339 text, or a number, which is seconds below 10^11 and milliseconds from
// there on; nil for anything else.
func loginEnd(raw json.RawMessage) *int64 {
	var text string
	var n float64
	var ms int64
	if json.Unmarshal(raw, &text) == nil {
		if t, err := time.Parse(time.RFC3339, text); err == nil {
			ms = t.UnixMilli()
		}
	} else if json.Unmarshal(raw, &n) == nil && n < 1e15 {
		if n < 1e11 {
			n *= 1000
		}
		ms = int64(n)
	}
	if ms <= 0 {
		return nil
	}
	return &ms
}

// authCmd is `claude auth <args>` as the agent (agents.md §2.2): on a machine as the agent user, in the agents' home.
// With own its environment holds no credential. When ctx ends claude is asked to stop before it is killed, since it
// may be writing its login.
func (a *Adapter) authCmd(ctx context.Context, own bool, args ...string) (*exec.Cmd, error) {
	machine := a.opts.Role == contract.DeviceMachine
	var opts contract.SpawnOptions
	if machine {
		opts.Home = a.opts.Home
	}
	env, err := a.AgentEnv(opts)
	if err != nil {
		return nil, err
	}
	if own {
		env = slices.DeleteFunc(env, func(kv string) bool {
			return strings.HasPrefix(kv, envOAuthToken+"=") || strings.HasPrefix(kv, envAPIKey+"=")
		})
	}
	cmd := exec.CommandContext(ctx, a.opts.Executable, append([]string{"auth"}, args...)...)
	cmd.Env, cmd.SysProcAttr = env, &syscall.SysProcAttr{}
	if machine {
		a.asAgentUser(cmd)
		cmd.Dir = a.opts.Home
		if st, err := os.Stat(cmd.Dir); err != nil || !st.IsDir() {
			cmd.Dir = "/" // the runner makes the home after its first welcome
		}
	}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = machineSetupKillGrace
	return cmd, nil
}

// SignIn runs claude's own sign-in on the caller's terminal (contract.AgentSignIn, agents.md §3.10). Nothing it reads
// or shows is looked at: whether it worked is what `claude auth status` says afterwards.
func (a *Adapter) SignIn(ctx context.Context, ifNeeded bool, stdin io.Reader, stdout, stderr io.Writer) (contract.AgentAuthStatus, error) {
	if ifNeeded {
		if st, err := a.ownStatus(); err == nil {
			return st, nil
		}
	}
	lctx, cancel := context.WithTimeout(ctx, loginWait)
	defer cancel()
	err := a.runAuth(lctx, "login", stdin, stdout, stderr)
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return a.ownStatus()
	case lctx.Err() != nil && ctx.Err() == nil:
		err = contract.Errorf(contract.CodeAgentAuthMissing, "the sign-in was not finished within %d minutes", int(loginWait.Minutes()))
	case lctx.Err() != nil || errors.As(err, &exitErr):
		err = contract.NewError(contract.CodeAgentAuthMissing, "the sign-in was not finished")
	default:
		err = contract.Errorf(contract.CodeAgentStartFailed, "claude did not start: %v", err)
	}
	return a.noAuth(), err
}

// SignOut runs `claude auth logout`, whose own status does not matter: it is done once claude has no login of its own.
func (a *Adapter) SignOut(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) error {
	lctx, cancel := context.WithTimeout(ctx, authCheckTimeout)
	defer cancel()
	_ = a.runAuth(lctx, "logout", stdin, stdout, stderr)
	switch _, err := a.ownStatus(); {
	case err == nil:
		return contract.NewError(contract.CodeInvalidState, "Claude is still signed in")
	case !contract.IsCode(err, contract.CodeAgentAuthMissing):
		return err
	}
	return nil
}

// runAuth runs `claude auth <verb>` on the caller's terminal, in this process's own group: a program outside the
// terminal's foreground group cannot read from it.
func (a *Adapter) runAuth(ctx context.Context, verb string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd, err := a.authCmd(ctx, true, verb)
	if err != nil {
		return err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	return cmd.Run()
}

// ownStatus asks claude about its own login; agent_auth_missing when it has none, or uses something else.
func (a *Adapter) ownStatus() (contract.AgentAuthStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), authCheckTimeout)
	defer cancel()
	st := a.noAuth()
	if err := a.readAuth(ctx, true, &st); err != nil {
		return st, err
	}
	switch {
	case st.OK && st.Method != nil && *st.Method == ownLogin:
		return st, nil
	case st.OK && st.Method != nil:
		return st, contract.Errorf(contract.CodeAgentAuthMissing, "Claude uses another credential there (%s)", *st.Method)
	}
	return st, contract.NewError(contract.CodeAgentAuthMissing, "Claude found no login there")
}

func (a *Adapter) adapterInstalled() bool {
	p := filepath.Join(a.opts.AdapterPrefix, "node_modules", "@agentclientprotocol", "claude-agent-acp", "package.json")
	data, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	var pkg struct {
		Version string `json:"version"`
	}
	return json.Unmarshal(data, &pkg) == nil && strings.TrimSpace(pkg.Version) == contract.ClaudeAgentAcpVersion
}
