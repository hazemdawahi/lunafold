package databases

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// State is how Docker stands on this computer.
type State int

const (
	NotHere   State = iota // no program, or its address is another machine's
	Closed                 // the program is here, and nothing answers at its address
	NoRight                // this person may not open the address
	NoCompose              // it runs, without Compose. Docker's first start brings it: only a second look believes it
	Runs
)

// Docker is this computer's Docker at one look. Its address changes with its first start, so each look asks anew.
type Docker struct {
	State   State
	Program string // the program itself, behind every link: its folder goes first on the PATH, for the helpers that lie beside it
	Socket  string
	App     bool   // Docker Desktop is here, so `open -a Docker` opens it
	found   string // the folder where the program was found, maybe as a link
	names   bool   // its Compose can say the files of env_file without opening one
}

const (
	logName  = "databases" // the log of pull, up, rm and stop alone
	askName  = "docker"    // the log of the questions, which has none of their answers
	askLimit = contract.ProjectServiceAskMs * time.Millisecond
)

// Find looks for Docker on path, the owner's PATH, and at its usual places.
func Find(ctx context.Context, m machine.Machine, path []string, home string) (d Docker) {
	if App != "" {
		_, err := filepath.EvalSymlinks(App)
		d.App = err == nil
	}
	var loose bool
	if d.Program, d.found, loose = program(path, home); d.Program == "" {
		if loose && wsl() { // Docker Desktop for Windows links its program into WSL2 while it runs
			d.State = Closed
		}
		return d
	}
	host, err := m.Ask(ctx, d.quiet(m.Data, nil, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}"))
	socket, own := strings.CutPrefix(host, "unix://")
	if err != nil || !own || !filepath.IsAbs(socket) {
		return d
	}
	d.Socket = socket
	if d.State = ping(ctx, socket); d.State != Runs {
		return d
	}
	said, err := m.Ask(ctx, d.quiet(m.Data, nil, "compose", "version"))
	if err != nil {
		d.State = NoCompose
	}
	d.names = namesRe.MatchString(said)
	return d
}

// namesRe is Compose 5.0 or later. From 2.35 on it takes --no-env-resolution too, but it opens the files all the same and does
// not say their names.
var namesRe = regexp.MustCompile(`version v?(?:[5-9]|[1-9][0-9]+)\.`)

// program is the first of Places that is there with the folder where it was found, "" for none. loose: a link was there that
// leads nowhere.
func program(path []string, home string) (at, found string, loose bool) {
	for _, place := range Places {
		dirs, name := path, place
		if at := inHome(place, home); filepath.IsAbs(at) {
			dirs, name = []string{filepath.Dir(at)}, filepath.Base(at)
		}
		for _, dir := range dirs {
			if !filepath.IsAbs(dir) {
				continue
			}
			link := filepath.Join(dir, name)
			if at, err := exec.LookPath(link); err == nil {
				if at, err = filepath.EvalSymlinks(at); err == nil {
					return at, dir, false
				}
			} else if _, err := os.Readlink(link); err == nil {
				_, err := os.Stat(link)
				loose = loose || errors.Is(err, fs.ErrNotExist)
			}
		}
	}
	return "", "", loose
}

// wsl reports whether this Linux runs in WSL2.
var wsl = func() bool {
	b, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return strings.Contains(strings.ToLower(string(b)), "microsoft")
}

// ping asks Docker itself whether it runs. No word of its program is read for that.
func ping(ctx context.Context, socket string) State {
	ctx, cancel := context.WithTimeout(ctx, askLimit)
	defer cancel()
	c := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/_ping", nil)
	if err != nil {
		return Closed
	}
	res, err := c.Do(req)
	if errors.Is(err, fs.ErrPermission) {
		return NoRight
	} else if err != nil {
		return Closed
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Closed
	}
	return Runs
}

// quiet is a question to Docker's program in dir. What it writes to its standard error goes nowhere: Compose puts values of a
// .env into its errors, and machine.Machine would write them into a log. stdin may have a password.
func (d Docker) quiet(dir string, stdin []byte, args ...string) machine.Command {
	return machine.Command{Name: askName, Dir: dir, Path: d.path(), Env: d.host(), Stdin: stdin,
		Args: append([]string{"/bin/sh", "-c", `exec "$@" 2>/dev/null`, "sh", d.Program}, args...)}
}

// host names in each call the Docker that Find asked: he can change the context to another machine at any moment.
func (d Docker) host() []string {
	if d.Socket == "" { // the question for it
		return nil
	}
	return []string{"DOCKER_HOST=unix://" + d.Socket}
}

// path goes first on the PATH of each call: the folder of the program itself, where its helpers lie, and the one of its link.
func (d Docker) path() []string {
	at := filepath.Dir(d.Program)
	if d.found == "" || d.found == at {
		return []string{at}
	}
	return []string{at, d.found}
}

// ended is why a call failed: the end of ctx, ErrClosed when Docker does not answer any more, else err.
func (d Docker) ended(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if ping(ctx, d.Socket) != Runs {
		return ErrClosed
	}
	return err
}

// inspected is a container as `docker container inspect` says it.
type inspected struct {
	ID           string `json:"Id"`
	Name         string
	RestartCount int
	State        struct {
		Running               bool
		StartedAt, FinishedAt time.Time // the year 1: never
	}
	Config struct {
		Image  string // by its name, while the list has a number once the tag moved on
		Labels map[string]string
	}
	HostConfig struct {
		PortBindings map[string][]struct{ HostPort string } // also of one that does not run
	}
	Mounts []struct{ Type, Name string }
}

// Containers are all that Docker has here, with one question for all. An error may be ErrClosed.
func (d Docker) Containers(ctx context.Context, m machine.Machine) ([]Container, error) {
	ids, err := m.Ask(ctx, d.quiet(m.Data, nil, "container", "ls", "-aq"))
	if err != nil {
		return nil, d.ended(ctx, err)
	}
	if ids == "" {
		return nil, nil
	}
	// One that went away meanwhile makes this end with 1, and the others are said.
	out, err := m.Ask(ctx, d.quiet(m.Data, nil, append([]string{"container", "inspect"}, strings.Fields(ids)...)...))
	var said []inspected
	if bad := json.Unmarshal([]byte(out), &said); bad != nil {
		return nil, d.ended(ctx, cmp.Or(err, errOdd))
	} else if err != nil {
		if err := d.ended(ctx, nil); err != nil {
			return nil, err
		}
	}
	all := make([]Container, 0, len(said))
	for _, one := range said {
		all = append(all, one.container())
	}
	return all, nil
}

// errOdd has nothing of the answer in it.
var errOdd = errors.New("Docker's answer has another form")

func (one inspected) container() Container {
	label := func(name string) string { return one.Config.Labels["com.docker.compose."+name] }
	c := Container{ID: one.ID, Name: strings.TrimPrefix(one.Name, "/"), Project: label("project"), Dir: label("project.working_dir"),
		Running: one.State.Running, Restarts: one.RestartCount, Started: one.State.StartedAt, Finished: one.State.FinishedAt}
	if label("oneoff") != "True" { // that is a `docker compose run db psql`, not the database
		c.Service = label("service")
	}
	files, env := label("project.config_files"), label("project.environment_file")
	if files != "" && files != "-" {
		c.Files = strings.Split(files, ",")
	}
	c.EnvFile = env != "" && (files != "-" || env != "/dev/null") // that one is Lunafold's own start
	inside := 0
	if t := ofImage(one.Config.Image); t != nil {
		c.Kind, inside = t.kind, t.port
	}
	if dir := one.Config.Labels["com.supabase.cli.workdir"]; dir != "" {
		c.Kind, c.Dir, c.Service, c.Files, inside = contract.DatabaseSupabase, dir, "", []string{filepath.Join(dir, "supabase", "config.toml")}, 0
	}
	for port, bound := range one.HostConfig.PortBindings {
		for _, b := range bound {
			if n, err := strconv.Atoi(b.HostPort); err == nil && n > 0 && strings.HasSuffix(port, "/tcp") && !slices.Contains(c.Ports, n) {
				c.Ports = append(c.Ports, n)
				if port == strconv.Itoa(inside)+"/tcp" {
					c.Port = n
				}
			}
		}
	}
	slices.Sort(c.Ports)
	for _, mount := range one.Mounts {
		if mount.Type == "volume" {
			c.Volumes = append(c.Volumes, mount.Name)
		}
	}
	return c
}

// Read asks Compose, for at most databaseReadMs (else ErrSlow). files are absolute, in the note's order. No file that an env_file
// names is opened: the caller looks at those of its service (EnvFiles), then ReadEnv has them read. An error is an *Error, ErrSlow
// or the end of ctx, and has no word of Compose: its own have values of the .env.
func (d Docker) Read(ctx context.Context, m machine.Machine, files []string) (Config, error) {
	env := false
	for _, f := range files {
		text, err := readFile(f)
		if err != nil {
			return Config{}, &Error{Kind: restore.NotRead, File: filepath.Base(f)}
		}
		env = env || strings.Contains(text, "env_file")
		if another(text) || env && !d.names {
			return Config{}, &Error{Kind: restore.AsksMore, What: restore.AnotherFile, File: filepath.Base(f)}
		}
	}
	if env {
		if c, err := d.config(ctx, m, files, "--no-env-resolution"); err != nil || len(envFiles(c.Dir, c.whole())) > 0 {
			return c, err
		}
	}
	return d.config(ctx, m, files)
}

// ReadEnv is c with what its environment files say. Compose opens those of every service for it, so none of them is asked for when
// one is no plain file or too big. An error is one of Read's.
func (d Docker) ReadEnv(ctx context.Context, m machine.Machine, files []string, c Config) (Config, error) {
	for _, f := range envFiles(c.Dir, c.whole()) {
		if st, err := os.Lstat(f); err == nil && (!st.Mode().IsRegular() || st.Size() > contract.JsonBodyMaxBytes) {
			return Config{}, &Error{Kind: restore.AsksMore, What: restore.AnotherFile, File: c.file}
		}
	}
	return d.config(ctx, m, files)
}

// config is Compose's own answer. An error is one of Read's.
func (d Docker) config(ctx context.Context, m machine.Machine, files []string, more ...string) (Config, error) {
	c := Config{Dir: filepath.Dir(files[0]), file: filepath.Base(files[0])}
	args := []string{"compose", "--profile", "*", "--project-directory", c.Dir}
	for _, f := range files {
		args = append(args, "-f", f)
	}
	args = append(append(append(args, "config"), more...), "--format", "json")
	// Compose fills in every variable that it has, and the caller's can be more than HOME and PATH.
	call := d.quiet(m.Data, nil)
	call.Args = append([]string{"/bin/sh", "-c", `exec /usr/bin/env -i HOME="$HOME" PATH="$PATH" DOCKER_HOST="$DOCKER_HOST" "$@" 2>/dev/null`, "sh",
		"COMPOSE_EXPERIMENTAL_GIT_REMOTE=0", "COMPOSE_EXPERIMENTAL_OCI_REMOTE=0", d.Program}, args...)
	out := &answer{}
	call.Stdout, call.Limit = out, readLimit
	switch err := m.Run(ctx, call); {
	case ctx.Err() != nil:
		return Config{}, context.Cause(ctx)
	case errors.Is(err, context.DeadlineExceeded):
		return Config{}, ErrSlow
	case err != nil || out.over:
		return Config{}, &Error{Kind: restore.NotRead, File: c.file}
	}
	json := needs.Secret(out.text.String())
	c.json = &json
	return c, nil
}

// answer keeps at most projectAnswerMaxBytes.
type answer struct {
	text strings.Builder
	over bool
}

func (a *answer) Write(p []byte) (int, error) {
	if a.over = a.over || a.text.Len()+len(p) > contract.ProjectAnswerMaxBytes; !a.over {
		a.text.Write(p)
	}
	return len(p), nil
}

// readFile reads a plain file of the project, "" for one that is too big for a Compose file.
func readFile(name string) (string, error) {
	st, err := os.Stat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() > contract.JsonBodyMaxBytes {
		return "", cmp.Or(err, errOdd)
	}
	b, err := os.ReadFile(name)
	return string(b), err
}

// Free refuses with an *Error when somebody has x's port, or something of its names is here already: his own (restore.IsHere), or
// one of another folder or project (restore.NameTaken), which his `docker compose up` in x's folder would make anew or fail at.
// Which of his own databases were here before, and which project has a port by a wish, the caller knows. Another error, such as
// ErrClosed, says nothing of x.
func (d Docker) Free(ctx context.Context, m machine.Machine, x Description, all []Container) error {
	if slices.ContainsFunc(all, func(c Container) bool { return slices.Contains(c.Ports, x.Port) }) {
		return &Error{Kind: restore.PortTaken}
	}
	if conn, err := Dial(ctx, x.Port); err == nil {
		conn.Close()
		return &Error{Kind: restore.PortTaken}
	}
	name, taken := cmp.Or(x.Container, x.Project+"-"+x.Service+"-1"), false // as Compose calls it
	for _, c := range all {
		if c.Service == x.Service && sameFolder(c.Dir, x.Dir) {
			return &Error{Kind: restore.IsHere}
		}
		taken = taken || c.Name == name || c.Project == x.Project && !sameFolder(c.Dir, x.Dir)
	}
	if taken {
		return &Error{Kind: restore.NameTaken}
	}
	if len(x.Volumes) == 0 {
		return ctx.Err()
	}
	// It says those that are here, and ends with 1 when one is not.
	out, err := m.Ask(ctx, d.quiet(m.Data, nil, append([]string{"volume", "inspect"}, x.Volumes...)...))
	if gone := d.ended(ctx, nil); gone != nil {
		return gone
	}
	var here []struct{ Labels map[string]string }
	if bad := json.Unmarshal([]byte(out), &here); bad != nil {
		return cmp.Or(err, errOdd)
	}
	for _, volume := range here {
		if project := volume.Labels["com.docker.compose.project"]; project != "" && project != x.Project {
			return &Error{Kind: restore.NameTaken}
		}
	}
	if len(here) > 0 {
		return &Error{Kind: restore.IsHere}
	}
	return nil
}

// compose is a call with x's description. Without --env-file a COMPOSE_PROJECT_NAME of the project's .env would win over the
// name that was checked.
func (d Docker) compose(m machine.Machine, x Description, json *needs.Secret, limit time.Duration, args ...string) machine.Command {
	return machine.Command{Name: logName, Dir: m.Data, Path: d.path(), Env: d.host(), Stdin: []byte(*json), Limit: limit,
		Args: append([]string{d.Program, "compose", "--project-directory", x.Dir, "--env-file", "/dev/null", "-f", "-"}, args...)}
}

// container does something with one container by its number: by its name it could be one that he made in the last second.
func (d Docker) container(m machine.Machine, what, id string) machine.Command {
	return machine.Command{Name: logName, Dir: m.Data, Path: d.path(), Env: d.host(), Limit: startLimit, Args: []string{d.Program, "container", what, id}}
}

// Fetch brings the image of x when it is not here. It may be called again. An error is an *Error, a *machine.NoRoom, ErrClosed or
// the end of ctx.
func (d Docker) Fetch(ctx context.Context, m machine.Machine, x Description) error {
	if _, err := m.Ask(ctx, d.quiet(m.Data, nil, "image", "inspect", "--format", "{{.Id}}", x.Image)); err == nil {
		return nil
	} else if err := d.ended(ctx, nil); err != nil {
		return err
	}
	c := d.compose(m, x, x.json, contract.HomebrewInstallTimeoutMs*time.Millisecond, "pull", x.Service)
	c.Room = contract.DatabaseRoomBytes
	err := m.Do(ctx, c)
	var full *machine.NoRoom
	if err == nil || errors.As(err, &full) {
		return err
	}
	return d.ended(ctx, &Error{Kind: restore.NotFetched, Said: machine.Why(err)})
}

const startLimit = contract.ProjectServiceStartMs * time.Millisecond

// A test changes these two: it waits less for an answer that does not come, and longer for a computer that is busy.
var (
	answerLimit = startLimit
	readLimit   = contract.DatabaseReadMs * time.Millisecond
)

// Start makes the container and waits until it answers, at most projectServiceStartMs. The caller wrote down that it begun.
// What runs and is only slow stays (restore.NoAnswer); what does not run is stopped. An error is an *Error, or one that says
// nothing of x, such as ErrClosed and the end of ctx: the next look finds what is there.
func (d Docker) Start(ctx context.Context, m machine.Machine, x Description) error {
	// Without --no-recreate one that he made in the last second would be made anew.
	up := func(json *needs.Secret) error {
		return m.Run(ctx, d.compose(m, x, json, startLimit, "up", "-d", "--no-deps", "--no-build", "--pull", "never", "--no-recreate", x.Service))
	}
	if err := up(x.json); err != nil {
		own, err2 := d.own(ctx, m, x)
		if err2 != nil {
			return err2
		}
		// Ours, and it never ran: maybe Docker has no ::1 here. Docker does not take it away when it runs meanwhile.
		if x.four != nil && own.ID != "" && own.Files == nil && own.Started.IsZero() {
			if m.Run(ctx, d.container(m, "rm", own.ID)) == nil {
				err = up(x.four)
			}
			if err != nil {
				if own, err2 = d.own(ctx, m, x); err2 != nil {
					return err2
				}
			}
		}
		if err != nil && !own.Running {
			return &Error{Kind: restore.StartRefused, Said: machine.Why(err)}
		}
	}
	for end := time.Now().Add(answerLimit); ; {
		if Ask(ctx, x.Kind, x.Port) == Answers {
			return nil
		}
		if time.Now().After(end) {
			break
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(contract.ProjectReadyPollMs * time.Millisecond):
		}
	}
	own, err := d.own(ctx, m, x)
	switch {
	case err != nil:
		return err
	case own.Running && own.Restarts == 0:
		return &Error{Kind: restore.NoAnswer} // to stop a server that still makes its folder can break it for good
	case own.ID != "" && own.Files == nil: // a Postgres that cannot start would be started again for ever. Its log stays
		_ = m.Clean(ctx, d.container(m, "stop", own.ID))
	}
	return &Error{Kind: restore.NotStarted}
}

// own is x's container as it is now, or an empty one.
func (d Docker) own(ctx context.Context, m machine.Machine, x Description) (Container, error) {
	all, err := d.Containers(ctx, m)
	c, _ := Own(all, x.Dir, x.Service)
	return c, err
}
