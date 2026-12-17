package claude

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// CredentialSetAtEnv carries when the machine's agent credential was set (machine.md §1.4).
const CredentialSetAtEnv = "LUNAFOLD_AGENT_CREDENTIAL_SET_AT"

// authKinds maps `claude auth status` authMethod values to AuthKind (agents.md §3.6).
var authKinds = map[string]contract.AuthKind{
	"claude.ai": contract.AuthSubscription, "oauth_token": contract.AuthSubscription,
	"api_key": contract.AuthAPIKey, "api_key_helper": contract.AuthAPIKey,
	"third_party": contract.AuthCloudProvider, "none": contract.AuthNone,
}

// AuthStatus runs `claude auth status --json` (exit 0 = logged in) and `claude --version` with the
// agent's environment and adds the agents.md §3.6 warnings.
func (a *Adapter) AuthStatus(ctx context.Context) (contract.AgentAuthStatus, error) {
	st := contract.AgentAuthStatus{Agent: Kind, Kind: contract.AuthNone, Warnings: []contract.WarningCode{},
		CheckedAt: a.now()}
	if a.opts.Role == contract.DeviceMachine {
		if _, warns := SelectCredential(a.opts.Environ()); len(warns) > 0 {
			st.Warnings = append(st.Warnings, warns...)
		}
		if v := lookupEnv(a.opts.Environ(), CredentialSetAtEnv); v != "" {
			if ms, err := strconv.ParseInt(v, 10, 64); err == nil {
				st.CredentialSetAt = &ms
				if time.Duration(st.CheckedAt-ms)*time.Millisecond > contract.AgentTokenWarnAfterDays*24*time.Hour {
					st.Warnings = append(st.Warnings, contract.WarnAgentTokenExpiring)
				}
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
	env, err := a.AgentEnv(contract.SpawnOptions{Executable: exe})
	if err != nil {
		return st, err
	}
	cmd := exec.CommandContext(ctx, exe, "auth", "status", "--json")
	cmd.Env = env
	out, err := cmd.Output()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		st.OK = true
	case errors.As(err, &exitErr) && exitErr.ExitCode() == 1:
		st.OK = false
	case ctx.Err() != nil:
		return st, ctxErr(ctx)
	default:
		return st, contract.Errorf(contract.CodeInternal, "claude auth status: %v", err)
	}
	var res struct {
		AuthMethod string `json:"authMethod"`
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
	if !st.OK && st.Kind != contract.AuthNone && st.Method == nil {
		st.Kind = contract.AuthNone
	}
	if st.Kind == contract.AuthAPIKey {
		st.Warnings = append(st.Warnings, contract.WarnAPIKeyBilling)
	}
	return st, nil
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
