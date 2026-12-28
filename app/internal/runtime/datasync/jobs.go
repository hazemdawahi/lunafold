package datasync

import (
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/data"
)

// What a job of jobs.md §13 does in its project.
const (
	JobWaits = "waits" // its start waits
	JobRuns  = "runs"  // from the moment before its keeper starts
	JobEnded = "ended" // and its results are not all told yet: it has no endSeq
)

// JobSpan is a project in which a command of the owner's other computers has something to do. On a Windows PC it says when a
// file that git ignores may be opened (data.md §5.2).
type JobSpan struct {
	SpaceID, Root string // the project's folder, "" for the space itself
	State         string
	Began         time.Time // when the command began, of several in one project the first; zero while the start waits
	Ended         time.Time // in state ended: when the newest of its commands that ended did
	Waits         bool      // in state ended: the start of another command waits there
}

// Unseen reports whether something changed in the project of a folder since the last look at its space, as far as the file sync
// has said it: a start then looks once more before its command (jobs.md §13.4). Nobody can say it before the records are open.
func (d *Device) Unseen(spaceID, folder string) bool {
	if d.none() {
		return false
	}
	l, h := d.works()
	return l == nil || h == nil || l.changed(spaceID, project(*h, spaceID, folder))
}

// runsIn reports whether a command runs in the project of the file or folder at a space path.
func runsIn(jobs []JobSpan, spaceID, path string) bool {
	for _, j := range jobs {
		if j.State == JobRuns && j.SpaceID == spaceID && isUnder(path, j.Root) {
			return true
		}
	}
	return false
}

var jobStates = map[string]data.JobState{JobWaits: data.JobWaits, JobEnded: data.JobEnded, JobRuns: data.JobRuns}

// jobAt is what the commands do in the project of a space path. One project can be in another: a command that runs comes before one
// that ended, and that before a start that waits.
func jobAt(jobs []JobSpan, spaceID, path string) (at data.Job) {
	var root string // the innermost project
	var began, ended time.Time
	for _, j := range jobs {
		if j.SpaceID != spaceID || !isUnder(path, j.Root) {
			continue
		}
		if len(j.Root) > len(root) {
			root = j.Root
		}
		at.Waits = at.Waits || j.Waits || j.State == JobWaits
		if j.State == JobEnded {
			began = earlier(began, j.Began)
		}
		if state := jobStates[j.State]; state > at.State || state == at.State && j.Ended.After(ended) {
			at.State, at.Root, ended = state, j.Root, j.Ended
		}
	}
	if at.State == data.JobEnded {
		at.Since, at.Ended = nanos(began), nanos(ended)
	}
	at.Results = at.State != data.NoJob && isResults(root, path)
	return at
}

// nanos is a time in nanoseconds since 1970, 0 for none.
func nanos(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

// isResults reports whether a space path is in a folder for results of the project at root (data.md §2.2).
func isResults(root, path string) bool {
	in := contract.DataFolderIn(root, contract.DataSet{Path: path, Kind: contract.DataPack})
	return slices.Contains(contract.DataNameLists.ResultFolders, strings.ToLower(in[strings.LastIndexByte(in, '/')+1:]))
}
