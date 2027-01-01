package routerapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The routes of jobs.md §12 and §13. A start is asked once: whoever asks again has to know that an answer was lost.
func TestJobRoutes(t *testing.T) {
	mux, puts, lists := http.NewServeMux(), 0, 0
	start := contract.SignedAsk{Signed: contract.Signed{Text: "an order", Sig: "s"}, Ask: "q7mXv0yJb2n4T8sLwE1cRg"}
	lost := contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeUnavailable, Retryable: true}}
	mux.HandleFunc("PUT /v1/devices/dev_1/jobs/job_1", func(w http.ResponseWriter, r *http.Request) {
		var req contract.SignedAsk
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req != start {
			t.Errorf("sent %+v %v", req, err)
		}
		if puts++; puts == 1 {
			writeJSON(w, 503, lost)
			return
		}
		writeJSON(w, 200, contract.SignedAnswer{Answer: &contract.Signed{Text: "started"}})
	})
	mux.HandleFunc("GET /v1/jobs", func(w http.ResponseWriter, _ *http.Request) {
		if lists++; lists == 1 {
			writeJSON(w, 503, lost)
			return
		}
		writeJSON(w, 200, contract.JobsResponse{Jobs: []contract.JobView{{DeviceID: "dev_1"}}})
	})
	mux.HandleFunc("GET /v1/devices/dev_1/jobs/job_1/output", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, contract.SignedAnswer{Kept: &contract.Signed{Text: r.URL.Query().Encode()}})
	})
	mux.HandleFunc("POST /v1/devices/dev_1/jobs/job_1/stop", func(w http.ResponseWriter, r *http.Request) {
		var req contract.SignedAsk
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req != start {
			t.Errorf("sent %+v %v", req, err)
		}
		writeJSON(w, 200, contract.SignedAnswer{Answer: &contract.Signed{Text: "stopped"}})
	})
	mux.HandleFunc("GET /v1/data/missing", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, contract.DataMissing{Folder: r.URL.Query().Encode()})
	})
	c, ctx := newClient(t, mux), t.Context()

	if _, err := c.StartJob(ctx, "dev_1", "job_1", start); !contract.IsCode(err, contract.CodeUnavailable) || puts != 1 {
		t.Errorf("a lost answer: %v after %d", err, puts)
	}
	if res, err := c.StartJob(ctx, "dev_1", "job_1", start); err != nil || res.Answer.Text != "started" {
		t.Errorf("%+v %v", res, err)
	}
	if list, err := c.Jobs(ctx); err != nil || len(list.Jobs) != 1 || lists != 2 {
		t.Errorf("%+v %v after %d", list, err, lists)
	}
	at, start0 := int64(41200), int64(0)
	for want, ask := range map[string]struct {
		part contract.JobRead
		wait time.Duration
	}{
		"ask=q&tail=100":               {contract.JobRead{Max: 100}, 0},
		"ask=q&tail=100&waitMs=1500":   {contract.JobRead{Max: 100}, 1500 * time.Millisecond},
		"ask=q&from=41200&waitMs=1500": {contract.JobRead{From: &at}, 1500 * time.Millisecond},
		"ask=q&from=0":                 {contract.JobRead{From: &start0, Max: 100}, 0}, // the first byte is a place too
		"ask=q&find=loss+0":            {contract.JobRead{Find: "loss 0"}, 0},
	} {
		if out, err := c.JobOutput(ctx, "dev_1", "job_1", "q", ask.part, ask.wait); err != nil || out.Kept.Text != want {
			t.Errorf("%+v %v, want %q", out, err, want)
		}
	}
	if j, err := c.StopJob(ctx, "dev_1", "job_1", start); err != nil || j.Answer.Text != "stopped" {
		t.Errorf("%+v %v", j, err)
	}
	for on, want := range map[string]string{"": "cwd=a+b%2F%C3%BC&spaceId=spc_1", "dev_2": "cwd=a+b%2F%C3%BC&on=dev_2&spaceId=spc_1"} {
		if m, err := c.DataMissing(ctx, "spc_1", "a b/ü", on); err != nil || m.Folder != want {
			t.Errorf("%q %v", m.Folder, err)
		}
	}
}

// Whoever has the last list gets no second one while the hub has nothing new, and a hub that knows no marks is asked as before.
func TestJobsAfter(t *testing.T) {
	name, mark, asked, whole := "a", `W/"1"`, []string(nil), 0
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/jobs", func(w http.ResponseWriter, r *http.Request) {
		seen := r.Header.Get("If-None-Match")
		asked = append(asked, seen)
		if mark != "" {
			w.Header().Set("ETag", mark)
			if seen == mark {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		whole++
		writeJSON(w, 200, contract.JobsResponse{Jobs: []contract.JobView{{DeviceID: "dev_1", JobRef: contract.JobRef{Name: name}}},
			Reports: []contract.Signed{{Text: "report " + name}}})
	})
	c, last := newClient(t, mux), JobList{}
	look := func(want string) {
		t.Helper()
		next, err := c.JobsAfter(t.Context(), last)
		if err != nil {
			t.Fatal(err)
		}
		all, err := next.Jobs()
		if err != nil || len(all.Jobs) != 1 || all.Jobs[0].Name != want || len(all.Reports) != 1 || all.Reports[0].Text != "report "+want {
			t.Fatalf("%+v %v, not %q", all, err, want)
		}
		all.Jobs[0].Name, all.Reports[0].Text = "changed by its reader", ""
		last = next
	}
	look("a")
	look("a")
	look("a")
	name, mark = "b", `W/"2"`
	look("b")
	look("b")
	if whole != 2 || !slices.Equal(asked, []string{"", `W/"1"`, `W/"1"`, `W/"1"`, `W/"2"`}) {
		t.Errorf("%d whole lists for %q", whole, asked)
	}
	name, mark = "c", ""
	look("c")
	name = "d"
	look("d")
	if whole != 4 || asked[len(asked)-1] != "" {
		t.Errorf("a hub without marks: %d whole lists for %q", whole, asked)
	}
}
