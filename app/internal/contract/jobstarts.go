package contract

import (
	"context"
	"time"
)

// JobStarts are the starts of this device (jobs.md §13): those that wait, those that ended without a command, and what a start
// knows of a job that it made.
type JobStarts interface {
	// List is what waits or is being started now, what ended without a command in the last JobKeepDays, and as Lost a job that
	// was started and whose folder is gone. For an id that the store has too, the store's job counts.
	List() []JobRef
	// Of is what the start of a job of the store knows; ok is false for a job that no start made.
	Of(jobID string) (start JobStart, ok bool)
	// Said is the text of a start without a job, after a change or wait at the latest; ok is false for a job.
	Said(ctx context.Context, jobID string, wait time.Duration) (text string, ok bool)
	// Cancel ends a start that waits; ok is false for a job.
	Cancel(ctx context.Context, jobID string, by JobStopper) (ok bool, err error)
}

// JobStart is who asked for a job, what the person should know of it, and the device's last commit of its space after the end,
// 0 until then.
type JobStart struct {
	From   JobFrom
	Notes  []string
	EndSeq int64
	// Databases are JobRef.Databases.
	Databases *JobDatabases
	// Results are JobRef.Results.
	Results *JobResults
	// Behind are JobRef.Behind.
	Behind *JobResultStays
}

// JobFrom is the computer that asked for a job, and its agent when it said its name.
type JobFrom struct {
	DeviceID string `json:"deviceId"`
	Agent    string `json:"agent,omitempty"`
}
