package cli

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/daemon"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/databases"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/homebrew"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
)

// envTestProjectURL is the end-to-end harness's stand-in for the places that tools come from: https://<host>/<path> is
// fetched as <url>/<host>/<path>. With it a runner makes projects ready though it is no server and not root, and never looks
// at this computer's disk, which may be nearly full. Honoured only with LUNAFOLD_TEST_HOOKS=1.
const envTestProjectURL = "LUNAFOLD_TEST_PROJECT_URL"

func testProject(e *Env, data string) (*runner.ProjectOptions, error) {
	at := e.getenv(envTestProjectURL)
	if at == "" || e.getenv(control.TestHooksEnv) != "1" {
		return nil, nil
	}
	base, err := url.Parse(at)
	if err != nil {
		return nil, err
	}
	return &runner.ProjectOptions{Run: filepath.Join(data, "run"), Memory: 8 << 30, Machine: func(m *projectenv.Machine) {
		m.HTTP = &http.Client{Transport: standIn{base}}
		m.Free = func(string) (free, total int64, err error) { return 100e9, 200e9, nil }
	}}, nil
}

// Beside envTestProjectURL, for a person's own computer: the one place where Homebrew is, the one program that is Docker's, and
// how many bytes each byte of the disk counts for, since a disk that a test fills is smaller than the room that a tool needs.
const (
	envTestHomebrew    = "LUNAFOLD_TEST_HOMEBREW"
	envTestDocker      = "LUNAFOLD_TEST_DOCKER"
	envTestProjectDisk = "LUNAFOLD_TEST_PROJECT_DISK"
)

// testComputer lets a daemon get this computer ready (environment.md §11) with the stand-ins of envTestProjectURL alone. With
// the test hooks and without them it fetches nothing, and it never meets the Homebrew, the Docker or a database of the computer
// that runs the test.
func testComputer(e *Env) (*daemon.ReadyOptions, error) {
	if e.getenv(control.TestHooksEnv) != "1" {
		return nil, nil
	}
	setApart(nil, e.getenv(envTestDocker))
	at := e.getenv(envTestProjectURL)
	if at == "" {
		return &daemon.ReadyOptions{Off: true}, nil
	}
	base, err := url.Parse(at)
	if err != nil {
		return nil, err
	}
	counts := int64(1)
	if n := e.getenv(envTestProjectDisk); n != "" {
		if counts, err = strconv.ParseInt(n, 10, 32); err != nil {
			return nil, err
		}
	}
	if brew := e.getenv(envTestHomebrew); brew != "" {
		setApart([]string{brew}, e.getenv(envTestDocker))
	}
	return &daemon.ReadyOptions{Machine: func(m *projectenv.Machine) {
		m.HTTP = &http.Client{Transport: standIn{base}}
		disk := m.Free
		m.Free = func(dir string) (free, total int64, err error) {
			free, total, err = disk(dir)
			return free * counts, total * counts, err
		}
	}}, nil
}

// setApart sets the places of Homebrew and the program that is Docker's for the whole process. A test that starts several daemons in one sets it
// once.
var setApart = func(brew []string, docker string) {
	homebrew.Places = brew
	databases.Apart(docker)
}

type standIn struct{ base *url.URL }

func (s standIn) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	to := *s.base
	to.Path, to.RawQuery = "/"+r.URL.Host+r.URL.Path, r.URL.RawQuery
	r.URL, r.Host = &to, to.Host
	return http.DefaultTransport.RoundTrip(r)
}
