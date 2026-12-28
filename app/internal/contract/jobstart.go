package contract

import "context"

// The start of a command on another device (jobs.md §13, contracts/schema/job-start.json), and the seams that it needs beside
// Syncer.

// JobStartRequest is PUT /v1/devices/{deviceId}/jobs/{jobId}, from a computer about another device of its owner.
type JobStartRequest struct {
	SpaceID string `json:"spaceId"`
	Cwd     string `json:"cwd"` // where the command runs, "" for the space's own folder
	Command string `json:"command"`
	// Seq is the commit of the space that the device needs first: FlushResponse.Applied.
	Seq   int64  `json:"seq"`
	Agent string `json:"agent,omitempty"` // the name that the caller's agent gave, "" when a person typed the command
	// WithoutEnv: do not wait for a yes for the project's .env values.
	WithoutEnv bool `json:"withoutEnv,omitempty"`
	// Git is the author that git uses in that folder on the caller, only for a server.
	Git *GitAuthor `json:"git,omitempty"`
}

// JobStartMsg is job.start, router to device: the answer is a JobStartResult.
type JobStartMsg struct {
	Envelope
	JobID      string     `json:"jobId"`
	SpaceID    string     `json:"spaceId"`
	Cwd        string     `json:"cwd"`
	Command    string     `json:"command"`
	Seq        int64      `json:"seq"`
	WithoutEnv bool       `json:"withoutEnv,omitempty"`
	Git        *GitAuthor `json:"git,omitempty"`
	// From is made by the router, from the token of the computer that asked.
	From JobFrom `json:"from"`
	// Trust is what the owner decided for this folder on a server; nil on a computer.
	Trust *TrustGrant `json:"trust,omitempty"`
}

// JobStartState is what a device answers to a start.
type JobStartState string

const (
	// JobStartWaits: the start stands on the device's disk, and the command follows by itself.
	JobStartWaits JobStartState = "waits"
	// JobStartRuns: the command was started. It can have ended since: the job says so.
	JobStartRuns JobStartState = "runs"
	// JobStartRefused: this start did nothing, and nothing of it is kept.
	JobStartRefused JobStartState = "refused"
)

// JobStartWhy is why a device refused a start.
type JobStartWhy string

const (
	JobStartOffHere  JobStartWhy = "off_here" // runJobs is false on this computer
	JobStartSame     JobStartWhy = "same"     // the same command waits or runs in this folder: JobID is that one
	JobStartFull     JobStartWhy = "full"     // runsWaitingMax starts wait
	JobStartOver     JobStartWhy = "over"     // a start of this id ended without a command: the job says why
	JobStartItself   JobStartWhy = "itself"   // the caller is this device
	JobStartSpace    JobStartWhy = "space"    // the space is not here
	JobStartFolder   JobStartWhy = "folder"   // the folder leads out of its space
	JobStartCommand  JobStartWhy = "command"  // empty, too long, or with a control character
	JobStartDisk     JobStartWhy = "disk"     // the note could not be written
	JobStartStopping JobStartWhy = "stopping" // the server stops
)

// JobStartWhys are the reasons in the schema's order.
var JobStartWhys = []JobStartWhy{JobStartOffHere, JobStartSame, JobStartFull, JobStartOver, JobStartItself, JobStartSpace,
	JobStartFolder, JobStartCommand, JobStartDisk, JobStartStopping}

// JobStartResult answers job.start and the PUT: always the device's own word.
type JobStartResult struct {
	State JobStartState `json:"state"`
	Why   JobStartWhy   `json:"why,omitempty"` // with refused
	JobID string        `json:"jobId"`         // with JobStartSame the other one's
	// Waits is what it waits for (JobWaits), of JobStartSame what the other one waits for.
	Waits    string `json:"waits,omitempty"`
	CanClose bool   `json:"canClose,omitempty"`
	// Notes are JobNotes, of a computer.
	Notes []string `json:"notes,omitempty"`
	// StartedAt is when the command began, and of a start that waits when the device said yes; nil with refused.
	StartedAt *int64 `json:"startedAt,omitempty"`
}

// FreshFile is a big file, or a data folder that appears whole, that the router does not know yet as it is on this disk.
type FreshFile struct {
	Path      string // space path
	Size      int64
	ChangedAt int64 // ms
	// Input: a start cannot do without it, since it is in an input folder or a big file by itself. Else something still writes
	// it beside a run, such as a log in runs/.
	Input bool
	// Left: it never goes by itself, since nobody can read it or its name does not sync, or while a database is open. Database:
	// it is one of those, or the folder of a database. A start goes without it.
	Left, Database bool
}

// SyncerIn is what a start asks the Syncer of one folder. The Syncer of app/internal/sync implements it.
type SyncerIn interface {
	// AppliedIn is AppliedSeq as if ns had only the files at, below and above folder: a file that waits elsewhere holds
	// nothing up. holds is the first of them that waits, "" with none.
	AppliedIn(ns, folder string) (seq int64, holds string)
}

// SyncerRefused is implemented by a Syncer that knows which files this device could not write. It is asked for by a type
// assertion, like PendingPaths: without it nothing is refused.
type SyncerRefused interface {
	// RefusedIn is the first file at, below or above folder whose version of the router is not on this disk because this device
	// could not write it, and the rule of its warning, such as no_permission, blob_missing or write_failed; "" with none. Not a
	// name or a link that this system can never hold (disk_refused, symlink_unsupported, windows_*).
	RefusedIn(ns, folder string) (path, rule string)
}

// FreshData is what a start and the end of a job ask the data layer.
type FreshData interface {
	// Said looks once more at the folder and returns when the router has answered every change of that look: the files at or
	// below it that it does not know yet, those of Input first, then the newest first. An error when that is in doubt: no
	// connection, a look that failed, an answer that did not come.
	Said(ctx context.Context, spaceID, folder string) ([]FreshFile, error)
}
