package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// AcpAdapterSpec is the only accepted agents.claude.acpAdapter value (config.md §1, agents.md §2.1).
const AcpAdapterSpec = "@agentclientprotocol/claude-agent-acp@" + contract.ClaudeAgentAcpVersion

// MaxNeverSyncOverrides bounds spaces[].neverSyncOverrides (config.md §1).
const MaxNeverSyncOverrides = 100

var deviceNameRE = regexp.MustCompile(`^[A-Za-z0-9 _-]{1,32}$`)

// overridableKeys are the defaults marked "O" in config.md §9.
var overridableKeys = []string{"fileSyncDebounceMs", "transcriptSyncDebounceMs", "fullRescanIntervalS", "uploadConcurrency",
	"configDeleteWaitMs"}

// damaged is a config.json that is no JSON, or none of ours: what the decoder says of it is no sentence for a person.
type damaged struct {
	path string
	err  error
}

func (d *damaged) Error() string {
	return "the settings in " + d.path + " are damaged, so Lunafold cannot read them"
}
func (d *damaged) Unwrap() error { return d.err }

// Load reads and validates config.json. Warnings name ignored override keys.
func Load(path string) (contract.LaptopConfig, []string, error) {
	var cfg contract.LaptopConfig
	data, err := ownfile.Read(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil, fmt.Errorf("config: %s not found; run %s", path, contract.SetupCommand("init"))
		}
		return cfg, nil, fmt.Errorf("config: %w", err)
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, nil, &damaged{path, err}
	}
	warnings, err := overrideWarnings(data)
	if err != nil {
		return cfg, nil, err
	}
	if err := Validate(cfg); err != nil {
		return cfg, warnings, err
	}
	return cfg, warnings, nil
}

func overrideWarnings(data []byte) ([]string, error) {
	var raw struct {
		Overrides map[string]json.RawMessage `json:"overrides"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	var out []string
	for k := range raw.Overrides {
		if !slices.Contains(overridableKeys, k) {
			out = append(out, fmt.Sprintf("overrides.%s is not laptop-overridable and is ignored", k))
		}
	}
	slices.Sort(out)
	return out, nil
}

// Validate checks every rule of config.md §1.
func Validate(c contract.LaptopConfig) error {
	var errs []string
	bad := func(format string, a ...any) { errs = append(errs, fmt.Sprintf(format, a...)) }
	if c.Version != 1 {
		bad("version must be 1")
	}
	if err := ValidateRouterURL(c.RouterURL); err != nil {
		bad("routerUrl: %v", err)
	}
	if !hasULID(c.DeploymentID, contract.IDPrefixDeployment) {
		bad("deploymentId must be dep_<ulid>")
	}
	if !hasULID(c.DeviceID, contract.IDPrefixDevice) {
		bad("deviceId must be dev_<ulid>")
	}
	if !deviceNameRE.MatchString(c.DeviceName) {
		bad("deviceName must be 1-32 characters [A-Za-z0-9 _-]")
	}
	if len(c.Spaces) == 0 {
		bad("spaces needs at least one entry")
	}
	for i, s := range c.Spaces {
		if !hasULID(s.SpaceID, contract.IDPrefixSpace) {
			bad("spaces[%d].spaceId must be spc_<ulid>", i)
		}
		if !filepath.IsAbs(s.Path) {
			bad("spaces[%d].path must be absolute", i)
		}
		if n := len([]rune(s.Name)); n < 1 || n > 64 {
			bad("spaces[%d].name must be 1-64 characters", i)
		}
		if len(s.NeverSyncOverrides) > MaxNeverSyncOverrides {
			bad("spaces[%d].neverSyncOverrides has more than %d patterns", i, MaxNeverSyncOverrides)
		}
	}
	cl := c.Agents.Claude
	if cl.AcpAdapter != AcpAdapterSpec {
		bad("agents.claude.acpAdapter must be %s", AcpAdapterSpec)
	}
	if v, ok := cl.Executable.Get(); ok && !filepath.IsAbs(v) {
		bad("agents.claude.executable must be an absolute path")
	}
	if v, ok := cl.ConfigDir.Get(); ok && !filepath.IsAbs(v) {
		bad("agents.claude.configDir must be an absolute path")
	}
	if c.Plan != contract.PlanFree && c.Plan != contract.PlanPaid {
		bad("plan must be free or paid")
	}
	switch c.LogLevel {
	case "", contract.LogDebug, contract.LogInfo, contract.LogWarn, contract.LogError:
	default:
		bad("logLevel must be debug, info, warn or error")
	}
	for i, m := range c.RemoteSessionModes {
		if strings.TrimSpace(m) == "" {
			bad("remoteSessionModes[%d] is empty", i)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("config: invalid: %s", strings.Join(errs, "; "))
	}
	return nil
}

// ValidateRouterURL accepts https://<host> without path or trailing slash. Plain http is accepted
// only for loopback hosts (local router in tests and dev mode).
func ValidateRouterURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return errors.New("must be https://<host>")
	}
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil || strings.HasSuffix(s, "/") {
		return errors.New("must be an origin without path or trailing slash")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if host == "localhost" {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return errors.New("must use https")
}

func hasULID(s, prefix string) bool {
	return strings.HasPrefix(s, prefix) && contract.IsULID(strings.TrimPrefix(s, prefix))
}

// RemoteModes returns remoteSessionModes or the default. The modes of NeverRemoteSessionModes are left out and
// DefaultSessionMode is always on it, with no warning: a list like ["auto"] leaves ["default"] (config.md §1, D-342);
// OwnerModes has the ones the owner's yes opens.
func RemoteModes(c contract.LaptopConfig) []string {
	if len(c.RemoteSessionModes) == 0 {
		return contract.DefaultRemoteSessionModes
	}
	out := []string{contract.DefaultSessionMode}
	for _, m := range c.RemoteSessionModes {
		if !slices.Contains(out, m) && !slices.Contains(contract.NeverRemoteSessionModes, m) {
			out = append(out, m)
		}
	}
	return out
}

// OwnerModes are the modes of OwnerYesModes that this laptop takes once the owner's yes stands: all of them, or with a
// list of its own only the ones the list names, none for an empty one (config.md §1, D-374).
func OwnerModes(c contract.LaptopConfig) []string {
	if c.RemoteSessionModes == nil {
		return contract.OwnerYesModes
	}
	return slices.DeleteFunc(slices.Clone(contract.OwnerYesModes), func(m string) bool { return !slices.Contains(c.RemoteSessionModes, m) })
}

// ClaudeConfigDir returns agents.claude.configDir, else CLAUDE_CONFIG_DIR, else ~/.claude.
func ClaudeConfigDir(c contract.LaptopConfig, home string) string {
	if v, ok := c.Agents.Claude.ConfigDir.Get(); ok {
		return v
	}
	if v := os.Getenv("CLAUDE_CONFIG_DIR"); v != "" {
		return v
	}
	return filepath.Join(home, ".claude")
}

// Save validates c and writes it atomically with mode 0600 inside a 0700 directory.
func Save(path string, c contract.LaptopConfig) error {
	if err := Validate(c); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return WriteFileAtomic(path, append(data, '\n'), 0o600)
}

// Update loads the raw file, applies fn to the typed config and writes it back, keeping unknown
// fields that newer writers (C2) may have added.
func Update(path string, fn func(*contract.LaptopConfig) error) error {
	data, err := ownfile.Read(path)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	var cfg contract.LaptopConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := fn(&cfg); err != nil {
		return err
	}
	if err := Validate(cfg); err != nil {
		return err
	}
	typed, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	var known map[string]json.RawMessage
	if err := json.Unmarshal(typed, &known); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	for _, k := range []string{"logLevel", "hooks", "overrides", "npmTools", "getReady", "remoteSessionModes", "runJobs"} {
		if _, ok := known[k]; !ok {
			delete(raw, k)
		}
	}
	for k, v := range known {
		raw[k] = v
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(raw); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return WriteFileAtomic(path, buf.Bytes(), 0o600)
}

// WriteFileAtomic writes data to a temp file in the same directory, syncs and renames it.
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return fmt.Errorf("config: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("config: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("config: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := ownfile.Replace(tmp, path); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}
