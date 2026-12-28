package contract

import (
	"context"
	"time"
)

// SessionGuard is an AgentAdapter whose agent has a lock of its own per session, which every program of that agent takes
// (agents.md §1, §8.4, D-572). Callers find it with a type assertion.
type SessionGuard interface {
	// WhileClosed runs write while no program of the agent can open the session on this device, and returns write's own
	// error unchanged. When one has the session open it returns open_in_terminal, and when it cannot find out in time
	// unavailable; write does not run then. With a write that does nothing it asks whether the session is closed.
	WhileClosed(sessionID string, write func() error) error
}

// TranscriptChecker is an AgentAdapter whose agent takes more from a session's file than the conversation: programs that it
// starts, or what it may do without a question (agents.md §1, §8.5, D-583). Callers find it with a type assertion.
type TranscriptChecker interface {
	// CheckTranscript returns nil when the stored transcript of the session, in this device's form, may be put on this
	// device, else invalid_state with the reason for the owner. fromServer: a machine wrote it last.
	CheckTranscript(sessionID string, transcript []byte, fromServer bool) error
}

// SessionSplitter is an AgentAdapter that can make a second session out of a copy that went its own way (state.md §13.9).
// Callers find it with a type assertion.
type SessionSplitter interface {
	// Split returns the whole session text, in this device's form, as a session of its own; suffix is this computer's name,
	// for its title. The same sessionID and seed always give the same newID, also when text is longer by then: it reads no
	// clock. not_supported: this session cannot be split.
	Split(sessionID string, text []byte, seed [16]byte, suffix string) (newID string, out []byte, err error)
}

// StoredAhead is an AgentStateSync that knows whether the stored conversation of a session has words that the copy on this
// device lacks (agents.md §4.1). Callers find it with a type assertion.
type StoredAhead interface {
	// StoredAhead reports it for stored, which the router just named; nil: what this device knows is stored. When the copy
	// here goes on from that version it answers false at once, whatever else the sync does. Else it reads the stored text
	// and gives up with ctx: unavailable. deviceID wrote it last, "" when nobody knows; it comes with an error too.
	StoredAhead(ctx context.Context, sessionID string, stored *TranscriptRef) (ahead bool, deviceID string, err error)
}

// SessionResting is an AgentStateSync that can upload the conversation of a session alone, when its reply rests (modes.md
// §5.7). Callers find it with a type assertion.
type SessionResting interface {
	// FlushConversation uploads the transcript as it is now under epoch, and nothing of the lazy set.
	FlushConversation(ctx context.Context, sessionID string, epoch int64) (FlushResult, error)
}

// SessionPlaced is an AgentStateSync that remembers when it wrote a conversation here (agents.md §4.1, state.md §13.9): a
// window that began before that has read an older one, and does not know it. Neither method waits. Callers find it with a
// type assertion.
type SessionPlaced interface {
	// PlacedAt is when this process last wrote the stored conversation of the session on this device; zero: it did not.
	PlacedAt(sessionID string) time.Time
	// GoesOwnWay says that a window that has not read what was written then goes on: what it writes from now on is words of
	// its own, behind a conversation that it never showed.
	GoesOwnWay(sessionID string)
}
