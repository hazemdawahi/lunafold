package contract

import (
	"context"
	"fmt"
	"strings"
)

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
	// Live: the command has to see each change of its project while it runs (jobs.md §13.11). false: it keeps the files that it started with.
	Live bool `json:"live,omitempty"`
	// OlderFiles: the command may start with older files of its project, while newer ones wait on the device for another command
	// (jobs.md §13.11). false: the start ends then.
	OlderFiles bool `json:"olderFiles,omitempty"`
	// Stays is FlushResponse.Stays without HomeIgnored: what of the project never leaves the caller. The output begins with it.
	Stays []HomeFiles `json:"stays,omitempty"`
	// Git is the author that git uses in that folder on the caller, only for a server.
	Git *GitAuthor `json:"git,omitempty"`
	// Results are the space paths of files and folders that come home when the command has ended although git ignores them, at most
	// runResultsMax (jobs.md §13.12).
	Results []string `json:"results,omitempty"`
	// Databases is FlushResponse.BigDatabases, for the router alone: the start waits for them only while the version that the router has
	// can come (data-moves.md §8.1).
	Databases []string `json:"databases,omitempty"`
}

// JobStartMsg is job.start, router to device: the answer is a JobStartResult.
type JobStartMsg struct {
	Envelope
	JobID      string      `json:"jobId"`
	SpaceID    string      `json:"spaceId"`
	Cwd        string      `json:"cwd"`
	Command    string      `json:"command"`
	Seq        int64       `json:"seq"`
	WithoutEnv bool        `json:"withoutEnv,omitempty"`
	Live       bool        `json:"live,omitempty"`
	OlderFiles bool        `json:"olderFiles,omitempty"`
	Git        *GitAuthor  `json:"git,omitempty"`
	Stays      []HomeFiles `json:"stays,omitempty"`
	Results    []string    `json:"results,omitempty"`
	// From is made by the router, from the token of the computer that asked.
	From JobFrom `json:"from"`
	// Trust is what the owner decided for this folder on a server; nil on a computer.
	Trust *TrustGrant `json:"trust,omitempty"`
	// Signed is the start, a StartText, and Ask the question of this request (jobs.md §15). A device reads nothing else of the
	// message but JobID.
	Signed *Signed `json:"signed,omitempty"`
	Ask    string  `json:"ask,omitempty"`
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
	JobStartClock    JobStartWhy = "clock"    // the start's times do not fit the device's clock (jobs.md §15.4)
	JobStartResults  JobStartWhy = "results"  // a named result never travels, or is a link here (jobs.md §13.12)
)

// JobStartWhys are the reasons in the schema's order.
var JobStartWhys = []JobStartWhy{JobStartOffHere, JobStartSame, JobStartFull, JobStartOver, JobStartItself, JobStartSpace,
	JobStartFolder, JobStartCommand, JobStartDisk, JobStartStopping, JobStartClock, JobStartResults}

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
	// Results: the device has the named results in its note. Without it a router or a device from before them passed them over.
	Results bool `json:"results,omitempty"`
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
	// it is one of those, or the folder of a database. A start goes without it. Unfinished: as in UnsentFile.
	Left, Database, Unfinished bool
}

// SyncerIn is what a start asks the Syncer of one folder. The Syncer of app/internal/sync implements it.
type SyncerIn interface {
	// AppliedIn is AppliedSeq as if ns had only the files at, below and above folder: a file that waits elsewhere holds
	// nothing up. holds is the first of them that waits, "" with none.
	AppliedIn(ns, folder string) (seq int64, holds string)
}

// SyncerHold is implemented by a Syncer that can leave a project as it is while a command keeps its files (jobs.md §13.11,
// state.md §8.4). It is asked for by a type assertion: without it every command sees each change.
type SyncerHold interface {
	// Hold asks SyncDeps.Held between two rounds: what waited for a command that is not named any more comes in with the next
	// round, at once. Then it calls begin and answers nil when the project of folder stands still already, or when nothing of it
	// waits and the feed is read up to the commit upTo. After begin Held names folder, and nothing that changed elsewhere gets
	// into that project any more. With an error begin was not called, and the caller asks again. begin must not call the Syncer,
	// and does nothing when the caller went away meanwhile. The end of a command needs no call. The first question of a start has
	// upTo 0, for every commit that the router told of by then. read is what each later one gives as upTo: what another project
	// gets all day holds no start up.
	Hold(ctx context.Context, ns, folder string, upTo int64, begin func()) (read int64, err error)
	// AppliedPast is AppliedIn without what waits for a command, and for the whole project around folder, as Hold looks at it.
	AppliedPast(ns, folder string) (seq int64, holds string)
	// WaitsIn is the first name that waits for a command in the project around folder that stands still, the whole one and not
	// only the closest repository; "" with none.
	WaitsIn(ns, folder string) string
}

// SyncerComing is implemented by a Syncer that says which large file comes to this device now. It is asked for by a type assertion.
type SyncerComing interface {
	// ComesNow is the largest file of dataMinBytes or more that comes down for ns now, nil with none. What changed after it comes once it
	// is here, also in another project.
	ComesNow(ns string) *LargeComing
}

// LargeComing is a large file that comes down now, at a space path.
type LargeComing struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

// SyncerRefused is implemented by a Syncer that knows which files this device could not write. It is asked for by a type
// assertion, like PendingPaths: without it nothing is refused.
type SyncerRefused interface {
	// RefusedIn is the first file at, below or above folder whose version of the router is not on this disk because this device
	// could not write it, and the rule of its warning, such as no_permission, blob_missing or write_failed; "" with none. Not a
	// name or a link that this system can never hold (disk_refused, symlink_unsupported, windows_*), and not a database that a
	// program has open (SyncerInUse). RuleNotUsed: the hub sent a change of it that did not count (state.md §18.4).
	RefusedIn(ns, folder string) (path, rule string)
}

// RuleNotUsed is the rule of SyncerRefused for a change that did not check out: this device has the file of before, or none.
const RuleNotUsed = "not_used"

// SyncerNew is implemented by a Syncer that says which folders are new to it. It is asked for by a type assertion.
type SyncerNew interface {
	// New reports a folder that ns has no record of here, so that it can be a copy of a kept one whose mark comes last (keep-here.md §3).
	New(ns, path string) bool
}

// SyncerInUse is implemented by a Syncer that knows which databases keep a program's version here. It is asked for by a type
// assertion.
type SyncerInUse interface {
	// InUseIn are the SQLite databases at or below folder that a program on this device has open while a version of another
	// device waits for them (state.md §8.3), sorted by name.
	InUseIn(ns, folder string) []string
}

// SyncerResults is what a start asks the Syncer of the results that it names (jobs.md §13.12). The Syncer of app/internal/sync
// implements it.
type SyncerResults interface {
	// CheckResult is why path, a space path as somebody named it, cannot be a result of a command in project. dir: it was named
	// with a "/" at its end.
	CheckResult(ctx context.Context, ns, project, path string, dir bool) (ResultRefusal, error)
	// SendResults sends what lies below paths although git ignores it, and says what the router has of it then. What changed after the
	// end and does not stand still is not waited for. It can be asked again at any time: what went already goes once.
	SendResults(ctx context.Context, ns string, paths []string, end ResultsEnd) (SentResults, error)
	// ResultsIn is what the router has at or below paths, as far as this device read the feed, and this disk has not. again: somebody
	// asks for them anew, so those that were deleted here come once more.
	ResultsIn(ns string, paths []string, again bool) MissingResults
}

// ResultsEnd is the end of the command whose results are sent.
type ResultsEnd struct {
	At int64 // ms
	// Bad: it did not end by itself and well, so what it wrote last can be half of a file.
	Bad bool
	// On: a command can still write there, this one or another one. Then only what stood still for dataSettleMs goes.
	On bool
}

// ResultRefusal is why a path is no result, "" when it is one.
type ResultRefusal string

const (
	ResultOutside   ResultRefusal = "outside" // it is not in the project, or the disk opens something else by this name
	ResultGit       ResultRefusal = "git"
	ResultPrivate   ResultRefusal = "private"
	ResultBuiltin   ResultRefusal = "builtin"
	ResultRule      ResultRefusal = "rule"
	ResultProtected ResultRefusal = "protected"
	ResultLink      ResultRefusal = "link"
	ResultRepo      ResultRefusal = "repository" // a git repository of its own
)

// SentResults are the named paths of a command after a SendResults.
type SentResults struct {
	// Named are the paths as this disk spells them, a folder with "/" at its end.
	Named []string
	// Files and Bytes are what the router has of them.
	Files, Bytes int64
	Stays        []JobResultFile
	// Waits: something is still to go, so it has to be asked again.
	Waits bool
	// Seq is the commit from which on the router has all of Files.
	Seq int64
}

// MissingResults are the results that are not on a disk: how many, and the first one with the rule of its warning. "" is one that
// is on its way, ResultBusy one that waits for a command here, ResultDeleted one that was here.
type MissingResults struct {
	Count int    `json:"count"`
	Path  string `json:"path"`
	Size  int64  `json:"size"` // of all of them
	Rule  string `json:"rule,omitempty"`
	// Here is how many files of the router at or below the paths this disk has, and Coming how many of Count are on their way.
	Here   int `json:"-"`
	Coming int `json:"-"`
}

const (
	// ResultBusy is the rule of a result that waits until the command that runs in its project here has ended.
	ResultBusy = "busy"
	// ResultDeleted is that of one that landed here and was deleted. It comes when somebody asks for it anew.
	ResultDeleted = "deleted"
	// ResultLinkHere and ResultFileHere are those of one on whose way a link or a file stands.
	ResultLinkHere = "link"
	ResultFileHere = "file_in_the_way"
)

// StaysHere is what the router does not have as it is on this disk, by path: Unsent, PendingPaths and DeletedHere together. dbs are the SQLite
// databases of that which wait for a program here, each under its own name, also where only its -wal was on the list. A start and
// the end of a job wait for none of them, since the program can run for days (jobs.md §13.4, §13.9). files are all others, with
// the folders of database servers.
func StaysHere(s interface {
	Unsent(ns string) (files []UnsentFile, whole bool)
	PendingPaths(ns string) []string
}, ns string) (files, dbs map[string]UnsentFile, whole bool) {
	list, whole := s.Unsent(ns)
	files, dbs = map[string]UnsentFile{}, map[string]UnsentFile{}
	for _, p := range s.PendingPaths(ns) {
		files[p] = UnsentFile{Path: p}
	}
	if s, ok := s.(SyncerInUse); ok { // of these nothing need have changed here
		for _, db := range s.InUseIn(ns, "") {
			dbs[db] = UnsentFile{Path: db, Database: true, Router: DatabaseOther}
		}
	}
	if s, ok := s.(SyncerDeletes); ok {
		for _, p := range s.DeletedHere(ns, "") {
			files[p] = UnsentFile{Path: p, Held: true, Deleted: true}
		}
	}
	for _, f := range list {
		if !f.Database || f.Held {
			files[f.Path] = f
			continue
		}
		if db, part := DatabasePart(f.Path); part {
			f.Path = db
		}
		f.Unfinished = f.Unfinished || dbs[f.Path].Unfinished
		dbs[f.Path] = f
	}
	for db := range dbs {
		delete(files, db)
		changes, _ := DatabaseParts(db)
		for _, p := range changes {
			delete(files, p)
		}
	}
	return files, dbs, whole
}

// FirstNames are the first two of count names, as a person says a list, and how many more there are. names can hold fewer than
// that: a message names only the first files of a list.
func FirstNames(names []string, count int) string {
	names = names[:min(len(names), 2)]
	if more := count - len(names); more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names, ", "), more)
	}
	return strings.Join(names, " and ")
}

// DataInUse is implemented by a data layer that knows for which programs the versions wait that came here. It is asked for by a type
// assertion.
type DataInUse interface {
	// DatabasesInUse are the SQLite databases in the project of folder that a program here has open while a newer version of them waits
	// for its place, or a killed one left in the middle of a change (Unfinished), sorted by name. others: the version of something else
	// waits there too. A big file is often one of a folder that is only whole with all of its files, and then the whole folder is
	// something else.
	DatabasesInUse(ctx context.Context, spaceID, folder string) (dbs []UnsentFile, others bool)
}

// FreshData is what a start and the end of a job ask the data layer.
type FreshData interface {
	// Said looks once more at the folder and returns when the router has answered every change of that look: the files at or
	// below it that it does not know yet, those of Input first, then the newest first. An error when that is in doubt: no
	// connection, a look that failed, an answer that did not come.
	Said(ctx context.Context, spaceID, folder string) ([]FreshFile, error)
}
