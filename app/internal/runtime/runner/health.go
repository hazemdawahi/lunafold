package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// Runner states in health.json (machine.md §1.8).
const (
	StateStarting = "starting"
	StateReady    = "ready"
	StateDraining = "draining"
	StateError    = "error"
)

// Health is /data/state/health.json.
type Health struct {
	TS              int64  `json:"ts"`
	State           string `json:"state"`
	RouterConnected bool   `json:"routerConnected"`
	Leases          int    `json:"leases"`
	Version         string `json:"version"`
	// AgentHome is the home the agents run in: the next start (machine.md §1.3) and the agent's sign-in read it.
	AgentHome string `json:"agentHome,omitempty"`
	// Quiet: nothing of an agent is under way, so root may make the container again (machine.md §7.9).
	Quiet bool `json:"quiet,omitempty"`
	// Sync is what `lunafold runner health` says of the folder; nil before anything runs.
	Sync *contract.RunnerSync `json:"sync,omitempty"`
}

// HealthInterval is runnerHealthIntervalMs.
const HealthInterval = time.Duration(contract.RunnerHealthIntervalMs) * time.Millisecond

// healthMaxAge is how old a health.json of a running runner can get.
const healthMaxAge = 3 * HealthInterval

func (h Health) age(now time.Time) time.Duration { return now.Sub(time.UnixMilli(h.TS)) }

func readHealth(path string) (Health, error) {
	var h Health
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &h)
	}
	return h, err
}

// healthFile rewrites health.json; state changes are written at once. A write takes the state under mu and holds mu
// until the file is renamed, so a health loop write that probed before a state change still writes the new state: the
// file always ends with the latest one. probe runs before mu (it takes the runner's, the socket's and the leases'
// locks), so set never waits for another write's probe.
type healthFile struct {
	path    string
	open    string // StatusFile, "": none
	version string
	clock   contract.Clock
	probe   func() (connected bool, leases int, agentHome string)
	quiet   func() bool // as probe; nil: never
	sync    func() *contract.RunnerSync

	mu    sync.Mutex // state, and the file
	state string
}

func (h *healthFile) set(state string) {
	h.mu.Lock()
	h.state = state
	h.mu.Unlock()
	h.write()
}

// writeStarting is the health file of a server before anything runs: connected once the hub answers that it waits for the
// owner's yes. What the run before was says nothing about this one, but its agents' home stays, for initLayout.
func writeStarting(path, version string, now time.Time, connected bool) {
	last, _ := readHealth(path)
	data, _ := json.Marshal(Health{TS: now.UnixMilli(), State: StateStarting, RouterConnected: connected, Version: version, AgentHome: last.AgentHome})
	_ = config.WriteFileAtomic(path, data, 0o600)
}

func (h *healthFile) write() {
	connected, leases, home := h.probe()
	quiet := h.quiet != nil && h.quiet()
	var sync *contract.RunnerSync
	if h.sync != nil {
		sync = h.sync()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	data, _ := json.Marshal(Health{TS: h.clock.Now().UnixMilli(), State: h.state, RouterConnected: connected, Leases: leases, Version: h.version, AgentHome: home,
		Quiet: quiet && h.state == StateReady, Sync: sync})
	_ = config.WriteFileAtomic(h.path, data, 0o600)
	if h.open != "" {
		data, _ = json.Marshal(Health{TS: h.clock.Now().UnixMilli(), RouterConnected: connected, AgentHome: home, Sync: sync})
		_ = config.WriteFileAtomic(h.open, data, 0o644)
	}
}

// StatusFile is what a command on the server may read of its health, in the runner's folder data (machine.md §1.8).
func StatusFile(data string) string { return filepath.Join(data, "status.json") }

// StatusNow is what the runner at path said of its sync within 3 intervals, as a computer's daemon says it; false: nothing.
func StatusNow(path string, now time.Time) (contract.DaemonStatus, string, bool) {
	h, err := readHealth(path)
	if err != nil || h.Sync == nil || h.age(now) > healthMaxAge {
		return contract.DaemonStatus{}, "", false
	}
	return contract.DaemonStatus{Router: contract.DaemonRouterStatus{Connected: h.RouterConnected}, Spaces: h.Sync.Spaces, Guards: h.Sync.Guards,
		Warnings: h.Sync.Warnings, AgentFiles: h.Sync.AgentFiles, Unsigned: h.Sync.Unsigned}, h.AgentHome, true
}

// CheckHealth is `lunafold runner health`: nil when ts is within 3 intervals and the router is
// connected.
func CheckHealth(path string, now time.Time) error {
	h, err := readHealth(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("unhealthy: no health file")
	case err != nil:
		return fmt.Errorf("unhealthy: %w", err)
	}
	age := h.age(now)
	if age > healthMaxAge {
		return fmt.Errorf("unhealthy: health file is %s old", age.Round(time.Second))
	}
	if !h.RouterConnected {
		return fmt.Errorf("unhealthy: router not connected (state %s)", h.State)
	}
	return nil
}

// CheckQuiet is `lunafold runner quiet`: nil when the runner said within 3 intervals that nothing of an agent is under way.
// What is not known is not quiet.
func CheckQuiet(path string, now time.Time) error {
	h, err := readHealth(path)
	switch {
	case err != nil:
		return errors.New("not known: no health file")
	case h.age(now) > healthMaxAge:
		return errors.New("not known: the health file is old")
	case !h.Quiet:
		return errors.New("an agent works here")
	}
	return nil
}
