package runner

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hoststop"
)

// Run as root, as on a server: the helper reads the folder as the agents' user, a job is that user's, and of the job, its
// keeper and the helper a stop names one program (power.md §11.5).
func TestJobsOfTheAgentsUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: run the test binary in a Linux container")
	}
	base, err := os.MkdirTemp("", "runner")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	exe := filepath.Join(base, "lunafold")
	raw, err := os.ReadFile("/proc/self/exe")
	if err := errors.Join(err, os.Chmod(base, 0o755), os.WriteFile(exe, raw, 0o755)); err != nil {
		t.Fatal(err)
	}
	r := &runner{data: filepath.Join(base, "data"), o: Options{Executable: exe}, env: Env{Provider: "own"}, clock: contract.SystemClock, log: slog.New(slog.DiscardHandler),
		tok: &tokens{cur: machineToken}}
	space := filepath.Join(r.data, "demo")
	r.layout.Spaces = []contract.LocalSpace{{SpaceID: "spc_1", Path: space}}
	if err := r.makeDataDirs(); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Mkdir(space, 0o755), os.Chown(space, LunaUID, LunaGID)); err != nil {
		t.Fatal(err)
	}
	r.jobs = r.newJobs()
	t.Cleanup(r.jobs.Store.(*store.Remote).Close) // the helper
	jobsOf{t: t, exe: exe, data: r.data, as: r.fileOwner()}.launch(space, "while :; do echo "+machineToken+"; sleep 0.1; done")
	// The Host asks for a status and sends ends through the node, which this test has none of: a turn of the store is enough.
	all, err := r.jobs.Store.List(t.Context())
	if err != nil || len(all) != 1 || all[0].State != contract.JobRunning {
		t.Fatalf("%+v, %v", all, err)
	}
	t.Cleanup(func() { _ = r.jobs.Store.Stop(context.Background(), nil, contract.JobStopperOwner, 0) })
	if st, err := os.Lstat(filepath.Join(jobsDir(r.data), all[0].JobID, "out.log")); err != nil || st.Sys().(*syscall.Stat_t).Uid != LunaUID {
		t.Errorf("the output: %+v, %v", st, err)
	}
	if out, err := r.jobs.Store.Read(t.Context(), all[0].JobID, contract.JobRead{}); err != nil || out.Text == "" || strings.Contains(out.Text, machineToken) {
		t.Errorf("%q, %v", out.Text, err)
	}

	names := func(own map[int]string) (all []string) {
		for _, p := range hoststop.Programs(nil, nil, own) {
			all = append(all, p.Name)
		}
		return all
	}
	eventually(t, "the keeper's own name", func() bool { return slices.Contains(names(nil), "job-keeper") })
	if got := names(keepersOf("/proc", all)); len(got) != 0 {
		t.Errorf("beside the job itself: %q", got)
	}
	r.endJobs(t.Context(), all)
	if all, err = r.jobs.Store.List(t.Context()); err != nil || all[0].End == nil || all[0].End.StoppedBy != contract.JobStopperOwner {
		t.Errorf("behind the end: %+v, %v", all, err)
	}
}
