package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
)

func init() { storetest.Main() } // before TestMain: this program is also the keeper of a test's jobs

func jobLists(r *fakews.Router) (all [][]contract.JobRef) {
	for _, m := range fakews.OfType[*contract.DeviceStatusMsg](r) {
		all = append(all, m.Status.Jobs)
	}
	return all
}

// A computer without a job has no folder for them and says that it has none. A daemon finds the jobs that are there, tells
// before a sleep how one ended, and ends none itself: the next one lists it with the same id.
func TestAComputersJobs(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.paths.Root, "jobs")
	list := func(what string, ok func(l []contract.JobRef) bool) {
		t.Helper()
		if !e.router.WaitFor(40*time.Second, func([]contract.Message) bool {
			all := jobLists(e.router)
			return len(all) > 0 && ok(all[len(all)-1])
		}) {
			t.Fatalf("%s: %+v", what, jobLists(e.router))
		}
	}
	c, done := e.start(t)
	list("without a job", func(l []contract.JobRef) bool { return l != nil && len(l) == 0 })
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the folder of the jobs: %v", err)
	}
	if err := c.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-done

	space := filepath.Join(filepath.Dir(e.paths.Root), "work")
	long := storetest.Start(t, dir, contract.JobRecord{Command: "npm run dev", Cwd: space})
	short := storetest.Start(t, dir, contract.JobRecord{Command: "npm test", Cwd: space})
	has := func(id string, over bool) func(l []contract.JobRef) bool {
		return func(l []contract.JobRef) bool {
			return slices.ContainsFunc(l, func(r contract.JobRef) bool { return r.JobID == id && (r.EndedAt != nil) == over })
		}
	}
	c, done = e.start(t)
	list("the job that was there", has(long.ID, false))
	list("the short one", has(short.ID, false))
	// The router takes the end of a job a moment after the list that names it.
	time.Sleep(2 * contract.JobScanMs * time.Millisecond)
	short.Print("the token is " + testToken + "\n")
	short.End(0)
	if err := c.TestPower(context.Background(), contract.PowerWillSleep); err != nil {
		t.Fatal(err)
	}
	if ends := fakews.OfType[*contract.JobEndedMsg](e.router); len(ends) != 1 || ends[0].JobID != short.ID || ends[0].Text != "the token is [redacted]\n" {
		t.Fatalf("before the sleep: %+v", ends)
	}
	if err := c.TestPower(context.Background(), contract.PowerDidWake); err != nil {
		t.Fatal(err)
	}
	if err := c.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-done

	before := len(jobLists(e.router))
	e.start(t)
	list("the next daemon", func(l []contract.JobRef) bool { return len(jobLists(e.router)) > before && has(long.ID, false)(l) })
	if err := e.router.Push(&contract.JobStopMsg{JobID: long.ID, For: contract.JobForOwner}); err != nil {
		t.Fatal(err)
	}
	if !e.router.WaitFor(40*time.Second, func([]contract.Message) bool {
		return slices.ContainsFunc(fakews.OfType[*contract.AckMsg](e.router), func(a *contract.AckMsg) bool {
			var got contract.JobStopResult
			return json.Unmarshal(a.Result, &got) == nil && got.Job.JobID == long.ID && got.Job.EndedAt != nil && got.Job.StoppedBy == contract.JobStopperOwner
		})
	}) {
		t.Fatal("no answer to the Stop")
	}
	if ends := fakews.OfType[*contract.JobEndedMsg](e.router); len(ends) > 2 || ends[0].JobID == ends[len(ends)-1].JobID && len(ends) > 1 {
		t.Errorf("%d ends", len(ends))
	}
}

// lunafold-sh runs as the owner, away from every signal for the daemon, and with nothing of the daemon's own in its environment.
func TestTheCallOfAJob(t *testing.T) {
	d := &Daemon{opts: Options{Executable: "/opt/lunafold", Env: []string{"PATH=/usr/bin", "LUNAFOLD_HOME=/x", "HOME=/Users/one", "LUNAFOLD_TOKEN=" + testToken}}}
	cmd := d.jobCall(t.Context(), strings.NewReader("{}"), "__check", "x")
	if cmd.Path != "/opt/lunafold" || !slices.Equal(cmd.Args, []string{contract.JobShellName, "__check", "x"}) || cmd.Stdin == nil || !reflect.DeepEqual(cmd.SysProcAttr, apart()) {
		t.Errorf("%q %q %+v", cmd.Path, cmd.Args, cmd.SysProcAttr)
	}
	if !slices.Equal(cmd.Env, []string{"PATH=/usr/bin", "HOME=/Users/one"}) {
		t.Errorf("%q", cmd.Env)
	}
	if len(d.opts.Env) != 4 {
		t.Error("the daemon's own environment changed")
	}
}
