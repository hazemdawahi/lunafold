package imagetest

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/hazemdawahi/lunafold/machine/test/routerfixture"
)

// The real router the runner tests connect to: one per test binary, started at the first test that needs it
// (machine/test/router/fixture.ts), on LUNAFOLD_TEST_ROUTER_PORT (default 18960) and the next port. Its computer began
// the signed list of machines, as every hub of a person has it (contracts/trust.md §3), and letIn puts a server on it; the
// own-server tests have hubs of their own.
var (
	routerOnce sync.Once
	routerFx   *routerfixture.Router
	routerDir  string
	routerErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if routerFx != nil {
		if err := routerFx.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "imagetest: stopping the router fixture:", err)
			code = max(code, 1)
		}
	}
	if routerDir != "" {
		if code == 0 {
			_ = os.RemoveAll(routerDir)
		} else {
			fmt.Fprintln(os.Stderr, "imagetest: the router fixture's logs are kept in", routerDir)
		}
	}
	os.Exit(code)
}

func testRouter(t *testing.T) *routerfixture.Router {
	t.Helper()
	testImage(t)
	routerOnce.Do(func() {
		port := 18960
		if v := os.Getenv("LUNAFOLD_TEST_ROUTER_PORT"); v != "" {
			if port, routerErr = strconv.Atoi(v); routerErr != nil {
				return
			}
		}
		if routerDir, routerErr = os.MkdirTemp("", "lunafold-image-router-"); routerErr != nil {
			return
		}
		if routerFx, routerErr = routerfixture.Start(routerDir, port); routerErr == nil {
			routerErr = routerFx.Call("beginsList", nil, nil)
		}
	})
	if routerErr != nil {
		t.Fatalf("router fixture: %v", routerErr)
	}
	return routerFx
}

// letIn is the one place where a server comes into the shared hub: the owner puts it on his list with his yes to the whole folder,
// and the container, which was made and not started, gets what `lunafold runner trust` leaves on a server (contracts/trust.md §17.1).
// Of a volume that a server had before nothing changes. TestAddServer does the same with the programs that a person has.
func letIn(t *testing.T, r *routerfixture.Router, container string) {
	t.Helper()
	const state = "/data/state"
	if _, err := docker("cp", container+":"+state+"/device-token", "-"); err == nil {
		return
	}
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.Call("letIn", map[string]any{"state": dir}, nil); err != nil {
		t.Fatal(err)
	}
	mustDocker(t, "cp", dir+"/.", container+":"+state)
}
