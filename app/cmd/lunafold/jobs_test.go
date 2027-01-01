//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/databases"
)

// TestMain: this test's program is lunafold, when it is started under the wrapper's name.
func TestMain(m *testing.M) {
	databases.Apart("") // no test meets the Docker or the databases of the computer that it runs on
	if filepath.Base(os.Args[0]) == contract.JobShellName {
		main()
	}
	for name, value := range map[string]string{contract.EnvTestHooks: "1", contract.EnvSessions: "on"} { // as in the other harnesses (config.md §3)
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}

// A machine's runner asks for the jobs through `lunafold-sh __help` (jobs.md §6): the store answers behind that name.
func TestTheHelperBehindTheWrappersName(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "jobs")
	id := storetest.Put(t, dir, contract.JobRecord{Command: "npm test", Cwd: "/work/shop"}, "signed in with own-secret-of-the-runner\n", storetest.Ended(time.Now(), 3))
	r := store.Connect(func() *exec.Cmd {
		return &exec.Cmd{Path: exe, Args: []string{contract.JobShellName, "__help", dir}, Env: []string{"HOME=" + t.TempDir()}, Stderr: os.Stderr}
	}, store.Options{Secrets: []string{"own-secret-of-the-runner"}})
	defer r.Close()
	list, err := r.List(t.Context())
	if err != nil || len(list) != 1 || list[0].JobID != id || !list[0].Failed {
		t.Fatalf("%+v, %v", list, err)
	}
	if out, err := r.Read(t.Context(), id, contract.JobRead{}); err != nil || out.Text != "signed in with [redacted]\n" {
		t.Errorf("%+v, %v", out, err)
	}
}
