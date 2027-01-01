package contract

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Jobs (jobs.md, contracts/schema/jobs.json): commands that Lunafold keeps. They outlive what started them and Lunafold's
// own program. The commands of an agent's session are not kept yet.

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
	// Masked knows the values that were secret when the command began, and holds none of them (jobs.md §6.2).
	Masked *JobMasked `json:"masked,omitempty"`
}

// JobMasked are secret values: how long each is, the sum of its bytes, and its HMAC-SHA-256 with a random key.
type JobMasked struct {
	Key    []byte           `json:"key"`
	Values []JobMaskedValue `json:"values"`
}

type JobMaskedValue struct {
	Bytes int    `json:"bytes"`
	Sum   int    `json:"sum"`
	MAC   []byte `json:"mac"`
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

// JobCounts is counts.json: what was counted in the output of a job that is over, so that nobody reads it again (jobs.md
// §2.1). 0 where there is none. Size is the output's when it was counted; First and Last are the first and the last line
// with a failure, counted from 1, and End is the byte behind the last one.
type JobCounts struct {
	V     int   `json:"v"`
	Size  int64 `json:"size"`
	Lines int64 `json:"lines"`
	First int64 `json:"first"`
	Last  int64 `json:"last"`
	End   int64 `json:"end"`
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
	Tests bool  `json:"tests"`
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

// JobWaits are what a start can wait for (jobs.json JobWait), in the schema's order.
var JobWaits = []string{"files", "env", "setup", "data"}

// JobNotStartedWhys are why a start ended without a command (jobs.json JobNotStarted), in the schema's order.
var JobNotStartedWhys = []string{"files", "env", "setup", "data", "unknown", "target"}

// JobNotes are what a person should know of a job (jobs.json JobNote), in the schema's order: the first three of one on a
// computer, left once it ended, since some files that it wrote stay there, and changes: while it runs, something that changed
// elsewhere in its project waits there; after the end, something did when it began, for another command (jobs.md §13.11); deletes once it
// ended, since many files of its project are gone there and nowhere else, until the owner says yes (jobs.md §13.9).
var JobNotes = []string{"sleeps", "packages", "env", "left", "changes", "deletes"}

// JobRef is what the router knows of a job by itself (jobs.md §10): its short name, but never its command or its output.
// EndedAt is nil while it waits or runs, and for a lost job the time it was last heard of. Read: an agent of the
// conversation has read the end, or has read beyond the last failure.
type JobRef struct {
	JobID     string `json:"jobId"`
	SessionID string `json:"sessionId,omitempty"` // "" for a job that no session started
	SpaceID   string `json:"spaceId"`
	Cwd       string `json:"cwd"`
	StartedAt int64  `json:"startedAt"`
	EndedAt   *int64 `json:"endedAt"`
	Failed    bool   `json:"failed,omitempty"`
	Lost      bool   `json:"lost,omitempty"`
	Read      bool   `json:"read,omitempty"`
	// Name are the command's words before its first option or quote, without assignments (D-852).
	Name string `json:"name,omitempty"`
	// Done and Total are how far it is, 0 <= Done <= Total, Total at least 1; both nil without a count. Tests: they are tests.
	Done  *int64 `json:"done,omitempty"`
	Total *int64 `json:"total,omitempty"`
	Tests bool   `json:"tests,omitempty"`
	// QuietSince is the last sign of life of a job that runs and is quiet, nil for one that works.
	QuietSince *int64 `json:"quietSince,omitempty"`
	// StoppedBy is who ended it, and while it runs who asked for its end.
	StoppedBy JobStopper `json:"stoppedBy,omitempty"`
	// Waits is what its start waits for (JobWaits), "" once it runs. CanClose: it needs no other computer any more.
	Waits    string `json:"waits,omitempty"`
	CanClose bool   `json:"canClose,omitempty"`
	// Notes are for the person (JobNotes).
	Notes []string `json:"notes,omitempty"`
	// NotStarted is why it ended without a command (JobNotStartedWhys); Failed is set then.
	NotStarted string `json:"notStarted,omitempty"`
	// OlderFiles, with NotStarted: newer files of its project wait there for another command, or many are gone there and nowhere else, and a
	// start with OlderFiles would run without them.
	OlderFiles bool     `json:"olderFiles,omitempty"`
	From       *JobFrom `json:"from,omitempty"`
	// EndSeq is the device's last commit of the job's space after the end, nil until the router was told every result.
	EndSeq *int64 `json:"endSeq,omitempty"`
	// Databases are those that were still open when the results were sent, with the note left.
	Databases *JobDatabases `json:"databases,omitempty"`
	Results   *JobResults   `json:"results,omitempty"`
	// Behind are files that it wrote, that nobody named, and that the router does not have: without EndSeq some of them wait for the
	// router, and with it all of them stay there, with the note left (jobs.md §13.9).
	Behind *JobResultStays `json:"behind,omitempty"`
}

// JobResults are the results that a start named (jobs.md §13.12). Space paths; a folder ends in "/".
type JobResults struct {
	Named []string `json:"named"`
	// Files and Bytes, after the end: what the router has of them from this device. Both or neither.
	Files *int64          `json:"files,omitempty"`
	Bytes *int64          `json:"bytes,omitempty"`
	Stays *JobResultStays `json:"stays,omitempty"`
}

// JobResultStays are files that did not go: Files are the first flushPendingMax of Count.
type JobResultStays struct {
	Count int64           `json:"count"`
	Files []JobResultFile `json:"files"`
}

type JobResultFile struct {
	Path string       `json:"path"`
	Size *int64       `json:"size,omitempty"`
	Why  JobResultWhy `json:"why"`
}

// JobResultWhy is why a file that a command wrote did not go home.
type JobResultWhy string

// Waits reports whether such a file goes by itself later. The others never do.
func (w JobResultWhy) Waits() bool { return w == JobResultNoRoom || w == JobResultDay }

const (
	JobResultNoRoom     JobResultWhy = "no_room"
	JobResultDay        JobResultWhy = "day" // the router's free day is used up
	JobResultTooLarge   JobResultWhy = "too_large"
	JobResultPrivate    JobResultWhy = "private" // it never syncs, since it can hold a secret
	JobResultKey        JobResultWhy = "key"     // it looks like a key, and only the folder around it was named
	JobResultUnreadable JobResultWhy = "unreadable"
	JobResultDatabase   JobResultWhy = "database"   // a SQLite database that no program closed: a part of its rows is beside it
	JobResultTaken      JobResultWhy = "taken"      // the router has a folder where this is a file, or the other way round
	JobResultLink       JobResultWhy = "link"       // the named path became a link, or a link in it leads out of the named paths
	JobResultRepository JobResultWhy = "repository" // a folder that is a repository of its own
	JobResultRule       JobResultWhy = "rule"       // a rule other than git's keeps it there
	JobResultMissing    JobResultWhy = "missing"    // a named path at which nothing is
)

// JobResultWhys are the reasons in the schema's order.
var JobResultWhys = []JobResultWhy{JobResultNoRoom, JobResultDay, JobResultTooLarge, JobResultPrivate, JobResultKey, JobResultUnreadable, JobResultDatabase,
	JobResultTaken, JobResultLink, JobResultRepository, JobResultRule, JobResultMissing}

// JobDatabases are the databases of a job's project that changed while it ran and that a program on its device still had open when
// its results were sent (jobs.md §13.9). They come when that program closes them, and stay on this list then.
type JobDatabases struct {
	Count int64 `json:"count"`
	// Files are the first flushPendingMax. One that ends in "/" is the folder of a database server, which stays there.
	Files []string `json:"files"`
	// Unfinished are those of Files that no program had open: the command was killed in the middle of a change to them, and they come
	// after a program has opened them once.
	Unfinished []string `json:"unfinished,omitempty"`
	// Others: files that are no database stay there too, for the reasons of the note left.
	Others bool `json:"others,omitempty"`
}

// JobReadMsg asks for a part of a job's output (jobs.md §12). Exactly one of Tail, From and Find is there. For is
// JobForOwner or the session for which a machine asks. The answer is a JobReadResult.
type JobReadMsg struct {
	Envelope
	JobID  string `json:"jobId"`
	For    string `json:"for"`
	Tail   *int64 `json:"tail,omitempty"`
	From   *int64 `json:"from,omitempty"`
	Find   string `json:"find,omitempty"`
	WaitMs *int64 `json:"waitMs,omitempty"`
	// Ask is a computer's question: the answer is a SignedAnswer then (jobs.md §15.6).
	Ask string `json:"ask,omitempty"`
}

// JobForOwner is JobReadMsg.For and JobStopMsg.For of a question of the owner's.
const JobForOwner = "owner"

// JobReadResult answers job.read: Text stands for the bytes From to To of Size, masked. For a start without a job the
// three are 0, and Text is what JobStarts.Said says.
type JobReadResult struct {
	Job  JobRef   `json:"job"`
	From int64    `json:"from"`
	To   int64    `json:"to"`
	Size int64    `json:"size"`
	Text string   `json:"text"`
	Gone *JobSpan `json:"gone,omitempty"`
}

// JobStopMsg ends a job (jobs.md §12). The answer is a JobStopResult.
type JobStopMsg struct {
	Envelope
	JobID string `json:"jobId"`
	For   string `json:"for"`
	// Signed is the stop, a StopText (jobs.md §15.5). A device reads nothing else of the message but JobID and Ask.
	Signed *Signed `json:"signed,omitempty"`
	Ask    string  `json:"ask,omitempty"`
}

// JobStopResult answers job.stop, once the job has ended or its time is over: then Job.EndedAt is still nil.
type JobStopResult struct {
	Job JobRef `json:"job"`
}

// JobEndedMsg is the end of a job's output, for the time when its device cannot be asked (jobs.md §12).
type JobEndedMsg struct {
	Envelope
	JobID     string `json:"jobId"`
	SessionID string `json:"sessionId,omitempty"`
	From      int64  `json:"from"`
	Size      int64  `json:"size"`
	Text      string `json:"text"`
	// Signed is all of it as a ReportText (jobs.md §15.6). A device sends only that: JobEndedSignedMsg.
	Signed *Signed `json:"signed,omitempty"`
}

// JobView is a job as the router shows it (jobs.md §12). AsOf is when its device was last heard of with it.
type JobView struct {
	JobRef
	DeviceID string `json:"deviceId"`
	AsOf     int64  `json:"asOf"`
	// Silent: the device sends no list now, so it was so at AsOf.
	Silent bool `json:"silent,omitempty"`
	// EndHeardAt is when the router first heard of the end, later than EndedAt for a device that was away; nil before that.
	EndHeardAt *int64 `json:"endHeardAt,omitempty"`
}

// JobsResponse is GET /v1/jobs: what needs the owner's yes, what went wrong, what waits or runs, then the rest; in each the
// newest first.
type JobsResponse struct {
	Jobs []JobView `json:"jobs"`
	// Reports are the last ReportText of each device, for a computer: it believes these and not Jobs (jobs.md §15.6).
	Reports []Signed `json:"reports,omitempty"`
}

// JobOutputResponse is GET /v1/devices/{deviceId}/jobs/{jobId}/output. Kept: the end that the router kept, since the
// device could not be asked.
type JobOutputResponse struct {
	Job  JobView  `json:"job"`
	From int64    `json:"from"`
	To   int64    `json:"to"`
	Size int64    `json:"size"`
	Text string   `json:"text"`
	Gone *JobSpan `json:"gone,omitempty"`
	Kept bool     `json:"kept,omitempty"`
}

// JobStopResponse is POST /v1/devices/{deviceId}/jobs/{jobId}/stop.
type JobStopResponse struct {
	Job JobView `json:"job"`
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
	// Watch calls changed when a job started, ended, went, was read or went quiet, when somebody asked for its end, and when
	// its count moved by a whole percent; at most once per JobScanMs, and for the jobs that are there when it begins. It
	// returns when ctx ends.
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
	// Name is the command's short name as D-852 lets it out, from the masked command; "" when nothing of it may.
	Name string
	// Done of Total is how far it is by its own lines (jobs.md §6.4), Total 0 when nobody can tell. Tests: they are tests.
	Done, Total int64
	Tests       bool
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
	// Follow, with From: one part without a hole in it, and To is where the next one begins. Else what is too long is its first
	// half and its last one.
	Follow bool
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
	From int64 `json:"from"`
	To   int64 `json:"to"`
}
