package contract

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
