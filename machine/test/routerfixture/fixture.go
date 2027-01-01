// Package routerfixture runs machine/test/router/fixture.ts: the real router under `wrangler dev` with an owner set up
// through the e2e harness library, for tests that start the machine image against it. It needs node (≥ 22.18, which
// runs TypeScript), openssl, and npm installs in router/ and e2e/.
package routerfixture

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Info is what the fixture reports once the router is up and the owner is set up.
type Info struct {
	// URL is the router's origin on this host (https://localhost:<port>).
	URL string `json:"url"`
	// ContainerURL is the router as Docker Desktop containers reach it (https://host.docker.internal:<port>).
	ContainerURL string `json:"containerUrl"`
	// ServerURL is the router's name for a server in a box (https://router.lunafold.test, no port, as setup takes
	// it): whoever uses it puts a forwarder under that name, on 443, in front of this router.
	ServerURL string `json:"serverUrl"`
	// CAFile is the PEM of the CA that signed the router's certificate.
	CAFile         string `json:"caFile"`
	SpaceID        string `json:"spaceId"`
	DavName        string `json:"davName"`
	LaptopDeviceID string `json:"laptopDeviceId"`
}

// Router is a running fixture; Call sends it commands (fixture.ts lists them).
type Router struct {
	Info
	Dir   string
	cmd   *exec.Cmd
	stdin io.WriteCloser
	lines chan string
	exit  chan error

	mu   sync.Mutex
	next int
}

// RepoRoot finds the repository root above the working directory.
func RepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "machine", "test", "router", "fixture.ts")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("routerfixture: no repository root above the working directory")
		}
		dir = parent
	}
}

// Start runs the fixture with its state in dir, the router on 127.0.0.1:port and its inspector on port+1. It returns
// once the owner is set up (wrangler's first start can take a minute).
func Start(dir string, port int) (*Router, error) { return start(dir, port, "own") }

// StartNone is Start for a router that was made without a server, whose own address is ServerURL. Where dir has the
// folder tls of an earlier fixture, the new one has its certificates.
func StartNone(dir string, port int) (*Router, error) { return start(dir, port, "none") }

// SessionsVariable is `on` for a run of the image tests about sessions of our own (config.md §3), with all awake that sleeps
// in this version (contracts/launch.md), and `awake` for one with the second alone.
const SessionsVariable = "LUNAFOLD_TEST_SESSIONS"

// BigFilesVariable is `on` for a run with the separate way for very large files, which is asleep in what people get (config.md §3).
const BigFilesVariable = "LUNAFOLD_TEST_BIG_FILES"

func start(dir string, port int, kind string) (*Router, error) {
	root, err := RepoRoot()
	if err != nil {
		return nil, err
	}
	for _, need := range []string{"router/node_modules/.bin/wrangler", "e2e/node_modules/ws"} {
		if _, err := os.Stat(filepath.Join(root, need)); err != nil {
			return nil, fmt.Errorf("routerfixture: %s is missing: run npm ci in router/ and e2e/", need)
		}
	}
	logf, err := os.OpenFile(filepath.Join(dir, "fixture.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	cmd := exec.Command("node", filepath.Join(root, "machine", "test", "router", "fixture.ts"), dir, strconv.Itoa(port), strconv.Itoa(port+1), kind)
	cmd.Dir = root
	// The e2e harness, which starts the hub, has its own names for the same (e2e/src/position.ts).
	// In a run as people get it only file apps are awake at the hub: with one the fixture puts a file into the folder.
	position, awake := os.Getenv(SessionsVariable), "file_apps"
	if position == "on" || position == "awake" {
		awake = "all"
	}
	cmd.Env = append(os.Environ(), "LUNAFOLD_E2E_SESSIONS="+position, "LUNAFOLD_E2E_AWAKE="+awake, "LUNAFOLD_E2E_BIG_FILES="+os.Getenv(BigFilesVariable))
	cmd.Stderr = logf
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("routerfixture: node: %w", err)
	}
	r := &Router{Dir: dir, cmd: cmd, stdin: stdin, lines: make(chan string, 16), exit: make(chan error, 1)}
	go func() {
		s := bufio.NewScanner(stdout)
		s.Buffer(make([]byte, 0, 1<<20), 16<<20)
		for s.Scan() {
			r.lines <- s.Text()
		}
		close(r.lines)
		r.exit <- cmd.Wait()
	}()
	var ready struct {
		Ready *Info `json:"ready"`
	}
	line, err := r.line(3 * time.Minute)
	if err == nil {
		err = json.Unmarshal([]byte(line), &ready)
	}
	if err == nil && ready.Ready == nil {
		err = fmt.Errorf("unexpected first line %q", line)
	}
	if err != nil {
		_ = r.Close()
		said, _ := os.ReadFile(logf.Name())
		return nil, fmt.Errorf("routerfixture: the router did not come up (%v); see %s and %s\n%s", err,
			logf.Name(), filepath.Join(dir, "router.log"), said[max(0, len(said)-2000):])
	}
	r.Info = *ready.Ready
	return r, nil
}

func (r *Router) line(timeout time.Duration) (string, error) {
	select {
	case l, ok := <-r.lines:
		if !ok {
			return "", errors.New("the fixture exited")
		}
		return l, nil
	case <-time.After(timeout):
		return "", fmt.Errorf("no answer within %s", timeout)
	}
}

// Call runs one fixture command and decodes its result into result (nil: ignored).
func (r *Router) Call(op string, args map[string]any, result any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	id := r.next
	b, err := json.Marshal(map[string]any{"id": id, "op": op, "args": args})
	if err != nil {
		return err
	}
	if _, err := r.stdin.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("routerfixture %s: %w", op, err)
	}
	for {
		line, err := r.line(2 * time.Minute)
		if err != nil {
			return fmt.Errorf("routerfixture %s: %w", op, err)
		}
		var res struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *string         `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &res); err != nil || res.ID != id {
			continue
		}
		if res.Error != nil {
			return fmt.Errorf("routerfixture %s: %s", op, *res.Error)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(res.Result, result)
	}
}

// Close stops the router: stdin's end asks the fixture to stop wrangler (its process group) and exit; SIGTERM does
// the same if it hangs, and SIGKILL is the last resort.
func (r *Router) Close() error {
	_ = r.stdin.Close()
	for _, sig := range []syscall.Signal{0, syscall.SIGTERM, syscall.SIGKILL} {
		if sig != 0 {
			_ = r.cmd.Process.Signal(sig)
		}
		select {
		case err := <-r.exit:
			return err
		case <-time.After(45 * time.Second):
		}
	}
	return errors.New("routerfixture: the fixture did not exit")
}

// DockerDesktop tells whether the Docker server is Docker Desktop, where containers reach the host's loopback at
// host.docker.internal. Elsewhere (Linux engines) a container reaches the router only with --network host.
func DockerDesktop() bool {
	out, err := exec.Command("docker", "info", "--format", "{{.OperatingSystem}}").Output()
	return err == nil && strings.Contains(string(out), "Docker Desktop")
}

// ForContainers is the router URL a container uses and the docker run arguments it needs for it.
func (r *Router) ForContainers() (url string, dockerArgs []string) {
	if DockerDesktop() {
		return r.ContainerURL, nil
	}
	return r.URL, []string{"--network", "host"}
}
