package routerapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The routes of jobs.md §12 and §13. A start is asked once: whoever asks again has to know that an answer was lost.
func TestJobRoutes(t *testing.T) {
	mux, puts, lists := http.NewServeMux(), 0, 0
	lost := contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeUnavailable, Retryable: true}}
	mux.HandleFunc("PUT /v1/devices/dev_1/jobs/job_1", func(w http.ResponseWriter, r *http.Request) {
		var req contract.JobStartRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Command != "npm test" || req.Seq != 7 {
			t.Errorf("sent %+v %v", req, err)
		}
		if puts++; puts == 1 {
			writeJSON(w, 503, lost)
			return
		}
		writeJSON(w, 200, contract.JobStartResult{JobID: "job_1", State: contract.JobStartRefused, Why: contract.JobStartFull})
	})
	mux.HandleFunc("GET /v1/jobs", func(w http.ResponseWriter, _ *http.Request) {
		if lists++; lists == 1 {
			writeJSON(w, 503, lost)
			return
		}
		writeJSON(w, 200, contract.JobsResponse{Jobs: []contract.JobView{{DeviceID: "dev_1"}}})
	})
	mux.HandleFunc("GET /v1/devices/dev_1/jobs/job_1/output", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, contract.JobOutputResponse{Text: r.URL.Query().Encode()})
	})
	mux.HandleFunc("POST /v1/devices/dev_1/jobs/job_1/stop", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, contract.JobStopResponse{Job: contract.JobView{JobRef: contract.JobRef{JobID: "job_1", StoppedBy: contract.JobStopperOwner}}})
	})
	mux.HandleFunc("GET /v1/data/missing", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, contract.DataMissing{Folder: r.URL.Query().Encode()})
	})
	c, ctx := newClient(t, mux), t.Context()

	start := contract.JobStartRequest{SpaceID: "spc_1", Cwd: "a", Command: "npm test", Seq: 7}
	if _, err := c.StartJob(ctx, "dev_1", "job_1", start); !contract.IsCode(err, contract.CodeUnavailable) || puts != 1 {
		t.Errorf("a lost answer: %v after %d", err, puts)
	}
	if res, err := c.StartJob(ctx, "dev_1", "job_1", start); err != nil || res.Why != contract.JobStartFull {
		t.Errorf("%+v %v", res, err)
	}
	if list, err := c.Jobs(ctx); err != nil || len(list) != 1 || lists != 2 {
		t.Errorf("%+v %v after %d", list, err, lists)
	}
	for wait, want := range map[time.Duration]string{0: "tail=100", 1500 * time.Millisecond: "tail=100&waitMs=1500"} {
		if out, err := c.JobOutput(ctx, "dev_1", "job_1", 100, wait); err != nil || out.Text != want {
			t.Errorf("%q %v", out.Text, err)
		}
	}
	if j, err := c.StopJob(ctx, "dev_1", "job_1"); err != nil || j.StoppedBy != contract.JobStopperOwner {
		t.Errorf("%+v %v", j, err)
	}
	for on, want := range map[string]string{"": "cwd=a+b%2F%C3%BC&spaceId=spc_1", "dev_2": "cwd=a+b%2F%C3%BC&on=dev_2&spaceId=spc_1"} {
		if m, err := c.DataMissing(ctx, "spc_1", "a b/ü", on); err != nil || m.Folder != want {
			t.Errorf("%q %v", m.Folder, err)
		}
	}
}
