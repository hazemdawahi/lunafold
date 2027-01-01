package contract

import (
	"slices"
	"strings"
)

// Feature is one that this version does not have (launch.md): built, tested, and behind no door.
type Feature string

const (
	FeatureSessions   Feature = "sessions"
	FeatureAgentState Feature = "agent_state"
	FeaturePower      Feature = "power"
	FeaturePorts      Feature = "ports"
	FeatureFileApps   Feature = "file_apps"
	FeaturePageFiles  Feature = "page_files"
	FeaturePush       Feature = "push"
	FeatureReady      Feature = "ready"
	FeatureGPUDriver  Feature = "gpu_driver"
	FeatureCopies     Feature = "copies"
	FeatureFly        Feature = "fly"
	FeatureBudgets    Feature = "budgets"
)

// Features are all of them (launch.md §1).
var Features = []Feature{FeatureSessions, FeatureAgentState, FeaturePower, FeaturePorts, FeatureFileApps, FeaturePageFiles, FeaturePush,
	FeatureReady, FeatureGPUDriver, FeatureCopies, FeatureFly, FeatureBudgets}

// EnvAwake names the features that a test wakes, with commas between them, or "all" (launch.md §2). It counts only with
// envTestHooks=1.
const (
	EnvAwake     = "LUNAFOLD_AWAKE"
	envTestHooks = "LUNAFOLD_TEST_HOOKS"
)

// Sleeping are the features that sleep in this process. The command line (runtime/cli) and its wiring (cmd/lunafold) make it
// with SleepingIn and hand it on. The zero value: none sleeps, for the own tests of a part.
type Sleeping map[Feature]bool

// Awake reports whether this process has the feature.
func (s Sleeping) Awake(f Feature) bool { return !s[f] }

// SleepingIn reads the environment of a process; the first entry of a name counts. FeatureSessions has a variable of its own
// (SessionsOn), and "all" does not wake it.
func SleepingIn(environ []string) Sleeping {
	value := func(name string) string {
		for _, kv := range environ {
			if v, ok := strings.CutPrefix(kv, name+"="); ok {
				return v
			}
		}
		return ""
	}
	var woken []string
	if value(envTestHooks) == "1" {
		woken = strings.Split(value(EnvAwake), ",")
	}
	s := Sleeping{}
	for _, f := range Features {
		s[f] = !slices.Contains(woken, "all") && !slices.Contains(woken, string(f))
	}
	s[FeatureSessions] = !SessionsOn(environ)
	return s
}

// NotInThisVersion is what a person reads of a feature that sleeps, and the reason that a program reads (launch.md §3).
const (
	NotInThisVersion       = "Not in this version."
	ReasonNotInThisVersion = "not_in_this_version"
)

// Asleep is the refusal of a feature that sleeps (launch.md §3).
func Asleep(f Feature) *Error {
	return NewError(CodeNotSupported, NotInThisVersion).WithDetails(map[string]any{"reason": ReasonNotInThisVersion, "feature": string(f)})
}

// SleepingMessages is launch.md §4. A message that is not here is in this version.
var SleepingMessages = map[string]Feature{
	TypeSessionCreate:              FeatureSessions,
	TypeLeaseGranted:               FeatureSessions,
	TypeSessionPrompt:              FeatureSessions,
	TypeSessionSetMode:             FeatureSessions,
	TypeSessionPermissionResponse:  FeatureSessions,
	TypeSessionElicitationResponse: FeatureSessions,
	TypeSessionCancel:              FeatureSessions,
	TypeAgentSignIn:                FeatureSessions,
	TypeAgentSignInCancel:          FeatureSessions,
	TypeSessionEvents:              FeatureSessions,
	TypeSessionEphemeral:           FeatureSessions,
	TypeSessionCreateFailed:        FeatureSessions,
	TypeSessionTrustNeeded:         FeatureSessions,
	TypeSessionSubscribe:           FeatureSessions,
	TypeSessionChanged:             FeatureSessions,
	TypeLeaseRequest:               FeatureAgentState,
	TypeLeaseRenew:                 FeatureAgentState,
	TypeLeaseRelease:               FeatureAgentState,
	TypeSessionState:               FeatureAgentState,
	TypeSessionRegister:            FeatureAgentState,
	TypeLeaseRevoke:                FeatureAgentState,
	TypeLeaseRevokeCancel:          FeatureAgentState,
	TypeLeaseLost:                  FeatureAgentState,
	TypeSessionUploadRequest:       FeatureAgentState,
	TypeMachinePlans:               FeaturePower,
	TypeMachinePower:               FeaturePower,
	TypeMachinePowerResult:         FeaturePower,
	TypeMachineKey:                 FeaturePower,
	TypeMachineKeyResult:           FeaturePower,
	TypeDevicePoweroff:             FeaturePower,
	TypeDevicePoweroffState:        FeaturePower,
	TypeDeviceDrain:                FeaturePower,
	TypeForwardsChanged:            FeaturePorts,
	TypeForwardListening:           FeaturePorts,
	TypePresenceOwner:              FeaturePush,
}

// SleepingCapabilities is launch.md §5.
var SleepingCapabilities = map[Capability]Feature{
	CapabilityACP:             FeatureSessions,
	CapabilityAgentMode:       FeatureSessions,
	CapabilityOwnerYes:        FeatureSessions,
	CapabilityAgents:          FeatureSessions,
	CapabilityPromptInjection: FeatureSessions,
	CapabilityTUIHooks:        FeatureAgentState,
	CapabilityWrapper:         FeatureAgentState,
	CapabilitySetupSync:       FeatureAgentState,
	CapabilityPower:           FeaturePower,
	CapabilityPorts:           FeaturePorts,
	CapabilityForwards:        FeaturePorts,
}

// Capabilities are those of caps that this process has.
func (s Sleeping) Capabilities(caps []Capability) []Capability {
	return slices.DeleteFunc(slices.Clone(caps), func(c Capability) bool {
		f, sleeps := SleepingCapabilities[c]
		return sleeps && !s.Awake(f)
	})
}

// Refuses is the refusal of a message of a feature that sleeps here, nil for every other one. A device asks it before its
// handlers, whatever router sends the message.
func (s Sleeping) Refuses(msgType string) *Error {
	if f, sleeps := SleepingMessages[msgType]; sleeps && !s.Awake(f) {
		return Asleep(f)
	}
	return nil
}
