// Package dockertest is a stand-in for Docker in tests: a program with prepared answers, and a small server on the socket that
// the program names. It proves which calls come and in which order, not that Docker understands them. No test meets the real one.
package dockertest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Call is one start of the program.
type Call struct {
	Args  []string
	Dir   string // where it ran
	Path  string // its PATH
	Stdin string // only of a call that reads one ("-f -")
	Env   []string
	// Files are those of Docker.Watch that were on the disk then, with what was in them.
	Files map[string]string
}

// Line is its arguments with blanks between them.
func (c Call) Line() string { return strings.Join(c.Args, " ") }

// Container is what the stand-in keeps of one; Containers and the calls give it back as Docker does.
type Container struct {
	ID, Name, Image   string
	Labels            map[string]string
	Ports             map[string]int // "5432/tcp": the port of this computer
	Volumes           []string
	State             string // "running", "exited", "created"
	Restarts          int
	Started, Finished time.Time
}

// Docker is the stand-in. Its fields may be changed under Change while a daemon uses it.
type Docker struct {
	T       testing.TB
	Program string // for databases.Apart and LUNAFOLD_TEST_DOCKER
	Socket  string

	mu         sync.Mutex
	dir        string
	calls      []Call
	engine     *http.Server
	Containers []*Container
	Images     []string // that are here
	Volumes    []string
	// VolumeOf is the project of a volume that Compose made, as its label says it.
	VolumeOf map[string]string
	// Configs are the answers of `compose config`, by the first file: Compose's own JSON. Another file ends with an error.
	Configs map[string]string
	// Bare are the answers with --no-env-resolution, where the environment files are only named; a file that is not in it has that
	// of Configs.
	Bare map[string]string
	// Watch are the files that each call notes.
	Watch []string
	// Fails are the ends of calls: the standard error and exit 1 for each call whose Line has the words.
	Fails map[string]string
	// During runs in the middle of a call whose Line has the words, before its answer.
	During map[string]func()
	// NoCompose: Docker's first start did not bring it yet.
	NoCompose bool
	// Compose is its version, "" is v5.6.1.
	Compose string
	// Host is the address of the context; "" is the socket.
	Host string
}

const script = `#!/bin/sh
D='%s'
c=$(mktemp -d "$D/call.XXXXXX") || exit 97
for a in "$@"; do printf '%%s\0' "$a"; done > "$c/args"
pwd > "$c/dir"
/usr/bin/env > "$c/env"
printf %%s "$PATH" > "$c/path"
case " $* " in *' -f - '*) /bin/cat > "$c/stdin" ;; esac
/usr/bin/curl -s --unix-socket "$D/c" "http://call/${c##*/}" > /dev/null || exit 98
/bin/cat "$c/out"
/bin/cat "$c/err" >&2
exit "$(/bin/cat "$c/code")"
`

// New makes one whose engine runs, in a folder with a short name: a socket's path has at most about 100 characters.
func New(t testing.TB) *Docker {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "lfd")
	if err != nil {
		t.Fatal(err)
	}
	d := &Docker{T: t, dir: dir, Program: filepath.Join(dir, "docker"), Socket: filepath.Join(dir, "s"), Configs: map[string]string{}, Bare: map[string]string{}, VolumeOf: map[string]string{},
		Fails: map[string]string{}, During: map[string]func(){}}
	if err := os.WriteFile(d.Program, []byte(fmt.Sprintf(script, dir)), 0o755); err != nil {
		t.Fatal(err)
	}
	calls := serve(t, filepath.Join(dir, "c"), d.answer)
	t.Cleanup(func() { calls.Close(); d.Close(); os.RemoveAll(dir) })
	d.Open()
	return d
}

func serve(t testing.TB, socket string, h http.HandlerFunc) *http.Server {
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: h}
	go func() { _ = s.Serve(l) }()
	return s
}

// Open lets the engine answer.
func (d *Docker) Open() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.engine == nil {
		d.engine = serve(d.T, d.Socket, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/_ping" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte("OK"))
		})
	}
}

// Close ends it, as when somebody quits Docker Desktop. The program stays.
func (d *Docker) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.engine != nil {
		_ = d.engine.Close()
		_ = os.Remove(d.Socket)
		d.engine = nil
	}
}

// Change changes the stand-in while nothing asks it.
func (d *Docker) Change(f func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f()
}

// Calls are those since the last time.
func (d *Docker) Calls() []Call {
	d.mu.Lock()
	defer d.mu.Unlock()
	all := d.calls
	d.calls = nil
	return all
}

func (d *Docker) answer(w http.ResponseWriter, r *http.Request) {
	at := filepath.Join(d.dir, filepath.Base(r.URL.Path))
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(at, name)); return string(b) }
	c := Call{Args: strings.Split(strings.TrimSuffix(read("args"), "\x00"), "\x00"), Dir: strings.TrimSpace(read("dir")), Path: read("path"),
		Stdin: read("stdin"), Env: strings.Split(strings.TrimSpace(read("env")), "\n"), Files: map[string]string{}}
	d.mu.Lock()
	for _, name := range d.Watch {
		if b, err := os.ReadFile(name); err == nil {
			c.Files[name] = string(b)
		}
	}
	d.calls = append(d.calls, c)
	var during []func()
	for _, words := range slices.Sorted(maps.Keys(d.During)) {
		if strings.Contains(c.Line(), words) {
			during = append(during, d.During[words])
		}
	}
	d.mu.Unlock()
	for _, f := range during {
		f()
	}
	d.mu.Lock()
	out, said := d.say(c)
	d.mu.Unlock()
	code := "0"
	if said != "" {
		code = "1"
	}
	for name, text := range map[string]string{"out": out, "err": said, "code": code} {
		if err := os.WriteFile(filepath.Join(at, name), []byte(text), 0o600); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}
}

// say is what the program writes to its output, or to its standard error when it fails.
func (d *Docker) say(c Call) (out, fails string) {
	for _, words := range slices.Sorted(maps.Keys(d.Fails)) {
		if strings.Contains(c.Line(), words) {
			return "", d.Fails[words]
		}
	}
	has := func(word string) bool { return slices.Contains(c.Args, word) }
	last := c.Args[len(c.Args)-1]
	switch c.Args[0] + " " + c.Args[min(1, len(c.Args)-1)] {
	case "context inspect":
		if d.Host != "" {
			return d.Host + "\n", ""
		}
		return "unix://" + d.Socket + "\n", ""
	case "container ls":
		for _, one := range d.Containers {
			out += one.ID + "\n"
		}
		return out, ""
	case "container inspect":
		all := []any{}
		for _, one := range d.Containers {
			if has(one.ID) || has(one.Name) {
				all = append(all, one.inspect())
			}
		}
		b, _ := json.Marshal(all)
		return string(b), ""
	case "container rm", "container stop": // one, by its number, and never with force
		at := slices.IndexFunc(d.Containers, func(one *Container) bool { return one.ID == last })
		switch {
		case len(c.Args) != 3:
			return "", "the docker stand-in refuses: " + c.Line()
		case at < 0:
			return "", "Error response from daemon: No such container: " + last
		case c.Args[1] == "stop":
			d.Containers[at].State, d.Containers[at].Finished = "exited", time.Now()
		case d.Containers[at].State == "running":
			return "", "Error response from daemon: cannot remove container \"/" + d.Containers[at].Name + "\": container is running: stop the container before removing or force remove"
		default:
			d.Containers = slices.Delete(d.Containers, at, at+1)
		}
		return last + "\n", ""
	case "image inspect":
		if !slices.Contains(d.Images, last) {
			return "", "Error: No such image: " + last
		}
		return "[{}]\n", ""
	case "volume inspect": // those that are here, also when it ends with an error for another one
		here := []any{}
		for _, name := range c.Args[2:] {
			if slices.Contains(d.Volumes, name) {
				var labels map[string]string // null without one
				if project := d.VolumeOf[name]; project != "" {
					labels = map[string]string{"com.docker.compose.project": project}
				}
				here = append(here, map[string]any{"Name": name, "Driver": "local", "Labels": labels})
			} else {
				fails = "Error response from daemon: get " + name + ": no such volume"
			}
		}
		b, _ := json.Marshal(here)
		return string(b), fails
	}
	if c.Args[0] != "compose" {
		return "", "the docker stand-in refuses: " + c.Line()
	}
	if d.NoCompose {
		return "", "unknown flag: --short"
	}
	switch {
	case has("version"):
		return "Docker Compose version " + cmp.Or(d.Compose, "v5.6.1") + "\n", ""
	case has("config"):
		i := slices.Index(c.Args, "-f")
		if i < 0 {
			return "", "no configuration file provided: not found"
		}
		said := d.Configs[c.Args[i+1]]
		if has("--no-env-resolution") {
			said = cmp.Or(d.Bare[c.Args[i+1]], said)
		}
		if said == "" {
			return "", "no configuration file provided: not found"
		}
		return said, ""
	case has("pull"):
		for _, s := range described(c.Stdin).Services {
			d.Images = append(d.Images, s.Image)
		}
		return "", ""
	case has("up"):
		d.up(c)
		return "", ""
	case has("stop"):
		for _, one := range d.Containers {
			if one.Labels["com.docker.compose.service"] == last && one.Labels["com.docker.compose.project"] == described(c.Stdin).Name {
				one.State, one.Finished = "exited", time.Now()
			}
		}
		return "", ""
	}
	return "", "the docker stand-in refuses: " + c.Line()
}

type description struct {
	Name     string
	Services map[string]struct {
		Image         string
		ContainerName string `json:"container_name"`
		Ports         []struct {
			Target    int
			Published any
			Protocol  string
		}
		Volumes []struct{ Source string }
	}
	Volumes map[string]struct{ Name string }
}

func described(stdin string) (x description) {
	dec := json.NewDecoder(bytes.NewReader([]byte(stdin)))
	_ = dec.Decode(&x)
	return x
}

// up makes the containers of a description, running, with the labels that Compose gives them.
func (d *Docker) up(c Call) {
	x, dir := described(c.Stdin), c.Dir
	if i := slices.Index(c.Args, "--project-directory"); i >= 0 {
		dir = c.Args[i+1]
	}
	for name, s := range x.Services {
		one := &Container{ID: fmt.Sprintf("%064x", time.Now().UnixNano()), Name: s.ContainerName, Image: s.Image, State: "running", Started: time.Now(), Ports: map[string]int{},
			Labels: Labels(x.Name, dir, name, "-")}
		if i := slices.Index(c.Args, "--env-file"); i >= 0 {
			one.Labels["com.docker.compose.project.environment_file"] = c.Args[i+1]
		}
		if one.Name == "" {
			one.Name = x.Name + "-" + name + "-1"
		}
		here := slices.IndexFunc(d.Containers, func(old *Container) bool {
			return old.Labels["com.docker.compose.project"] == x.Name && old.Labels["com.docker.compose.service"] == name
		})
		if here >= 0 && slices.Contains(c.Args, "--no-recreate") {
			d.Containers[here].State, d.Containers[here].Started = "running", time.Now()
			continue
		} else if here >= 0 {
			d.Containers = slices.Delete(d.Containers, here, here+1)
		}
		for _, p := range s.Ports {
			one.Ports[strconv.Itoa(p.Target)+"/"+max(p.Protocol, "tcp")], _ = strconv.Atoi(fmt.Sprint(p.Published))
		}
		for _, v := range s.Volumes {
			if full := x.Volumes[v.Source].Name; full != "" {
				one.Volumes, d.Volumes, d.VolumeOf[full] = append(one.Volumes, full), append(d.Volumes, full), x.Name
			}
		}
		d.Containers = append(d.Containers, one)
	}
}

// Labels are those that Compose gives a container. files is the list with commas, "-" for a description on the standard input.
func Labels(project, dir, service, files string) map[string]string {
	return map[string]string{"com.docker.compose.project": project, "com.docker.compose.project.working_dir": dir,
		"com.docker.compose.project.config_files": files, "com.docker.compose.service": service}
}

// inspect is a container as `docker container inspect` says it, with the fields that Lunafold reads.
func (one *Container) inspect() map[string]any {
	bound, mounts := map[string]any{}, []any{}
	for port, here := range one.Ports {
		bound[port] = []any{map[string]string{"HostIp": "127.0.0.1", "HostPort": strconv.Itoa(here)}}
	}
	for _, v := range one.Volumes {
		mounts = append(mounts, map[string]string{"Type": "volume", "Name": v})
	}
	running := map[string]any{}
	if one.State == "running" { // only then Docker says the ports there
		running = bound
	}
	return map[string]any{"Id": one.ID, "Name": "/" + one.Name, "RestartCount": one.Restarts,
		"State": map[string]any{"Status": one.State, "Running": one.State == "running",
			"StartedAt": one.Started.UTC().Format(time.RFC3339Nano), "FinishedAt": one.Finished.UTC().Format(time.RFC3339Nano)},
		"Config":          map[string]any{"Image": one.Image, "Labels": one.Labels},
		"HostConfig":      map[string]any{"PortBindings": bound},
		"NetworkSettings": map[string]any{"Ports": running},
		"Mounts":          mounts}
}
