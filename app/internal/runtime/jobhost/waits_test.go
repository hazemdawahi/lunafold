//go:build !windows

package jobhost

import (
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"
)

// A command's results wait for room at the hub. After fifty newer commands its machine still names it.
func TestAJobWhoseResultsWaitStaysInTheList(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		began := time.Now().Add(-2 * time.Hour)
		old := storetest.Put(t, d.dir, contract.JobRecord{Command: "python train.py", Cwd: d.space, StartedAt: began.UnixMilli()}, "ok\n", storetest.Ended(began.Add(time.Minute), 0))
		size := int64(5)
		d.starts.set(func() {
			d.starts.of = map[string]contract.JobStart{old: {From: contract.JobFrom{DeviceID: "dev_01m2h6rpe8nq3q1hhw4qwhkr9b"}, Results: &contract.JobResults{Named: []string{"out/"}, Files: &size, Bytes: &size,
				Stays: &contract.JobResultStays{Count: 1, Files: []contract.JobResultFile{{Path: "out/model.bin", Why: contract.JobResultNoRoom, Size: &size}}}}}}
		})
		last := ""
		for i := range 55 {
			at := began.Add(time.Hour + time.Duration(i)*time.Second)
			last = storetest.Put(t, d.dir, contract.JobRecord{Command: "npm test", Cwd: d.space, StartedAt: at.UnixMilli()}, "ok\n", storetest.Ended(at.Add(time.Millisecond), 0))
		}
		d.run()
		eventually(t, "the list", func() bool { _, ok := d.last(last); return ok })
		if j, ok := d.last(old); !ok {
			t.Error("the job whose results wait is in no list any more")
		} else if j.Results == nil || j.EndSeq != nil {
			t.Errorf("it is %+v", j)
		}
	})
}
