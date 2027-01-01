package imagetest

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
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
		port := routerPort(t)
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

func routerPort(t *testing.T) int {
	t.Helper()
	v := os.Getenv("LUNAFOLD_TEST_ROUTER_PORT")
	if v == "" {
		return 18960
	}
	port, err := strconv.Atoi(v)
	if err != nil {
		t.Fatal(err)
	}
	return port
}

// hubOfItsOwn is a hub for one test, on the two ports after the shared one's: nobody began a list there, no laptop has said hello
// to it, and what the hub alone may do without a list works. Its owner says yes to the whole folder on each server that comes in.
func hubOfItsOwn(t *testing.T) *routerfixture.Router {
	t.Helper()
	dir, err := os.MkdirTemp("", "lunafold-own-router-")
	if err != nil {
		t.Fatal(err)
	}
	r, err := routerfixture.Start(dir, routerPort(t)+2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
		if t.Failed() {
			t.Logf("the hub's logs are kept in %s", dir)
		} else {
			_ = os.RemoveAll(dir)
		}
	})
	if err := r.Call("saysYes", nil, nil); err != nil {
		t.Fatal(err)
	}
	return r
}

// letIn is the one place where a server comes into the shared hub, for as long as the test runs: the owner puts it on his list with
// his yes to the whole folder, and the container, which was made and not started, gets what `lunafold runner trust` leaves on a server
// (contracts/trust.md §17.1). Of a volume that a server had before nothing changes. TestAddServer does the same with the programs that
// a person has.
func letIn(t *testing.T, r *routerfixture.Router, container string) {
	t.Helper()
	if _, err := docker("cp", container+":/data/state/device-token", "-"); err == nil {
		return
	}
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var in struct{ DeviceID string }
	if err := r.Call("letIn", map[string]any{"state": dir}, &in); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Call("removeDevice", map[string]any{"deviceId": in.DeviceID}, nil); err != nil {
			t.Error(err)
		}
	})
	// docker cp keeps the owner of a file, and this one's has no name in there: so root's files go as an archive.
	var files bytes.Buffer
	to := tar.NewWriter(&files)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		name, err := filepath.Rel(filepath.Dir(dir), path)
		if err != nil {
			return err
		}
		h := &tar.Header{Name: filepath.ToSlash(name), Mode: int64(info.Mode().Perm()), Typeflag: tar.TypeDir}
		if d.IsDir() {
			return to.WriteHeader(h)
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		h.Typeflag, h.Size = tar.TypeReg, int64(len(text))
		if err := to.WriteHeader(h); err != nil {
			return err
		}
		_, err = to.Write(text)
		return err
	})
	if err == nil {
		err = to.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	cp := exec.Command("docker", "cp", "-", container+":/data")
	cp.Stdin = &files
	if out, err := cp.CombinedOutput(); err != nil {
		t.Fatalf("docker cp: %v\n%s", err, out)
	}
}
