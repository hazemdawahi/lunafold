package claude

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The config trees list a skipped folder once, with its reason, and nothing inside it; a file named
// .git is skipped like the folder (state.md §13.5, D-138).
func TestConfigWalkReportsSkippedFolders(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	for _, p := range []string{
		"skills/pdf/SKILL.md",
		"skills/pdf/.git/config",
		"skills/pdf/.git/objects/ab/cdef",
		"skills/pdf/node_modules/left-pad/index.js",
		"skills/pdf/scripts/__pycache__/run.cpython-312.pyc",
		"plugins/marketplaces/acme/plugin.json",
		"plugins/marketplaces/acme/.git",
		"agent-memory/.git/config",
	} {
		writeFile(t, filepath.Join(e.cfg, filepath.FromSlash(p)), "x\n")
	}
	files, err := e.a.SharedAndConfigMap(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	skipped := map[string]contract.SkipReason{}
	listed := map[string]contract.StateFile{}
	for _, f := range files {
		if f.Skip != "" {
			skipped[f.LogicalPath] = f.Skip
			continue
		}
		listed[f.LogicalPath] = f
	}
	want := map[string]contract.SkipReason{
		"config/skills/pdf/.git":                contract.SkipGitDir,
		"config/skills/pdf/node_modules":        contract.SkipCacheDir,
		"config/skills/pdf/scripts/__pycache__": contract.SkipCacheDir,
		"config/plugins/marketplaces/acme/.git": contract.SkipGitDir,
	}
	if len(skipped) != len(want) {
		t.Fatalf("skipped = %v, want %v", skipped, want)
	}
	for p, r := range want {
		if skipped[p] != r {
			t.Errorf("%s: skip %q, want %q", p, skipped[p], r)
		}
	}
	for p := range listed {
		for dir := range want {
			if p == dir || strings.HasPrefix(p, dir+"/") {
				t.Errorf("%s is listed, inside the skipped %s", p, dir)
			}
		}
	}
	for _, p := range []string{"config/skills/pdf/SKILL.md", "config/plugins/marketplaces/acme/plugin.json"} {
		if f, ok := listed[p]; !ok || f.DevicePath == "" {
			t.Errorf("%s is not listed with its device path", p)
		}
	}
	// the rule is for the config trees only: the shared class keeps what it listed before
	if _, ok := listed["agent-memory/.git/config"]; !ok {
		t.Error("agent-memory/.git/config is no longer listed")
	}
	if f, ok := listed["config/skipped.json"]; !ok || f.DevicePath != "" {
		t.Errorf("config/skipped.json is not listed as a generated file: %+v", f)
	}
	if dp, ok := e.a.SharedDevicePath("config/skipped.json", nil); ok || dp != "" {
		t.Errorf("config/skipped.json has device path %q", dp)
	}
}

// A machine does not count a registry file from before its adapter was built: after a restart the
// pid a killed Claude left there can be alive again (D-141). A laptop counts every file; a PC only that of a process
// which ran when it was written (D-428).
func TestMachineIgnoresRegistryFilesFromBeforeItsStart(t *testing.T) {
	for _, role := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
		e := newEnv(t, role, nil)
		pid := os.Getpid() // alive for the whole test
		registry := filepath.Join(e.cfg, "sessions", strconv.Itoa(pid)+".json")
		writeFile(t, registry, `{"pid":`+strconv.Itoa(pid)+`,"sessionId":"`+testSID+`","cwd":`+jsonString(e.space)+`}`)
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(registry, old, old); err != nil {
			t.Fatal(err)
		}
		if open, _ := e.a.SessionOpen(testSID); open != (role == contract.DeviceLaptop && runtime.GOOS != "windows") {
			t.Errorf("%s: a registry file from before the start: open = %v", role, open)
		}
		now := time.Now()
		if err := os.Chtimes(registry, now, now); err != nil {
			t.Fatal(err)
		}
		if open, pids := e.a.SessionOpen(testSID); !open || len(pids) != 1 || pids[0] != pid {
			t.Errorf("%s: a registry file written after the start: open = %v, pids %v", role, open, pids)
		}
	}
}
