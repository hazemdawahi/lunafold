// Package services runs the databases of projects as ordinary programs of the agents' user, each at the address that the
// project has, on this machine's loopback only (contracts/environment.md §7). It connects to nothing else.
package services

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// Up is a service that answers.
type Up struct {
	// State is Made when the project's database is new and empty, else There.
	State machine.State
	// Notes are sentences for the agent: another version than the project asks for, an extension that is not here, a
	// database that another project uses too.
	Notes []string
}

// Start brings a service up for the project at root, or finds it up. It is safe to call at every start of a session. An
// error is a sentence for the agent, without the user, the password and the database of the address.
func Start(ctx context.Context, m machine.Machine, root string, s needs.Service) (Up, error) {
	title := s.Kind.Title()
	if s.Kind != needs.Postgres && s.Kind != needs.Redis || s.Port < 1 || s.Port > 65535 {
		return Up{}, fmt.Errorf("projectenv: no service %q on port %d", s.Kind, s.Port)
	}
	if s.Kind == needs.Redis {
		s.Database = strconv.Itoa(index(s))
	} else {
		s.User = cmp.Or(s.User, "postgres")
		s.Database = cmp.Or(s.Database, s.User)
	}
	limit := machine.ProjectServiceStartMs * time.Millisecond
	ctx, cancel := context.WithTimeoutCause(ctx, limit, fmt.Errorf("%s did not answer on port %d within %d seconds", title, s.Port, limit/time.Second))
	defer cancel()
	name := fmt.Sprintf("%s-%d", s.Kind, s.Port)
	unlock, err := m.Lock(ctx, name)
	if err != nil {
		return Up{}, err
	}
	defer unlock()
	all, err := m.UserFolder("services", 0o700)
	if err != nil {
		return Up{}, err
	}
	p := place{m: m, name: name, title: title, all: all, dir: filepath.Join(all, name), port: s.Port}
	var made bool
	var version string
	var notes []string
	if s.Kind == needs.Postgres {
		made, version, notes, err = p.postgres(ctx, s)
	} else {
		made, version, err = p.redis(ctx, s)
	}
	if err != nil {
		return Up{}, err
	}
	if a, h := major(s.Asked), major(version); a != "" && h != "" && a != h {
		notes = append(notes, fmt.Sprintf("The project asks for %s %s, and version %s runs here.", title, a, h))
	}
	other, err := p.others(root, s.Database)
	if err != nil {
		return Up{}, err
	}
	if other != "" {
		notes = append(notes, fmt.Sprintf("%s on port %d: %s on this machine has the same database, so both change the same data.", title, s.Port, other))
	}
	if made {
		return Up{State: machine.Made, Notes: notes}, nil
	}
	return Up{State: machine.There, Notes: notes}, nil
}

// place is one server: a kind of database on a port, with its folder <Data>/services/<name>.
type place struct {
	m                     machine.Machine
	name, title, all, dir string
	port                  int
}

// answer is what the port says.
type answer int

const (
	nobody   answer = iota // nothing listens
	waiting                // it comes up or goes down
	up                     // it lets the project in
	refused                // it runs, and does not let the project in
	stranger               // nothing that is known to be of this folder
)

// How a start script ends when it did not start anything and nothing is wrong.
const (
	exitFree  = 74 // no server of this folder lives; only mode "look" says so
	exitAlive = 75 // one lives, and does not answer yet, or not any more
)

// head begins the script that starts a server: $1 is its folder, $2 the mode. "start" goes on, "again" says why the server that was
// started has ended, "look" only looks. The server inherits the lock on descriptor 9 and so do its children: it is free
// when the last of them is gone, on every container that has the volume. A pid file cannot say that: after a hard stop
// its number belongs to somebody else.
const head = `umask 077
mkdir -p "$1" && cd "$1" && exec 9>>lock || exit 1
flock -n 9 || exit 75
[ "$2" = look ] && exit 74
[ "$2" = again ] && { tail -n 1 log >&2; exit 1; }
`

// bring asks until the project is let in, and starts the server when nobody is on the port. ask's words say who is there
// instead.
func (p place) bring(ctx context.Context, ask func() (answer, string, error), start func(mode string) error) error {
	mode := "start"
	for {
		a, words, err := ask()
		switch {
		case ctx.Err() != nil:
			return context.Cause(ctx)
		case err != nil:
			return err
		case a == up:
			return nil
		case a == refused:
			return errors.New(words)
		case a != waiting:
			now := mode
			if a == stranger {
				now = "look"
			}
			err := start(now)
			switch code := exitCode(err); {
			case ctx.Err() != nil:
				return context.Cause(ctx)
			case code == 0:
				mode = "again"
			case code == exitFree && held(ctx, p.port):
				return errors.New(words)
			case code == exitFree, code == exitAlive:
			case code > 0:
				return fmt.Errorf("%s does not start on port %d: %s", p.title, p.port, machine.Words(err))
			default:
				return err
			}
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// run runs a start script as the agents' user. new says that the server had no data, and has some now. A server that has its
// data starts on a full disk too.
func (p place) run(ctx context.Context, script string, c machine.Command, args ...string) (new bool, err error) {
	var out strings.Builder
	c.Name, c.Dir, c.Limit, c.Stdout = p.name, p.all, machine.ProjectServiceStartMs*time.Millisecond, &out
	c.Args, c.Lasts = append([]string{"sh", "-c", script, "sh", p.dir}, args...), true
	start := p.m.Run
	if _, err := os.Lstat(filepath.Join(p.dir, "data")); err != nil {
		c.Room, start = machine.ProjectServiceRoomBytes, p.m.Do
	}
	err = start(ctx, c)
	return strings.Contains(out.String(), "new"), err
}

func exitCode(err error) int {
	var e *exec.ExitError
	if err == nil {
		return 0
	}
	if errors.As(err, &e) {
		return e.ExitCode()
	}
	return -1
}

// held says whether something listens on the port, on one of the two loopback addresses.
func held(ctx context.Context, port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		conn, err := (&net.Dialer{Timeout: machine.ProjectServiceAskMs * time.Millisecond}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			_ = conn.Close()
			return true
		}
		var e net.Error
		if errors.As(err, &e) && e.Timeout() {
			return true
		}
	}
	return false
}

var (
	majorRe = regexp.MustCompile(`^\d{1,4}`)
	plainRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

func major(version string) string { return majorRe.FindString(version) }

// others writes down that the project at root uses the database, and names another project that does.
func (p place) others(root, database string) (string, error) {
	dir, err := p.m.State()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, p.name+".json")
	used := map[string][]string{}
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &used) != nil {
		used = map[string][]string{} // half a record says nothing
	}
	other := ""
	roots := slices.DeleteFunc(slices.Clone(used[database]), func(r string) bool {
		if _, err := os.Stat(r); r != root && err != nil {
			return true // that project is gone
		}
		return false
	})
	for _, r := range roots {
		if r != root && other == "" {
			other = "another project"
			if name := filepath.Base(r); plainRe.MatchString(name) {
				other = "the project " + name
			}
		}
	}
	if !slices.Contains(roots, root) {
		roots = append(roots, root)
	}
	if slices.Equal(roots, used[database]) {
		return other, nil
	}
	used[database] = roots
	b, err := json.Marshal(used)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path+".new", b, 0o600); err != nil {
		return "", err
	}
	return other, os.Rename(path+".new", path)
}

// ending asks each server to end: first cleanly, then in the way that its own recovery repairs at the next start. The
// process of a pid file is the server only when it works in the server's folder. $1 is the folder of the services, $2 and
// $3 are the tenths of a second until the second signal and until it gives up.
const ending = `soft=$2 hard=$3
end() {
	read -r pid 2>/dev/null <"$1" && [ "/proc/$pid/cwd" -ef "${1%/*}" ] || return 0
	kill -"$2" "$pid"
	n=0
	while [ "/proc/$pid/cwd" -ef "${1%/*}" ]; do
		n=$((n + 1))
		[ $n = "$soft" ] && kill -"$3" "$pid"
		[ $n = "$hard" ] && return 1
		sleep 0.1
	done
}
all=
for f in "$1"/postgres-*/data/postmaster.pid; do end "$f" INT QUIT & all="$all $!"; done
for f in "$1"/redis-*/data/redis.pid; do end "$f" TERM KILL & all="$all $!"; done
bad=0
for one in $all; do wait "$one" || bad=1; done
exit $bad
`

// Stop ends all services that Start started on this volume, cleanly, within ProjectServicesStopMs. A server that waits for
// a slow disk at that time ends when the disk answers: no signal reaches it before, and the error says so.
func Stop(ctx context.Context, m machine.Machine) error {
	all := filepath.Join(m.Data, "services")
	if _, err := os.Lstat(all); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	// Not through Do, which refuses every program on a full disk.
	const limit = machine.ProjectServicesStopMs
	err := m.Run(ctx, machine.Command{Name: "services-stop", Dir: m.Data, Limit: limit * time.Millisecond,
		Args: []string{"sh", "-c", ending, "sh", all, strconv.Itoa(limit / 200), strconv.Itoa(limit * 9 / 1000)}})
	if exitCode(err) > 0 {
		return errors.New("a database did not end in time, since the disk is slow: its own recovery brings it back at the next start")
	}
	return err
}

// Running are the servers that Start started on this volume, by the process ids that they wrote down: the name of each one's
// process. After a hard stop a number there can belong to somebody else, who has another name.
func Running(data string) map[int]string {
	out := map[int]string{}
	all, err := os.OpenRoot(filepath.Join(data, "services"))
	if err != nil {
		return out
	}
	defer all.Close()
	for files, name := range map[string]string{"postgres-*/data/postmaster.pid": "postgres", "redis-*/data/redis.pid": "redis-server"} {
		found, _ := fs.Glob(all.FS(), files)
		for _, f := range found {
			text, _ := needs.ReadFile(all, f) // the agents may write there
			pid, _, _ := strings.Cut(string(text), "\n")
			if n, err := strconv.Atoi(strings.TrimSpace(pid)); err == nil {
				out[n] = name
			}
		}
	}
	return out
}

// lines are the values of the lines "<key>=<value>" of a program's output.
func lines(out, key string) (values []string) {
	for l := range strings.Lines(out) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), key+"="); ok {
			values = append(values, v)
		}
	}
	return values
}
