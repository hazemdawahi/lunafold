package contract

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Jobs (jobs.md, contracts/schema/jobs.json): commands of an agent that outlive it. Not switched on: no agent's commands
// are kept yet.

const (
	IDPrefixJob = "job_"
	IDPrefixRun = "run_"

	// JobShellName is the name under which the lunafold binary is the wrapper and the keeper (jobs.md §3).
	JobShellName = "lunafold-sh"
	// JobRunEnv names the file of the run to an agent's commands and to its tool server (jobs.md §2.2).
	JobRunEnv = "LUNAFOLD_RUN"
	// JobEnv is the folder of the job that a process belongs to.
	JobEnv = "LUNAFOLD_JOB"
	// JobOwnPrefixEnv is the owner's own program that his agent's lines go through (agents.md §2.4).
	JobOwnPrefixEnv = "LUNAFOLD_OWN_PREFIX"
	// JobNotStarted is the exit code of a command that the wrapper did not start a second time (jobs.md §3.1).
	JobNotStarted = 75
)

// IsJobID reports whether s is a job's id: job_ and a ULID. Nothing else becomes a path (jobs.md §2.1).
func IsJobID(s string) bool {
	ulid, ok := strings.CutPrefix(s, IDPrefixJob)
	return ok && IsULID(ulid)
}

// JobState is what a job's lock and files say of it (jobs.md §5).
type JobState string

const (
	// JobRunning: the kernel names a holder of the job's lock, whatever the files say.
	JobRunning JobState = "running"
	JobEnded   JobState = "ended"
	// JobStopped: somebody ended it (JobEnd.StoppedBy).
	JobStopped JobState = "stopped"
	// JobLost: the machine or the keeper went away, and nobody knows whether the command finished.
	JobLost JobState = "lost"
)

// JobStopper is who ended a job (jobs.json JobStopper, jobs.md §8).
type JobStopper string

const (
	JobStopperOwner   JobStopper = "owner"
	JobStopperAgent   JobStopper = "agent"
	JobStopperMachine JobStopper = "machine"
)

// JobStoppers are the stoppers in the schema's order.
var JobStoppers = []JobStopper{JobStopperOwner, JobStopperAgent, JobStopperMachine}

// JobWord is the first field of a run's file: what a signal to one of the agent's commands means now, and whether the
// end of a command in the background is news (jobs.json JobWord, jobs.md §2.2, §3, §8).
type JobWord string

const (
	// JobWordRest: no reply is open.
	JobWordRest JobWord = "rest"
	// JobWordReply: a reply is open, and none of its tool calls runs.
	JobWordReply JobWord = "reply"
	// JobWordTool: a tool call of the open reply runs.
	JobWordTool JobWord = "tool"
	// JobWordStop: the owner pressed Stop; written before session/cancel goes out.
	JobWordStop JobWord = "stop"
	// JobWordLeave: the agent goes or its reply is cut for another reason, and its commands stay.
	JobWordLeave JobWord = "leave"
)

// JobWords are the words in the schema's order.
var JobWords = []JobWord{JobWordRest, JobWordReply, JobWordTool, JobWordStop, JobWordLeave}

// JobRecord is job.json: what was asked (jobs.md §2.1). RunID, SessionID, ConversationID and Agent are nil when no run is
// known.
type JobRecord struct {
	V     int    `json:"v"`
	JobID string `json:"jobId"`
	// Command is what the agent wrote, Line what the shell runs.
	Command        string  `json:"command"`
	Line           string  `json:"line"`
	Shell          string  `json:"shell"`
	Cwd            string  `json:"cwd"`
	StartedAt      int64   `json:"startedAt"`
	RunID          *string `json:"runId"`
	SessionID      *string `json:"sessionId"`
	ConversationID *string `json:"conversationId"`
	Agent          *string `json:"agent"`
	// AgentTaskID is the agent's own id of the command, "" when it is not known.
	AgentTaskID string   `json:"agentTaskId,omitempty"`
	Copy        *JobCopy `json:"copy,omitempty"`
}

// JobCopy is the file that a job's reader writes into: the clean-up empties it when Dev and Ino still fit.
type JobCopy struct {
	Path string `json:"path"`
	Dev  int64  `json:"dev"`
	Ino  int64  `json:"ino"`
}

// JobMain is main.json: the command itself has ended. Behind: something that it left in its session ran on for JobMinMs, so
// the job's end says more than this one.
type JobMain struct {
	V        int   `json:"v"`
	ExitCode int64 `json:"exitCode"`
	EndedAt  int64 `json:"endedAt"`
	Behind   bool  `json:"behind,omitempty"`
}

// JobStop is stop.json: who ends the job, and how long it has between SIGTERM and SIGKILL.
type JobStop struct {
	V       int        `json:"v"`
	By      JobStopper `json:"by"`
	GraceMs int64      `json:"graceMs"`
	At      int64      `json:"at"`
}

// JobSeen is seen-<sessionId>.json: how far the session has read the output, whether it read the job's end, and whether it
// read that the command itself had ended, behind which something can go on.
type JobSeen struct {
	V    int   `json:"v"`
	UpTo int64 `json:"upTo"`
	End  bool  `json:"end"`
	Main bool  `json:"main,omitempty"`
}

// With is what a session has read that has read both. It never goes back.
func (s JobSeen) With(t JobSeen) JobSeen {
	return JobSeen{V: 1, UpTo: max(s.UpTo, t.UpTo), End: s.End || t.End, Main: s.Main || t.Main}
}

// JobEnd is end.json, written last. ExitCode is 128 + n after signal n, nil when it is not known. Left names programs that
// made a session of their own and go on, by their file's name.
type JobEnd struct {
	V           int        `json:"v"`
	EndedAt     int64      `json:"endedAt"`
	ExitCode    *int64     `json:"exitCode"`
	Signal      *int64     `json:"signal,omitempty"`
	StoppedBy   JobStopper `json:"stoppedBy,omitempty"`
	OutOfMemory bool       `json:"outOfMemory,omitempty"`
	Left        []string   `json:"left,omitempty"`
}

// JobRunRecord is the second line of a run's file (jobs.md §2.2). SessionID and ConversationID are nil until a new
// session has its id. Jobs is the folder with the run's jobs, Cwd the session's folder, Space the folder of its space,
// LimitMs the agent's own time limit for a command (0: none).
type JobRunRecord struct {
	V              int     `json:"v"`
	RunID          string  `json:"runId"`
	SessionID      *string `json:"sessionId"`
	ConversationID *string `json:"conversationId"`
	Agent          string  `json:"agent"`
	Jobs           string  `json:"jobs"`
	Cwd            string  `json:"cwd"`
	Space          string  `json:"space"`
	LimitMs        int64   `json:"limitMs"`
	StartedAt      int64   `json:"startedAt"`
}

// JobRef is all that the router knows of a job (jobs.md §10): never its command or its output. EndedAt is nil while it
// runs, and for a lost job the time it was last heard of. Read: an agent of the conversation has read the end, or has read
// beyond the last failure.
type JobRef struct {
	JobID     string `json:"jobId"`
	SessionID string `json:"sessionId"`
	SpaceID   string `json:"spaceId"`
	Cwd       string `json:"cwd"`
	StartedAt int64  `json:"startedAt"`
	EndedAt   *int64 `json:"endedAt"`
	Failed    bool   `json:"failed,omitempty"`
	Lost      bool   `json:"lost,omitempty"`
	Read      bool   `json:"read,omitempty"`
}

// JobElsewhere is a job of the granted session on another device, from that device's last list, of AsOf (lease.granted).
type JobElsewhere struct {
	JobRef
	DeviceName string `json:"deviceName"`
	AsOf       int64  `json:"asOf"`
}

// ---------------------------------------------------------------------------------------------
// Seams
// ---------------------------------------------------------------------------------------------

// CommandKeeper is implemented by adapters whose agent runs its commands through lunafold-sh (jobs.md §3).
type CommandKeeper interface {
	// KeepCommands adds to a session's _meta what sends every command through run.Shell and offers the tools (agents.md
	// §2.4).
	KeepCommands(meta json.RawMessage, run JobRun, cliVersion string) (json.RawMessage, error)
	// PutBehind is the agent's own id of a command that this tool_call_update says went into the background, else "".
	PutBehind(update AcpSessionUpdate) string
}

// JobRun is one agent process as its commands see it (jobs.md §2.2).
type JobRun struct {
	ID       string // run_<ulid>
	File     string // the run's file, JobRunEnv
	Shell    string // the absolute path of lunafold-sh
	Program  string // the absolute path of lunafold, for `lunafold mcp`
	OwnShell string // the owner's own prefix, "" for none
}

// JobStore reads and ends the jobs of one jobs folder as the folder's user: in process on a laptop, through a helper on a
// machine (jobs.md §6). Safe for concurrent use.
type JobStore interface {
	// List returns every job, the newest first. A folder that does not pass jobs.md §2.1 is left out. Line is empty, and
	// Command has at most JobToolChars bytes, as the record says it: whoever shows it takes the secrets out.
	List(ctx context.Context) ([]Job, error)
	// Read returns a part of a job's output, masked and without control codes; not_found without the job.
	Read(ctx context.Context, jobID string, r JobRead) (JobOutput, error)
	// Stop asks the jobs to end and returns once they have, when ctx ends, or JobStopGraceMs after grace with an error that
	// names those that still run; nil ids: every job that runs.
	Stop(ctx context.Context, jobIDs []string, by JobStopper, grace time.Duration) error
	// Seen adds to what a session has read of a job. It never goes back.
	Seen(ctx context.Context, jobID, sessionID string, seen JobSeen) error
	// Watch calls changed when a job started, ended, went, was read or went quiet, at most once per JobScanMs, and for the
	// jobs that are there when it begins. It returns when ctx ends.
	Watch(ctx context.Context, changed func()) error
	// Clean is the clean-up of jobs.md §11.
	Clean(ctx context.Context) error
}

// Job is one folder as the store sees it now.
type Job struct {
	JobRecord
	// Filter is the last filter that the command's output goes through (jobs.md §3.1), "" with none: the exit code is then
	// the filter's.
	Filter string
	State  JobState
	// Main is there once the command itself has ended. What it left behind can keep the job running.
	Main *JobMain
	End  *JobEnd // nil while it runs and when it is lost
	// StopAsked is there once somebody asked for the job's end, also when it was lost before it came to that.
	StopAsked *JobStop
	// Followed: its reader still lives.
	Followed bool
	// Failed as jobs.md §5 has it, false while the job runs.
	Failed bool
	// WorkedAt is when the job last worked; for a lost one, when it was last heard of.
	WorkedAt int64
	Bytes    int64
	Lines    int64
	// FailLines are the first and the last line of the output with a failure, empty with none. FailEnd is the byte behind
	// the last one: a session that has read further has read them all.
	FailLines []int64
	FailEnd   int64
	// Seen is keyed by JobSeenKey of the session id.
	Seen map[string]JobSeen
}

// SeenBy is what a session has read of the job.
func (j Job) SeenBy(sessionID string) JobSeen { return j.Seen[JobSeenKey(sessionID)] }

// Shown is what a session has read that was shown the job as it is here, and its output up to a byte.
func (j Job) Shown(upTo int64) JobSeen {
	return JobSeen{V: 1, UpTo: upTo, End: j.State != JobRunning, Main: j.Main != nil}
}

// EndRead reports whether a session knows how the job ended. The end of the command itself is enough when nothing ran on
// behind it. Not when the machine stopped it: then the agent went down as well, before it could read.
func (j Job) EndRead(sessionID string) bool {
	s := j.SeenBy(sessionID)
	return s.End || s.Main && j.Main != nil && !j.Main.Behind && j.End != nil && j.End.StoppedBy != JobStopperMachine
}

// Quiet reports whether a running job has not worked for JobQuietMs, since WorkedAt.
func (j Job) Quiet(now time.Time) bool {
	return j.State == JobRunning && now.UnixMilli()-j.WorkedAt >= JobQuietMs
}

// JobSeenKey is a session id as it stands in the name of a job's file (jobs.md §2.1).
func JobSeenKey(sessionID string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x80 && (isIDChar(byte(r)) || r == '.' || r == '-') {
			return r
		}
		return '_'
	}, sessionID)
}

func isIDChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// JobRead names a part of a job's output: From a byte on, or the lines that hold Find, each behind the byte it begins at,
// or with neither the last part. From begins at the beginning of its line, and with Find it does not count. Of more than Max
// bytes of text (0: JobToolChars) it gives the first and the last half, and a line in between that says what is left out.
type JobRead struct {
	From *int64
	Find string
	Max  int
}

// JobOutput is a part of a job's output: Text stands for the bytes From to To of Size.
type JobOutput struct {
	From int64
	To   int64
	Size int64
	Text string
	// Gone is the part of From to To that Lunafold keeps no more (jobs.md §4), nil with none.
	Gone *JobSpan
}

// JobSpan is the bytes From to To of an output.
type JobSpan struct {
	From int64
	To   int64
}
