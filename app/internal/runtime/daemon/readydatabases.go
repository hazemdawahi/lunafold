package daemon

import (
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// The databases of projects on a computer that joined (environment.md §11.7). What Docker is asked stands in
// runtime/databases, and Homebrew's databases in homebrew/service.go.

// readyDatabases is a part of state/ready.json.
type readyDatabases struct {
	// Databases are the wishes: each noted database of a project in use, by wishKey.
	Databases map[string]wish `json:"databases,omitempty"`
	// Formulae are the databases of Homebrew that ran as a service on another computer, by their names.
	Formulae map[string]start `json:"formulae,omitempty"`
	// Own are the kinds of database that were here before Lunafold installed anything (databases.Had), written once in begin.
	Own []contract.DatabaseKind `json:"own"`
	// Began is the time of begin. Whole: a look had the lists of all computers and the files of all projects in use, and wrote
	// their wishes. Both shut the door.
	Began time.Time `json:"began,omitzero"`
	Whole bool      `json:"whole,omitempty"`
}

// wish is a database that is to run here once.
type wish struct {
	contract.ListedDatabase
	Project string `json:"project"` // projectKey
	start
}

// start is how far a database is.
type start struct {
	State startState `json:"state"`
	Since time.Time  `json:"since,omitzero"` // of the state: the quiet line stands for computerProjectDays after isUp
	// Of a failure, for its line. Failed is why. Next is when a fetch is tried again. Slow counts the reads that ran out of time.
	Failed restore.Kind `json:"why,omitempty"`
	Said   string       `json:"said,omitempty"`
	Times  int          `json:"times,omitempty"`
	Next   time.Time    `json:"next,omitzero"`
	Slow   int          `json:"slow,omitempty"`
	Of     string       `json:"of,omitempty"` // the files that Slow is of
	Port   int          `json:"port,omitempty"`
	// Empty: Lunafold started it, so nothing was in it.
	Empty bool `json:"empty,omitempty"`
	// Brought: Lunafold's own install brought the formula. Another one that is here is the owner's.
	Brought bool `json:"brought,omitempty"`
	// Taken is the database of another project that has the port.
	Taken *taken `json:"taken,omitempty"`
}

// taken is a database that stands where another one wants to be.
type taken struct {
	Project string   `json:"project"` // projectKey
	Files   []string `json:"files"`   // absolute
	Service string   `json:"service"`
}

type startState string

const (
	isWaiting startState = "waits"  // nothing was made: each look goes through the steps again
	isBegun   startState = "begun"  // written before the one start
	isUp      startState = "up"     // it answered or ran here once: nothing is started, asked or said any more
	isFailed  startState = "failed" // the start failed: only its own container is asked, never started
	isOver    startState = "over"   // its port is another project's, the owner said no, or it is his: nothing starts
)

// wishKey is by the project, the first file and the service: another list with the same names the same database.
func wishKey(project string, d contract.ListedDatabase) string {
	return project + " " + d.Files[0] + " " + d.Service
}
