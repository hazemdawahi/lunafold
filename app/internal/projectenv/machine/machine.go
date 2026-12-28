// Package machine is what the parts of projectenv share: the machine that a project is made ready on, how a program is
// started there, and the words of a step (contracts/environment.md §3).
package machine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Machine is the machine as its caller gives it. Every field but Busy is required.
type Machine struct {
	// Data is the folder of the volume: tools, services, records and logs live below it (§3.1).
	Data string
	// User is the id of the agents' user, who runs every program and owns all that a program makes.
	User int
	// Run starts a program as that user and waits for its end; Exec makes one. The parts of projectenv call Do.
	Run func(ctx context.Context, c Command) error
	// HTTP fetches the archives of tools.
	HTTP *http.Client
	// Free is the free and the whole space of the disk that dir is on.
	Free func(dir string) (free, total int64, err error)
	Now  func() time.Time
	// Busy says whether something of this project runs here, an agent or a program that one left: then nothing that is there
	// is made again. nil means yes.
	Busy func() bool
	// Computer makes the machine a person's own computer (§11.4); nil is a server.
	Computer *Computer
}

// Computer is what is different on a person's own computer. The managers keep their own caches there, no database starts and
// no .lunafold/setup.sh runs, and an install never works in the project's own folder.
type Computer struct {
	// Packages says what may be done for a unit now, by its folder and its manager, and makes the copy that the install works
	// in. It is asked once for each unit, before the unit's tools come.
	Packages func(ctx context.Context, folder, manager string) (Allowed, error)
}

// Allowed is what may be done for a unit on a computer.
type Allowed struct {
	// Copy is a folder with the project's files as an install may read them. Nothing but the install writes to it, and to the
	// folder that it lies in. "" when no packages come now.
	Copy  string
	There bool // the packages are here already: only the tools come
	// Whole: the copy has all files of the project, and the project's own part of the install runs. Else it has only what
	// names the packages.
	Whole bool
	// Replace is asked at the end, when the new packages stand ready: whether those that are there make way for them. nil: no.
	Replace func() bool
	// NoScripts: the computer that has the packages runs no install scripts.
	NoScripts bool
	Bytes     int64     // the size of the packages on a computer that has them; 0: not known
	At        time.Time // when that computer installed them; zero: the owner asked for them now
}

// With is m with dir first on the PATH of every program.
func (m Machine) With(dir string) Machine {
	run := m.Run
	m.Run = func(ctx context.Context, c Command) error {
		c.Path = append(append([]string{}, c.Path...), dir)
		return run(ctx, c)
	}
	return m
}

// Command is one program. No secret goes into Args or Env, which every program of the same user can read: Stdin takes it.
type Command struct {
	Name  string // its log is <Name>.log: lower case letters, digits and dashes
	Dir   string // absolute
	Args  []string
	Path  []string // folders put before the PATH that the caller gave
	Env   []string // on top of the environment that the caller gave
	Stdin []byte
	// Input is the standard input instead of Stdin, for what is too big to hold.
	Input io.Reader
	// Stdout gets the program's standard output instead of the log.
	Stdout interface{ Write([]byte) (int, error) }
	Limit  time.Duration // required
	// Idle ends it with ErrIdle when it does nothing for so long: it writes nothing and hardly uses a processor. 0 is never.
	Idle time.Duration
	Room int64 // what it may need on the disk, beside the reserve
	// Lasts is a database: it is not among the programs that end first when the memory runs out.
	Lasts bool
}

// ErrIdle is the end of a program that did nothing any more (Command.Idle).
var ErrIdle = errors.New("nothing happened for a while, so it was stopped: it waits for a server that does not answer, or never ends")

// State is how a step stands.
type State string

const (
	Running State = "running"
	Made    State = "made"  // done now; of a database: it is new and empty
	There   State = "there" // nothing was to do
	Failed  State = "failed"
)

// Step is one thing that is made ready, in words for the person. It never holds a value of the project.
type Step struct {
	What   string // "Node 22", "Packages (npm)", "Postgres"
	Folder string // of the unit, "" for the project's own
	State  State
	Why    string // of a failure: one line, at most ProjectWordsMax characters
	Old    bool   // packages that are older than the project's files, since something works there (deps.Done)
	Took   time.Duration
	// Err is the failure itself, on a computer only: who asks tells a full disk from a program that failed.
	Err error
}

// NoRoom is the refusal of a step that would leave less than the reserve free.
type NoRoom struct {
	Dir              string
	Free, Need, Keep int64
}

func (e *NoRoom) Error() string {
	gb := func(n int64) float64 { return float64(n) / 1e9 }
	if e.Need > 0 {
		return fmt.Sprintf("not enough room: this needs about %.1f GB, the disk has %.1f GB free, and %.1f GB stay free",
			gb(e.Need), gb(e.Free), gb(e.Keep))
	}
	return fmt.Sprintf("not enough room: the disk has %.1f GB free, and %.1f GB stay free", gb(e.Free), gb(e.Keep))
}

// Room refuses with a *NoRoom when need bytes more on the disks of Data and dir would touch the reserve of one of them.
func (m Machine) Room(need int64, dir string) error {
	for _, d := range []string{m.Data, dir} {
		free, total, err := m.Free(d)
		if err != nil {
			return err
		}
		if keep := contract.DiskReserve(total); free-need < keep {
			return &NoRoom{Dir: d, Free: free, Need: need, Keep: keep}
		}
	}
	return nil
}

// MakeRoom is Room, after the managers' caches were emptied when there is none.
func (m Machine) MakeRoom(ctx context.Context, need int64, dir string) error {
	err := m.Room(need, dir)
	var full *NoRoom
	if errors.As(err, &full) && m.emptyCaches(ctx) {
		return m.Room(need, dir)
	}
	return err
}

// Do runs c when there is room for it, and ends it when the disk falls to its reserve meanwhile. Every program of
// projectenv that may need room is started by it.
func (m Machine) Do(ctx context.Context, c Command) error {
	if err := m.MakeRoom(ctx, c.Room, c.Dir); err != nil {
		return err
	}
	done, err := m.lock(ctx, cachesLock, lockShared, true)
	if err != nil {
		return err
	}
	err = m.watched(ctx, c)
	done()
	var full *NoRoom
	if errors.As(err, &full) {
		m.emptyCaches(ctx) // what the program fetched lies there too
	}
	return err
}

func (m Machine) watched(ctx context.Context, c Command) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go func() {
		t := time.NewTicker(ProjectRoomCheckMs * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				var full *NoRoom
				if errors.As(m.Room(0, c.Dir), &full) {
					stop(full)
					return
				}
			}
		}
	}()
	err := m.Run(ctx, c)
	var full *NoRoom
	if err != nil && errors.As(context.Cause(ctx), &full) {
		return full
	}
	return err
}

// cachesLock is held together by the programs that may use the managers' caches, and alone by the one that empties them.
const cachesLock = "caches"

// emptyCaches takes away what the managers can fetch again, unless a program of Do works with it now. Go's cache stays: its
// packages are used from there.
func (m Machine) emptyCaches(ctx context.Context) bool {
	caches := filepath.Join(m.Data, "tools", "cache")
	if _, err := os.Lstat(caches); err != nil {
		return false
	}
	unlock, err := m.lock(ctx, cachesLock, lockAlone, false)
	if err != nil {
		return false
	}
	defer unlock()
	return m.Clean(ctx, Command{Name: "tools", Dir: m.Data, Args: []string{"sh", "-c",
		`cd "$1" && for d in *; do [ "$d" = go ] || rm -rf "$d" || exit 1; done`, "sh", caches}}) == nil
}

// Ask runs a program that only answers, and returns what it wrote to its standard output, at most ProjectAnswerMaxBytes of it.
// It works on a full disk too, so what is there stays usable.
func (m Machine) Ask(ctx context.Context, c Command) (string, error) {
	out := &answer{}
	c.Stdout, c.Limit = out, ProjectAskLimitMs*time.Millisecond
	err := m.Run(ctx, c)
	return strings.TrimSpace(out.String()), err
}

type answer struct{ strings.Builder }

func (a *answer) Write(p []byte) (int, error) {
	_, _ = a.Builder.Write(p[:max(0, min(len(p), ProjectAnswerMaxBytes-a.Len()))])
	return len(p), nil
}

// Clean runs a program that takes away what a failed step left: also on a full disk, and after the end of ctx.
func (m Machine) Clean(ctx context.Context, c Command) error {
	c.Limit = ProjectCleanLimitMs * time.Millisecond
	return m.Run(context.WithoutCancel(ctx), c)
}

// Folder is the folder of a unit, folder with slashes below root, when it is there and no part of it below root is a link.
func Folder(root, folder string) (string, error) {
	at := root
	for _, part := range strings.Split(folder, "/") {
		if part == "" && folder == "" {
			break
		}
		if !filepath.IsLocal(part) || part == "." {
			return "", &os.PathError{Op: "open", Path: folder, Err: syscall.EINVAL}
		}
		at = filepath.Join(at, part)
		if st, err := os.Lstat(at); err != nil {
			return "", err
		} else if !st.IsDir() {
			return "", &os.PathError{Op: "open", Path: folder, Err: syscall.ENOTDIR}
		}
	}
	return at, nil
}

// Open opens a file of the project of any size: through the root, so that no link leads out of it, and never waiting on a
// pipe.
func Open(project *os.Root, name string) (*os.File, error) {
	f, err := project.OpenFile(filepath.FromSlash(name), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, &os.PathError{Op: "open", Path: name, Err: errors.New("not a regular file")}
	}
	return f, nil
}

// UserFolder makes <Data>/<name> for the agents' user and returns its path. What is below it a program of that user makes:
// this process may be root, and the user could put a link there.
func (m Machine) UserFolder(name string, mode os.FileMode) (string, error) {
	dir := filepath.Join(m.Data, name)
	if err := os.Mkdir(dir, mode); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", &os.PathError{Op: "open", Path: dir, Err: syscall.ENOTDIR}
	}
	if os.Getuid() == 0 {
		return dir, os.Lchown(dir, m.User, m.User)
	}
	return dir, nil
}

// State is the folder of this package's own records, which the agents' user cannot enter when this process is root.
func (m Machine) State() (string, error) {
	dir := filepath.Join(m.Data, "state", "project")
	return dir, os.MkdirAll(dir, 0o700)
}

// Lock waits until nobody else, in this process or another one on this volume, holds the name, which is a safe file name.
func (m Machine) Lock(ctx context.Context, name string) (unlock func(), err error) {
	return m.lock(ctx, name, lockAlone, true)
}

// lock takes the lock of a name: alone (lockAlone), or with others (lockShared).
func (m Machine) lock(ctx context.Context, name string, how int, wait bool) (unlock func(), err error) {
	dir, err := m.State()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, name+".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := flock(f, how)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !wait || !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, &os.PathError{Op: "flock", Path: f.Name(), Err: err}
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, context.Cause(ctx)
		case <-time.After(100 * time.Millisecond):
		}
	}
}
