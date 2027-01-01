package tools

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// My PC started a command on this computer. It ended, and its results are still on their way from here.
func TestNobodyClosesAComputerWhoseResultsAreNotUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld()
		there := thereOf(t, w, nil)
		if _, err := there.Machines(t.Context()); err != nil {
			t.Fatal(err)
		}
		now := time.Now().UnixMilli()
		w.set(func() {
			w.list = []contract.JobView{
				{DeviceID: devSelf, AsOf: now, JobRef: contract.JobRef{JobID: "job_here", SpaceID: spaceA, Cwd: "model", Name: "python train.py", StartedAt: now, EndedAt: num(now), From: &contract.JobFrom{DeviceID: devPC}, Results: &contract.JobResults{Named: []string{"model/out/"}}}},
				{DeviceID: devPC, AsOf: now, JobRef: contract.JobRef{JobID: "job_there", SpaceID: spaceA, Cwd: "model", Name: "npm test", StartedAt: now, From: &contract.JobFrom{DeviceID: devSelf}, Waits: "setup", CanClose: true}},
			}
		})
		text, err := there.Jobs(t.Context(), JobsAsk{})
		t.Logf("jobs here: %s %v", text, err)
		if strings.Contains(text, canClose) {
			t.Error("this computer may be closed, and the results of its command are only on it")
		}
	})
}
