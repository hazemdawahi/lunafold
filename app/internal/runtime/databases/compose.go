package databases

import (
	"errors"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// These are no reason for a line. The caller asks again at a later look, but for ErrNone.
var (
	ErrClosed = errors.New("Docker closed meanwhile")
	ErrSlow   = errors.New("Docker Compose did not read the file in time")
	// ErrNone: the files have no such service any more, or it has no port on this computer. That is no database here.
	ErrNone = errors.New("the Compose file has no such database")
)

// Error is why a database does not start: one line of environment.md §11.6. Said is in the words of machine.Why, and only
// for what Docker itself said of an image or a start, never of a file.
type Error struct {
	Kind restore.Kind
	What restore.What // of restore.AsksMore
	File string       // the Compose file by its name: "compose.yaml"
	Said string
}

func (e *Error) Error() string { return "databases: a database does not start" }

// Container is one that Docker has here, running or not.
type Container struct {
	ID, Name string
	// Kind is that of its image, or of Supabase's label; "" for one that the table does not have.
	Kind contract.DatabaseKind
	// Project, Dir and Service are Compose's name of the project, its folder and the service; Dir alone of Supabase.
	Project, Dir, Service string
	Files                 []string // absolute; nil when it was started with a description of Lunafold's own
	EnvFile               bool     // Compose was told another environment file
	Port                  int      // of its kind on this computer, in its settings; 0: none
	Ports                 []int    // all that its settings take on this computer, running or not
	Volumes               []string // by name
	Running               bool
	Restarts              int
	Started, Finished     time.Time // zero: never
}

// Config is what Compose says that a project's files mean. It has values of its .env, so it prints none: they stand behind a
// pointer, which no print follows.
type Config struct {
	Dir  string // the folder of the first file
	file string // its name
	json *needs.Secret
}

// Description is the small one of Lunafold's own that Compose gets for one database.
type Description struct {
	Kind         contract.DatabaseKind
	Dir, Service string
	Project      string // Compose's name of it
	Image        string
	Port         int
	Container    string   // container_name, "" for none
	Volumes      []string // their names in Docker
	json         *needs.Secret
	four         *needs.Secret // the same without ::1, nil when it has none
}
