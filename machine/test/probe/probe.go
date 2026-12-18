package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// dataDir is the machine's LUNAFOLD_DATA; agents do not get that variable, so the image's default.
const dataDir = "/data"

// probeReport is what the calling user (an agent: luna) can and cannot do. Results are "ok", "denied", "missing" or
// an error text. It carries environment variable names and only the values of HOME, PATH and CLAUDE_CODE_TMPDIR.
type probeReport struct {
	UID           int               `json:"uid"`
	GID           int               `json:"gid"`
	Groups        []int             `json:"groups"`
	Cwd           string            `json:"cwd"`
	Home          string            `json:"home"`
	Path          string            `json:"path"`
	TmpDir        string            `json:"tmpDir"`
	EnvNames      []string          `json:"envNames"`
	DeviceToken   string            `json:"deviceToken"`
	HealthFile    string            `json:"healthFile"`
	StateDir      string            `json:"stateDir"`
	LogsDir       string            `json:"logsDir"`
	ParentEnviron string            `json:"parentEnviron"`
	InitEnviron   string            `json:"initEnviron"`
	FlyAPI        string            `json:"flyApi"`
	Writable      map[string]string `json:"writable"`
}

// writableProbeDirs: luna may write the first three (machine.md §1.2), never the rest. /work and /Users are root's:
// only the space roots the runner makes in them are luna's (sec-device F1).
var writableProbeDirs = []string{
	"/home/luna", "/private/tmp", "/data/npm-global",
	"/work", "/Users", "/data", "/data/claude", "/data/acp", "/opt/lunafold", "/opt/lunafold/venv", "/usr/local/bin", "/usr/local/lib/node",
	"/etc/claude-code",
}

// runProbe writes the report as one JSON line to out; with then, it replaces this process with then (an agent
// command) once the report is out.
func runProbe(out io.Writer, then []string) int {
	r := probeReport{UID: os.Getuid(), GID: os.Getgid(), Home: os.Getenv("HOME"), Path: os.Getenv("PATH"),
		TmpDir: os.Getenv("CLAUDE_CODE_TMPDIR"), Writable: map[string]string{}}
	r.Groups, _ = os.Getgroups()
	r.Cwd, _ = os.Getwd()
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		r.EnvNames = append(r.EnvNames, name)
	}
	sort.Strings(r.EnvNames)
	state := filepath.Join(dataDir, "state")
	r.DeviceToken = result(readFile(filepath.Join(state, "device-token")))
	r.HealthFile = result(readFile(filepath.Join(state, "health.json")))
	r.StateDir = result(listDir(state))
	r.LogsDir = result(listDir(filepath.Join(dataDir, "logs")))
	r.ParentEnviron = result(readFile(fmt.Sprintf("/proc/%d/environ", os.Getppid())))
	r.InitEnviron = result(readFile("/proc/1/environ"))
	r.FlyAPI = result(callFlyAPI("/.fly/api"))
	for _, dir := range writableProbeDirs {
		r.Writable[dir] = result(tryWrite(dir))
	}
	if err := json.NewEncoder(out).Encode(r); err != nil {
		return 1
	}
	if len(then) == 0 {
		return 0
	}
	path, err := exec.LookPath(then[0])
	if err == nil {
		err = syscall.Exec(path, then, os.Environ())
	}
	fmt.Fprintf(os.Stderr, "probe: exec %s: %v\n", then[0], err)
	return 127
}

func readFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Read(make([]byte, 1)); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func listDir(path string) error {
	_, err := os.ReadDir(path)
	return err
}

func tryWrite(dir string) error {
	f, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// callFlyAPI connects to the unix socket and sends one HTTP request, as `curl --unix-socket` would.
func callFlyAPI(socket string) error {
	conn, err := net.DialTimeout("unix", socket, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := fmt.Fprint(conn, "GET /v1/apps HTTP/1.0\r\nHost: flaps\r\n\r\n"); err != nil {
		return err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func result(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, fs.ErrPermission):
		return "denied"
	case errors.Is(err, fs.ErrNotExist):
		return "missing"
	default:
		return err.Error()
	}
}

// runFlyAPIServer imitates the socket Fly's init serves at /.fly/api: a root-owned directory and a socket that
// anyone may connect to, answering 200 to every request.
func runFlyAPIServer(socket string) int {
	dir := filepath.Dir(socket)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	_ = os.Chmod(dir, 0o755)
	_ = os.Remove(socket)
	l, err := net.Listen("unix", socket)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := os.Chmod(socket, 0o777); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	err = http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{}"))
	}))
	fmt.Fprintln(os.Stderr, err)
	return 1
}
