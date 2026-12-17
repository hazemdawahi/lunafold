package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// defaultFlyAPI is the Fly Machines API (research fly.md §1.1).
const defaultFlyAPI = "https://api.machines.dev"

var flyNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)

// Agent credential variables (machine.md §1.4).
const (
	envOAuthToken = "CLAUDE_CODE_OAUTH_TOKEN"
	envAPIKey     = "ANTHROPIC_API_KEY"
	envSetAt      = "LUNAFOLD_AGENT_CREDENTIAL_SET_AT"
)

// runAgent is `lunafold agent auth set` (auth.md §11, machine.md §3.1): the credential goes
// straight into the Fly app's secrets with a one-hour Fly token that is used once and never
// stored; it never passes through the router. A running machine is updated only with --now
// (the update restarts it).
func runAgent(ctx context.Context, e *Env, args []string) error {
	if len(args) < 2 || args[0] != "auth" || args[1] != "set" {
		return usageError{"expected: agent auth set"}
	}
	f, pos, err := flags(args[2:], "app", "machine", "ssh", "dir")
	if err != nil {
		return err
	}
	if err := onlyFlags(f, "app", "machine", "mint", "now", "ssh", "dir"); err != nil {
		return err
	}
	if len(pos) != 0 {
		return usageError{"unexpected arguments"}
	}
	_, own := f["ssh"]
	_, mint := f["mint"]
	_, dir := f["dir"]
	app, machine := f["app"], f["machine"]
	switch {
	case own && (app != "" || machine != "" || mint):
		return usageError{"--ssh (own machine) cannot be combined with --app, --machine or --mint (Fly)"}
	case !own && dir:
		return usageError{"--dir goes with --ssh"}
	case !own && (!flyNameRE.MatchString(app) || !flyNameRE.MatchString(machine)):
		return usageError{"--app and --machine name the Fly app and machine (see `fly machines list`); --ssh <host> for an own machine"}
	}
	cred, err := e.secret("Claude credential (from `claude setup-token`, or an API key): ")
	if err != nil {
		return err
	}
	name, other, err := credentialVar(cred)
	if err != nil {
		return err
	}
	if own {
		return runAgentOwn(ctx, e, f, cred, name)
	}
	token, err := e.flyToken(ctx, app, f)
	if err != nil {
		return err
	}
	fly := flyClient{base: e.FlyAPI, token: token, http: e.HTTPClient}
	if fly.base == "" {
		fly.base = defaultFlyAPI
	}
	setAt := strconv.FormatInt(e.Now().UnixMilli(), 10)
	version, err := fly.setSecrets(ctx, app, map[string]*string{name: &cred, other: nil, envSetAt: &setAt})
	if err != nil {
		return err
	}
	m, err := fly.machine(ctx, app, machine)
	if err != nil {
		return err
	}
	_, now := f["now"]
	if m.State == "started" && !now {
		e.printf("credential stored in the Fly app's secrets (version %d).\n", version)
		e.printf("the machine is running; run again with --now to restart it with the new credential now\n")
		return nil
	}
	if err := fly.update(ctx, app, machine, m, version, m.State != "started"); err != nil {
		return err
	}
	e.printf("agent credential set; the machine uses it from its next start (secrets version %d)\n", version)
	return nil
}

// credentialVar maps a credential to its variable and the one it replaces (exactly one is set).
func credentialVar(v string) (name, other string, err error) {
	switch {
	case strings.HasPrefix(v, "sk-ant-oat"):
		return envOAuthToken, envAPIKey, nil
	case strings.HasPrefix(v, "sk-ant-api"):
		return envAPIKey, envOAuthToken, nil
	}
	return "", "", errors.New("not a Claude credential: expected a `claude setup-token` token (sk-ant-oat…) or an API key (sk-ant-api…)")
}

// flyToken mints a one-hour deploy token with the owner's fly login (--mint) or asks for one.
func (e *Env) flyToken(ctx context.Context, app string, f map[string]string) (string, error) {
	if _, mint := f["mint"]; mint {
		if e.Command == nil {
			return "", errors.New("cannot run fly")
		}
		out, err := e.Command(ctx, "fly", "tokens", "create", "deploy", "-a", app, "--expiry", "1h")
		if err != nil {
			return "", fmt.Errorf("fly tokens create failed (is fly installed and logged in?): %w", err)
		}
		return strings.TrimSpace(out), nil
	}
	tok, err := e.secret("Fly token (`fly tokens create deploy -a " + app + " --expiry 1h`): ")
	if err != nil {
		return "", err
	}
	if tok == "" {
		return "", errors.New("no Fly token")
	}
	return tok, nil
}

type flyClient struct {
	base  string
	token string
	http  *http.Client
}

type flyMachine struct {
	ID      string          `json:"id"`
	State   string          `json:"state"`
	Version string          `json:"version"`
	Config  json.RawMessage `json:"config"`
}

func (f flyClient) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(f.base, "/")+path, rd)
	if err != nil {
		return err
	}
	auth := f.token
	if !strings.HasPrefix(auth, "FlyV1 ") {
		auth = "Bearer " + auth
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", "application/json")
	hc := f.http
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("fly api unreachable: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		var fe struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &fe)
		if len(fe.Error) > 200 {
			fe.Error = fe.Error[:200]
		}
		return fmt.Errorf("fly api %s %s: status %d %s", method, path, resp.StatusCode, fe.Error)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("fly api %s %s: %w", method, path, err)
		}
	}
	return nil
}

// setSecrets is POST /v1/apps/{app}/secrets {values}; null deletes. It returns the secrets version.
func (f flyClient) setSecrets(ctx context.Context, app string, values map[string]*string) (int64, error) {
	var out struct {
		Version json.Number `json:"version"`
	}
	if err := f.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(app)+"/secrets", map[string]any{"values": values}, &out); err != nil {
		return 0, err
	}
	v, err := out.Version.Int64()
	if err != nil {
		return 0, errors.New("fly api: no secrets version in the answer")
	}
	return v, nil
}

func (f flyClient) machine(ctx context.Context, app, id string) (flyMachine, error) {
	var m flyMachine
	err := f.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(app)+"/machines/"+url.PathEscape(id), nil, &m)
	if err == nil && len(m.Config) == 0 {
		err = errors.New("fly api: the machine has no config")
	}
	return m, err
}

// update re-applies the unchanged config with min_secrets_version so the machine sees the new
// secrets (research fly.md §1.7); skipLaunch keeps a stopped machine stopped.
func (f flyClient) update(ctx context.Context, app, id string, m flyMachine, secretsVersion int64, skipLaunch bool) error {
	body := map[string]any{"config": m.Config, "min_secrets_version": secretsVersion, "skip_launch": skipLaunch}
	if m.Version != "" {
		body["current_version"] = m.Version
	}
	return f.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(app)+"/machines/"+url.PathEscape(id), body, nil)
}
