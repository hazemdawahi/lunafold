package cli

import (
	"net/http"
	"net/url"
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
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

type standIn struct{ base *url.URL }

func (s standIn) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	to := *s.base
	to.Path, to.RawQuery = "/"+r.URL.Host+r.URL.Path, r.URL.RawQuery
	r.URL, r.Host = &to, to.Host
	return http.DefaultTransport.RoundTrip(r)
}
