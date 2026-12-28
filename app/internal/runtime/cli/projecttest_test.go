//go:build !windows

package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine/machinetest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/databases"
)

// A daemon with the test hooks starts no Docker, also when one is first on its PATH: only the one that LUNAFOLD_TEST_DOCKER names.
func TestADaemonOfATestNeverMeetsDocker(t *testing.T) {
	t.Cleanup(func() { databases.Apart("") })
	dir := t.TempDir()
	program, mark := filepath.Join(dir, "docker"), filepath.Join(dir, "started")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n: > '"+mark+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	started := func(env ...string) bool {
		e := &Env{Environ: append(env, control.TestHooksEnv+"=1", "PATH="+dir)}
		if _, err := testComputer(e); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(mark)
		databases.Find(t.Context(), machinetest.New(t, t.TempDir()).Machine, []string{dir}, dir)
		_, err := os.Stat(mark)
		return err == nil
	}
	databases.Places = []string{"docker"} // as the program has it: from here on testComputer alone keeps it away
	if started() {
		t.Error("the docker on the PATH was started")
	}
	if !started(envTestDocker + "=" + program) {
		t.Error("the stand-in was not started, so this test proves nothing")
	}
}
