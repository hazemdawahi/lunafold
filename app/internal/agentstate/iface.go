package agentstate

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Optional adapter capabilities. contract.AgentAdapter maps local files; these let the syncer place
// files that are not on this device yet and respect local processes. The Claude adapter implements
// all of them; with an adapter that does not, the syncer only writes paths its StateMap and
// SharedAndConfigMap already list.

// Placer places logical paths on this device.
type Placer interface {
	// SessionDevicePath places sessions/<sid>/<rest> for a session whose device cwd is cwdAbs.
	SessionDevicePath(sessionID, cwdAbs, rest string) (string, bool)
	// SharedDevicePath places a shared- or config-class path.
	SharedDevicePath(logicalPath string, spaces []contract.LocalSpace) (string, bool)
	// TranscriptCwd is the session cwd recorded in a (detokenized) transcript.
	TranscriptCwd(transcript []byte) string
}

// OpenChecker reports live local processes that have a session open (state.md §13.3).
type OpenChecker interface {
	SessionOpen(sessionID string) (bool, []int)
}

// TranscriptCopier lists every local transcript copy of a session (exactly one may stay).
type TranscriptCopier interface {
	TranscriptCopies(sessionID string) ([]string, error)
}

// ConfigMerger merges a synced config file into this device's own copy (machine, state.md §14).
type ConfigMerger interface {
	MergeConfig(logicalPath string, synced, local []byte, historyRetentionDays int64) ([]byte, error)
}

// DeviceRooter lists the directories the adapter's device paths live under; the syncer opens paths
// below them without following symlinks (state.md §5.4). Without it: the profile's Claude config
// dir, temp root and home.
type DeviceRooter interface {
	DeviceRoots() []string
}

// Attacher reports the terminal attached to a session (registrations, stream.md §7.5).
type Attacher interface {
	Attachment(sessionID string) *contract.RegistrationAttached
}

// KindReporter tells how a session was last driven on this device.
type KindReporter interface {
	SessionKind(ctx context.Context, sessionID string) contract.RunnerKind
}

// Generator produces the generated config-class files (DevicePath "" in SharedAndConfigMap), such as
// the laptop's tooling/manifest.json; ok is false when there is nothing to upload.
type Generator interface {
	Generate(ctx context.Context, logicalPath string) (data []byte, ok bool, err error)
}

// SecretRedactor replaces this device's own secrets with their tokens (stream.md §8.7).
type SecretRedactor interface {
	RedactOwnSecrets(s string) string
}
