//go:build !windows

package databases_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine/machinetest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/databases"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/databases/dockertest"
)

// No test meets the Docker or the databases of the computer that it runs on.
func TestMain(m *testing.M) {
	databases.Apart("")
	os.Exit(m.Run())
}

func here(t *testing.T) machine.Machine { return machinetest.New(t, t.TempDir()).Machine }

func TestDockerAsItStands(t *testing.T) {
	d := dockertest.New(t)
	t.Cleanup(func() { databases.Apart("") })
	databases.Apart(d.Program)
	find := func() databases.Docker { return databases.Find(t.Context(), here(t), nil, t.TempDir()) }
	is := func(what string, want databases.State) {
		t.Helper()
		if got := find(); got.State != want {
			t.Errorf("%s: %+v, want state %d", what, got, want)
		}
	}
	is("it runs", databases.Runs)
	for _, c := range d.Calls() {
		if first, _, _ := cut(c.Path); first != filepath.Dir(real(t, d.Program)) {
			t.Errorf("%s: the folder of the program is not first on the PATH: %s", c.Line(), c.Path)
		}
	}
	d.Change(func() { d.NoCompose = true })
	is("before Compose is there", databases.NoCompose)
	d.Close()
	is("closed", databases.Closed)
	d.Change(func() { d.Host = "tcp://10.0.0.5:2375" })
	is("on another machine", databases.NotHere)
	databases.Apart("")
	is("without one", databases.NotHere)
}

func TestNobodyAsksAUsualPort(t *testing.T) {
	for _, port := range []int{5432, 6379, 3306, 27017, 54322} {
		if _, err := databases.Dial(t.Context(), port); !errors.Is(err, syscall.ECONNREFUSED) {
			t.Errorf("port %d: %v", port, err)
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	conn, err := databases.Dial(context.Background(), l.Addr().(*net.TCPAddr).Port)
	if err != nil {
		t.Fatalf("a free port of the test: %v", err)
	}
	conn.Close()
}

func cut(path string) (first, rest string, ok bool) {
	for i := range path {
		if path[i] == filepath.ListSeparator {
			return path[:i], path[i+1:], true
		}
	}
	return path, "", false
}

func real(t *testing.T, path string) string {
	at, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return at
}
