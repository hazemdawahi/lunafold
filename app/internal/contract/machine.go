package contract

import "strings"

// Types of contracts/schema/machine.json (machine.md).

// ProviderKind (machine.json ProviderKind).
type ProviderKind string

const (
	ProviderFly   ProviderKind = "fly"
	ProviderOwn   ProviderKind = "own"
	ProviderLocal ProviderKind = "local"
)

// ProviderState (machine.json ProviderState, machine.md §2).
type ProviderState string

const (
	ProviderStopped   ProviderState = "stopped"
	ProviderStarting  ProviderState = "starting"
	ProviderStarted   ProviderState = "started"
	ProviderStopping  ProviderState = "stopping"
	ProviderFailed    ProviderState = "failed"
	ProviderDestroyed ProviderState = "destroyed"
	ProviderAlwaysOn  ProviderState = "always_on"
	ProviderUnknown   ProviderState = "unknown"
)

// SizeID (machine.json SizeId).
type SizeID string

const (
	SizeSmall  SizeID = "small"
	SizeMedium SizeID = "medium"
	SizeLarge  SizeID = "large"
)

// SizeOption is one machine size with its price (machine.md §3).
type SizeOption struct {
	ID               SizeID  `json:"id"`
	Label            string  `json:"label"`
	CPUKind          string  `json:"cpuKind"` // "shared" or "performance"
	CPUs             int64   `json:"cpus"`
	MemoryMb         int64   `json:"memoryMb"`
	RegionMultiplier float64 `json:"regionMultiplier"`
	PricePerHourUsd  float64 `json:"pricePerHourUsd"`
	PricePerMonthUsd float64 `json:"pricePerMonthUsd"`
	Available        bool    `json:"available"`
	// UnavailableReason is set exactly when Available is false.
	UnavailableReason *string `json:"unavailableReason"`
}

// ProviderExit is the last exit of the machine process.
type ProviderExit struct {
	ExitCode  int64 `json:"exitCode"`
	OOMKilled bool  `json:"oomKilled"`
	At        int64 `json:"at"`
}

// ProviderStatus is MachineProvider.status() (machine.md §2).
type ProviderStatus struct {
	State         ProviderState `json:"state"`
	ProviderState string        `json:"providerState"`
	Region        *string       `json:"region"`
	Size          *SizeOption   `json:"size"`
	Image         *string       `json:"image"`
	UpdatedAt     int64         `json:"updatedAt"`
	LastExit      *ProviderExit `json:"lastExit"`
}

// LocalProviderResizeRequest is the body of the local test provider's resize call.
type LocalProviderResizeRequest struct {
	Size SizeID `json:"size"`
}

// MachineEmptyNpmrc is the empty root-owned (0444) npm config file the image ships (machine.md §1.2).
const MachineEmptyNpmrc = "/opt/lunafold/empty.npmrc"

// MachineNpmConfigArgs are the config flags of every npm call on the machine, as root (agent software and Claude
// Code versions, machine.md §1.7) or as luna (tool setup, agents.md §5): no registry request for npm's own version,
// and no file luna controls steers npm. npm refuses one file for both (`double-loading config`), hence the image's
// empty file as the global config.
func MachineNpmConfigArgs() []string {
	return []string{"--no-update-notifier", "--userconfig", "/dev/null", "--globalconfig", MachineEmptyNpmrc}
}

// NpmPassthrough are the variables every npm Lunafold runs, and the owner's machine-setup.sh, get from its own
// environment when set: a proxy and its certificate authority, none of npm's own settings (setup's NPM_PASSTHROUGH
// on the laptop, where npm also gets what makes Node take the system's certificates, agents.md §2.1, §5).
var NpmPassthrough = []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy", "NODE_EXTRA_CA_CERTS"}

// NpmPassthroughEnv returns the NpmPassthrough variables set (not empty) in environ, as NAME=value.
func NpmPassthroughEnv(environ []string) []string {
	var out []string
	for _, name := range NpmPassthrough {
		for _, kv := range environ {
			if v, ok := strings.CutPrefix(kv, name+"="); ok && v != "" {
				out = append(out, kv)
				break
			}
		}
	}
	return out
}

// RunnerHealth is the machine runner's health file (machine.md §1.8).
type RunnerHealth struct {
	TS              int64  `json:"ts"`
	State           string `json:"state"` // starting, ready, draining, error
	RouterConnected bool   `json:"routerConnected"`
	Leases          int64  `json:"leases"`
	Version         string `json:"version"`
	// AgentHome is the home the agents run in: the next start (§1.3) and the agent's sign-in (agents.md §3.10) read it.
	AgentHome string `json:"agentHome,omitempty"`
	// Quiet: nothing of an agent is under way (§7.9).
	Quiet bool `json:"quiet,omitempty"`
	// Sync is nil before anything runs.
	Sync *RunnerSync `json:"sync,omitempty"`
}

// RunnerSync are the fields of DaemonStatus (config.md §3) that say how the sync of this server is.
type RunnerSync struct {
	Spaces     []DaemonSpaceStatus   `json:"spaces"`
	Guards     []LocalGuard          `json:"guards"`
	Warnings   []Warning             `json:"warnings"`
	AgentFiles []NamespaceSyncStatus `json:"agentFiles"`
	Unsigned   []string              `json:"unsigned,omitzero"`
}
