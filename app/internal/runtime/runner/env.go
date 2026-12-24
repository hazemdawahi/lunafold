// Package runner is `lunafold runner` on the cloud machine: environment, enrollment, path modes,
// Claude Code version alignment, health file, idle exit and SIGTERM (machine.md §1.2–§1.8).
package runner

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// Environment variable names (machine.md §1.4).
const (
	EnvRouterURL       = "LUNAFOLD_ROUTER_URL"
	EnvMachineToken    = "LUNAFOLD_MACHINE_TOKEN"
	EnvEnrollCode      = "LUNAFOLD_ENROLL_CODE"
	EnvOAuthToken      = "CLAUDE_CODE_OAUTH_TOKEN"
	EnvAPIKey          = "ANTHROPIC_API_KEY"
	EnvCredentialSetAt = "LUNAFOLD_AGENT_CREDENTIAL_SET_AT"
	EnvProvider        = "LUNAFOLD_PROVIDER"
	EnvIdleExit        = "LUNAFOLD_IDLE_EXIT"
	EnvData            = "LUNAFOLD_DATA"
	EnvPathMode        = "LUNAFOLD_PATH_MODE"
	EnvLogLevel        = "LUNAFOLD_LOG_LEVEL"
	EnvHostName        = "LUNAFOLD_HOST_NAME"
	EnvTestAgent       = "LUNAFOLD_ACP_AGENT_COMMAND"
	EnvHostFacts       = "LUNAFOLD_HOST_FACTS"
	EnvHostPowerOff    = "LUNAFOLD_HOST_POWEROFF"
	EnvHostRestart     = "LUNAFOLD_HOST_RESTART"
)

// Env is the parsed machine environment. Secrets are never logged.
type Env struct {
	RouterURL    string
	MachineToken string
	EnrollCode   string
	// HostName is the server's own name, for the hub (machine.md §1.4).
	HostName string
	// Credential is the one agent credential (OAuth token preferred); nil when none is set.
	Credential      *contract.AgentCredential
	CredentialWarns []contract.WarningCode
	CredentialSetAt *int64
	Provider        string
	IdleExit        time.Duration
	Data            string
	PathMode        *contract.PathMode
	LogLevel        slog.Level
	// Fly are FLY_APP_NAME, FLY_MACHINE_ID and FLY_REGION (logged only).
	Fly map[string]string
	// Host are the lines of the installation about the server itself, unread (hoststop.Facts, power.md §1).
	Host map[string]string
	// TestAgentCommand is LUNAFOLD_ACP_AGENT_COMMAND (tests only, honoured by the adapter).
	TestAgentCommand []string
	// Home is $HOME (the local provider's rewrite HOME).
	Home string
	// TmpDir is an absolute $CLAUDE_CODE_TMPDIR (the local provider's agent temp dir), else "".
	TmpDir string
}

// ParseEnv reads and validates env (KEY=value pairs).
func ParseEnv(env []string) (Env, error) {
	m := map[string]string{}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	e := Env{RouterURL: strings.TrimRight(m[EnvRouterURL], "/"), MachineToken: m[EnvMachineToken], EnrollCode: m[EnvEnrollCode], HostName: m[EnvHostName],
		Provider: m[EnvProvider], Data: m[EnvData], Fly: map[string]string{}, Host: map[string]string{}}
	if e.RouterURL == "" {
		return Env{}, missing(EnvRouterURL)
	}
	if err := config.ValidateRouterURL(e.RouterURL); err != nil {
		return Env{}, fmt.Errorf("runner: %s: %w", EnvRouterURL, err)
	}
	if e.MachineToken != "" && !strings.HasPrefix(e.MachineToken, contract.TokenPrefixDevice) {
		return Env{}, fmt.Errorf("runner: %s must be a device token (lfd_…)", EnvMachineToken)
	}
	if e.EnrollCode != "" && !strings.HasPrefix(e.EnrollCode, contract.TokenPrefixEnrollmentCode) {
		return Env{}, fmt.Errorf("runner: %s must be an enrollment code (lfe_…)", EnvEnrollCode)
	}
	switch e.Provider {
	case "fly", "own", "local":
	case "":
		return Env{}, missing(EnvProvider)
	default:
		return Env{}, fmt.Errorf("runner: %s must be fly, own or local", EnvProvider)
	}
	idle, ok := m[EnvIdleExit]
	if !ok || idle == "" {
		return Env{}, missing(EnvIdleExit)
	}
	secs, err := strconv.ParseInt(idle, 10, 64)
	if err != nil || secs < 0 {
		return Env{}, fmt.Errorf("runner: %s must be a number of seconds (0 = never)", EnvIdleExit)
	}
	e.IdleExit = time.Duration(secs) * time.Second
	if e.Data == "" {
		e.Data = "/data"
	}
	if !filepath.IsAbs(e.Data) {
		return Env{}, fmt.Errorf("runner: %s must be an absolute path", EnvData)
	}
	e.Data = filepath.Clean(e.Data)
	if pm := m[EnvPathMode]; pm != "" {
		mode := contract.PathMode(pm)
		if mode != contract.PathModeMirror && mode != contract.PathModeRewrite {
			return Env{}, fmt.Errorf("runner: %s must be mirror or rewrite", EnvPathMode)
		}
		e.PathMode = &mode
	}
	if e.LogLevel, err = parseLevel(m[EnvLogLevel]); err != nil {
		return Env{}, err
	}
	e.Credential, e.CredentialWarns = credential(m[EnvOAuthToken], m[EnvAPIKey])
	if v := m[EnvCredentialSetAt]; v != "" {
		at, err := strconv.ParseInt(v, 10, 64)
		if err != nil || at <= 0 {
			return Env{}, fmt.Errorf("runner: %s must be epoch milliseconds", EnvCredentialSetAt)
		}
		e.CredentialSetAt = &at
	}
	if e.Provider == "local" {
		if e.Home = m["HOME"]; !filepath.IsAbs(e.Home) {
			return Env{}, fmt.Errorf("runner: the local provider needs an absolute HOME")
		}
		if t := m["CLAUDE_CODE_TMPDIR"]; filepath.IsAbs(t) {
			e.TmpDir = filepath.Clean(t)
		}
	}
	for _, k := range []string{"FLY_APP_NAME", "FLY_MACHINE_ID", "FLY_REGION"} {
		if v := m[k]; v != "" {
			e.Fly[k] = v
		}
	}
	for _, k := range []string{EnvHostFacts, EnvHostPowerOff, EnvHostRestart} {
		if v := m[k]; v != "" {
			e.Host[k] = v
		}
	}
	if raw := m[EnvTestAgent]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &e.TestAgentCommand); err != nil || len(e.TestAgentCommand) == 0 || e.TestAgentCommand[0] == "" {
			return Env{}, fmt.Errorf("runner: %s must be a non-empty JSON array of strings", EnvTestAgent)
		}
	}
	return e, nil
}

func missing(name string) error { return fmt.Errorf("runner: %s is required", name) }

func parseLevel(s string) (slog.Level, error) {
	switch s {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("runner: %s must be debug, info, warn or error", EnvLogLevel)
}

// credential keeps exactly one agent credential: with both set, the OAuth token wins and
// multiple_credentials is reported (agents.md §2.2).
func credential(oauth, apiKey string) (*contract.AgentCredential, []contract.WarningCode) {
	switch {
	case oauth != "" && apiKey != "":
		return &contract.AgentCredential{Kind: contract.AuthSubscription, Value: oauth}, []contract.WarningCode{contract.WarnMultipleCredentials}
	case oauth != "":
		return &contract.AgentCredential{Kind: contract.AuthSubscription, Value: oauth}, nil
	case apiKey != "":
		return &contract.AgentCredential{Kind: contract.AuthAPIKey, Value: apiKey}, nil
	}
	return nil, nil
}
