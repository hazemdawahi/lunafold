package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// key is this machine's key for Codex, "" for none. A laptop never has one: codex-acp would store it in the owner's own
// auth.json.
func (a *Adapter) key(ctx context.Context) string {
	if a.o.Role != contract.DeviceMachine || a.o.Keys == nil {
		return ""
	}
	return a.o.Keys(ctx)["OPENAI_API_KEY"]
}

// AuthStatus asks `codex login status` (agents.md §8.8). Its exit status says whether a sign-in is stored, not that it
// works. What it prints is not even read, since that can be a part of a key. Without sessions of our own nobody needs a
// sign-in: then it starts nothing and opens no file.
func (a *Adapter) AuthStatus(ctx context.Context) (contract.AgentAuthStatus, error) {
	if a.o.BackgroundOnly {
		return contract.AgentAuthStatus{}, contract.NewError(contract.CodeNotSupported, "Codex's conversations need no sign-in here")
	}
	st := contract.AgentAuthStatus{Agent: Kind, Kind: contract.AuthNone, Warnings: []contract.WarningCode{}, CheckedAt: a.o.Clock.Now().UnixMilli()}
	if v := contract.CodexAcpVersion; a.adapterInstalled() {
		st.AdapterVersion = &v
	}
	var method string
	if program, err := a.program(); err == nil {
		if v, err := a.version(ctx, program); err == nil {
			st.CLIVersion = &v
		}
		err := a.command(ctx, program, "login", "status").Run()
		var no *exec.ExitError
		switch {
		case err == nil:
			st.OK = true
			st.Kind, method = a.authMode()
		case ctx.Err() != nil:
			return st, ctx.Err()
		case !errors.As(err, &no):
			return st, contract.Errorf(contract.CodeInternal, "codex login status: %v", err)
		}
	}
	if !st.OK && a.key(ctx) != "" {
		st.OK, st.Kind, method = true, contract.AuthAPIKey, "api_key"
	}
	if method != "" {
		st.Method = &method
	}
	if st.Kind == contract.AuthAPIKey {
		st.Warnings = append(st.Warnings, contract.WarnAPIKeyBilling)
	}
	return st, nil
}

func (a *Adapter) authFile() string { return filepath.Join(a.o.CodexHome, "auth.json") }

// authMode is the kind of the sign-in that is stored. One in the system's keychain leaves no file.
func (a *Adapter) authMode() (kind contract.AuthKind, method string) {
	var f struct {
		Mode string          `json:"auth_mode"`
		Key  json.RawMessage `json:"OPENAI_API_KEY"`
	}
	if raw, err := authRead(a.authFile()); err != nil || json.Unmarshal(raw, &f) != nil {
		return contract.AuthOther, ""
	}
	if f.Mode == "" { // as an older Codex wrote it
		if f.Mode = "chatgpt"; !contract.RawIsNull(f.Key) {
			f.Mode = "apikey"
		}
	}
	switch f.Mode {
	case "apikey":
		return contract.AuthAPIKey, "api_key"
	case "chatgpt", "chatgptAuthTokens", "personalAccessToken":
		return contract.AuthSubscription, "chatgpt"
	case "bedrockApiKey", "bedrockAccessKeys":
		return contract.AuthCloudProvider, f.Mode
	case "headers", "agentIdentity":
		return contract.AuthOther, f.Mode
	}
	return contract.AuthOther, "" // on a machine the file is the agent's: any other word could be anything
}

// authRead reads a file of the agent's user, which can be a pipe or a link by now.
func authRead(path string) ([]byte, error) {
	f, err := ownfile.Open(path, syscall.O_NONBLOCK) // Codex may put a new one in its place meanwhile
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, errors.Join(err, errors.New("no regular file"))
	}
	return io.ReadAll(io.LimitReader(f, contract.TrustFileMaxBytes))
}

// authSame reports whether two looks at a path saw the same state of the same file.
func authSame(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// authSecrets are the secrets that auth.json held since this process began.
type authSecrets struct {
	mu   sync.Mutex
	from os.FileInfo // the state of the file that was read last
	all  []string
}

// OwnSecrets are the key and the tokens in auth.json (state.md §15.1), read again when the file has changed. Values that
// were there before stay in the list while this process runs.
func (a *Adapter) OwnSecrets() []string {
	s := &a.secrets
	s.mu.Lock()
	defer s.mu.Unlock()
	if now, err := os.Stat(a.authFile()); err == nil && !authSame(now, s.from) {
		var file any
		if raw, err := authRead(a.authFile()); err == nil && json.Unmarshal(raw, &file) == nil { // else it is being written
			s.from = now
			s.take("", file)
		}
	}
	return slices.Clip(s.all)
}

// authSecret matches the names in auth.json whose values are secrets, also those that a later version may add.
var authSecret = regexp.MustCompile(`(?i)(key|token|secret|identity)$`)

func (s *authSecrets) take(name string, value any) {
	switch v := value.(type) {
	case map[string]any:
		for name, value := range v {
			s.take(name, value)
		}
	case []any:
		for _, value := range v {
			s.take(name, value)
		}
	case string:
		if v != "" && authSecret.MatchString(name) && !slices.Contains(s.all, v) {
			s.all = append(s.all, v)
		}
	}
}
