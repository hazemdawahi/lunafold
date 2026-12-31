package contract

import "encoding/json"

// The texts that a computer and the machine it commands sign for each other (jobs.md §15). Each is the text of a Signed with
// the purpose of its name. What stands beside it in a message counts for nothing.

// StartText orders a command. A target that finds a field that it does not know refuses the start.
type StartText struct {
	Job     string `json:"job"`
	To      string `json:"to"` // the one machine that may take it
	SpaceID string `json:"spaceId"`
	Cwd     string `json:"cwd"`
	Command string `json:"command"` // the whole line, quoted for the target's system
	Seq     int64  `json:"seq"`
	// WithoutEnv, Live, OlderFiles, Results, Stays, Git and Agent are those of JobStartRequest.
	WithoutEnv bool        `json:"withoutEnv,omitempty"`
	Live       bool        `json:"live,omitempty"`
	OlderFiles bool        `json:"olderFiles,omitempty"`
	Results    []string    `json:"results,omitempty"`
	Stays      []HomeFiles `json:"stays,omitempty"`
	Git        *GitAuthor  `json:"git,omitempty"`
	Agent      string      `json:"agent,omitempty"`
	// At and Until are the caller's clock: until then the target may take the start, not later than OrderValidMs behind At.
	At    int64 `json:"at"`
	Until int64 `json:"until"`
}

// StopText ends a job. It has no time: no job runs twice, so a late stop ends only what somebody wanted to end.
type StopText struct {
	Job string `json:"job"`
	To  string `json:"to"`
}

// SignedQuestion says to which question an AnswerText belongs.
type SignedQuestion string

const (
	OfStart SignedQuestion = "start"
	OfStop  SignedQuestion = "stop"
	OfRead  SignedQuestion = "read"
)

// AnswerText is what the target says to a start, a stop or a read. It repeats the question, so that nobody can hand it out as
// the answer to another one.
type AnswerText struct {
	Ask string         `json:"ask"` // 16 random bytes of the asker, base64url
	Of  SignedQuestion `json:"of"`
	Job string         `json:"job"`
	// Tail, From and Find are those of JobReadMsg, exactly one for OfRead and none else.
	Tail *int64 `json:"tail,omitempty"`
	From *int64 `json:"from,omitempty"`
	Find string `json:"find,omitempty"`
	At   int64  `json:"at"` // the target's clock
	// Result is a JobStartResult, a JobStopResult or a JobReadResult. Error, in its place, is not_found, forbidden or
	// unavailable.
	Result json.RawMessage `json:"result,omitempty"`
	Error  ErrorCode       `json:"error,omitempty"`
}

// ReportText is what a device says of itself without being asked.
type ReportText struct {
	At       int64     `json:"at"`
	OS       OS        `json:"os,omitempty"`
	Hardware *Hardware `json:"hardware,omitempty"`
	Jobs     []JobRef  `json:"jobs,omitzero"` // nil until they were read once, empty with none
	// End is the kept end of the one job in Jobs. A text that has it is never a list.
	End *JobKeptEnd `json:"end,omitempty"`
}

// JobKeptEnd is the masked end of an output, as in job.ended.
type JobKeptEnd struct {
	From int64  `json:"from"`
	Size int64  `json:"size"`
	Text string `json:"text"`
}

// SignedAsk is the body of a start and of a stop at the router: PUT /v1/devices/{deviceId}/jobs/{jobId} and .../stop.
type SignedAsk struct {
	Signed Signed `json:"signed"`
	Ask    string `json:"ask"` // new for each request
}

// SignedAnswer is the result of an ack and the router's answer to a computer. Kept, in the place of Answer, is the ReportText
// of a job's end when its device cannot be asked.
type SignedAnswer struct {
	Answer *Signed `json:"answer,omitempty"`
	Kept   *Signed `json:"kept,omitempty"`
}

// JobOrder is the second form of job.start and job.stop: all that a device reads of either.
type JobOrder struct {
	Envelope
	JobID  string `json:"jobId"`
	Signed Signed `json:"signed"`
	Ask    string `json:"ask"`
}

// JobEndedSignedMsg is the second form of job.ended: a ReportText with End.
type JobEndedSignedMsg struct {
	Envelope
	JobID  string `json:"jobId"`
	Signed Signed `json:"signed"`
}

func (*JobEndedSignedMsg) MsgType() string { return TypeJobEnded }
