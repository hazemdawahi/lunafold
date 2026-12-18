package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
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
}

// HealthInterval is runnerHealthIntervalMs.
const HealthInterval = time.Duration(contract.RunnerHealthIntervalMs) * time.Millisecond

// healthFile rewrites health.json; state changes are written at once. A write takes the state under mu and holds mu
// until the file is renamed, so a health loop write that probed before a state change still writes the new state: the
// file always ends with the latest one. probe runs before mu (it takes the runner's, the socket's and the leases'
// locks), so set never waits for another write's probe.
type healthFile struct {
	path    string
	version string
	clock   contract.Clock
	probe   func() (connected bool, leases int)

	mu    sync.Mutex // state, and the file
	state string
}

func (h *healthFile) set(state string) {
	h.mu.Lock()
	h.state = state
	h.mu.Unlock()
	h.write()
}

func (h *healthFile) write() {
	connected, leases := h.probe()
	h.mu.Lock()
	defer h.mu.Unlock()
	data, _ := json.Marshal(Health{TS: h.clock.Now().UnixMilli(), State: h.state, RouterConnected: connected, Leases: leases, Version: h.version})
	_ = config.WriteFileAtomic(h.path, data, 0o600)
}

// CheckHealth is `lunafold runner health`: nil when ts is within 3 intervals and the router is
// connected.
func CheckHealth(path string, now time.Time) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("unhealthy: no health file")
		}
		return fmt.Errorf("unhealthy: %w", err)
	}
	var h Health
	if err := json.Unmarshal(data, &h); err != nil {
		return errors.New("unhealthy: unreadable health file")
	}
	age := now.Sub(time.UnixMilli(h.TS))
	if age > 3*HealthInterval {
		return fmt.Errorf("unhealthy: health file is %s old", age.Round(time.Second))
	}
	if !h.RouterConnected {
		return fmt.Errorf("unhealthy: router not connected (state %s)", h.State)
	}
	return nil
}
