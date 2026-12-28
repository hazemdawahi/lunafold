package agentstate

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/setupmerge"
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

// SessionLooker is ListLocal for one session, without its size; not_found when it is not on this device. It is asked before
// each send of a session (keep-here.md §2).
type SessionLooker interface {
	LocalSession(ctx context.Context, sessionID string) (contract.LocalSession, error)
}

// WorkLister is an agent that has to read all of its files to say in which folders the sessions worked. ListLocal leaves
// that out, and while something is kept on one computer it is asked like this instead (keep-here.md §2).
type WorkLister interface {
	ListWorked(ctx context.Context) ([]contract.LocalSession, error)
}

// OpenChecker reports live local processes that have a session open (state.md §13.3).
type OpenChecker interface {
	SessionOpen(sessionID string) (bool, []int)
}

// SaidChecker knows lines of its agent's transcripts that Tail makes no message of, or that are none (gate.go, spoken).
type SaidChecker interface {
	Said(lines []byte) bool
}

// TranscriptCopier lists every local transcript copy of a session (exactly one may stay).
type TranscriptCopier interface {
	TranscriptCopies(sessionID string) ([]string, error)
}

// ConfigMerger merges a synced config file into this device's own copy (machine, state.md §14).
type ConfigMerger interface {
	// JoinsConfig: the file has lists that are joined with this device's own, so the syncer keeps its base
	// (config_base.go, state.md §14.6).
	JoinsConfig(logicalPath string) bool
	// base is the synced text that local was last joined with; nil: none is known.
	MergeConfig(logicalPath string, synced, local, base []byte, historyRetentionDays int64) ([]byte, error)
	// WithoutRules is the stored text of such a file without its rules, or only without those that allow when the
	// laptop's own copy is broken (state.md §13.7).
	WithoutRules(logicalPath string, stored []byte, broken bool) ([]byte, error)
}

// SetupMerger is implemented by an adapter whose agent's setup goes from computer to computer (state.md §13.7). Files are
// tokenized, with the profile of SetupProfile, and spaces are the ids of this computer's.
type SetupMerger interface {
	// SetupMerge is how the config file lp merges by its parts; nil: the whole file is one value. own finds a value of
	// this computer's .env files in a text: the part with it stays here, as one with a key does.
	// The entry of a project that is kept on one computer stays here too, and nobody hears of it (keep-here.md §2).
	SetupMerge(lp string, spaces []contract.LocalSpace, own func(string) bool) *setupmerge.Spec
	// SetupKeys is the file lp without the places that stay here for a key or for such a value, and those places.
	SetupKeys(lp string, file []byte, spaces []contract.LocalSpace, own func(string) bool) (rest []byte, places []contract.Redaction, err error)
	// SetupNamed is what the place r of another computer is called for a person, and "" for one that nobody has to miss.
	SetupNamed(r contract.Redaction) string
	// SetupPlugin: a program of the agent wrote the whole file lp and can get it again. Its delete does not travel, and
	// nobody hears of another version.
	SetupPlugin(lp string) bool
	// SetupProfile is what the paths in lp are tokenized with.
	SetupProfile(lp string, p contract.PathProfile) contract.PathProfile
	// SetupHere: the file lp at dp is this computer's own, a link for example, and nothing is written over it. sent: the
	// others get it all the same.
	SetupHere(lp, dp string) (stays, sent bool)
	// CleanSetup is the shared form of lp without what state.md §14 takes out: form itself when there is nothing.
	CleanSetup(lp string, form []byte, spaces []string) ([]byte, error)
	// SetupHeld: a program that runs could write its older copy of lp over a new one.
	SetupHeld(lp string) bool
	// SetupWriter: the agent writes lp by itself while it runs.
	SetupWriter(lp string) bool
	// AllTools is one tool list with the tools of lists, each at its highest version.
	AllTools(lists [][]byte) ([]byte, error)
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

// Unsayer names the fields of the last generated list of which this device can say nothing, since the program they come from
// is not here: they stay as another computer stored them (state.md §13.7, D-795).
type Unsayer interface {
	Unsaid(logicalPath string) []string
}

// SecretRedactor replaces this device's own secrets with their tokens (stream.md §8.7).
type SecretRedactor interface {
	RedactOwnSecrets(s string) string
}
