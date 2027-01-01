package routerapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The routes of the commands that run on the owner's devices (jobs.md §12, §13, §15), with the token of a computer. What they
// give is what the hub says: only a Signed of it is somebody's word, and tools.Signed looks at that.

// StartJob is PUT /v1/devices/{deviceId}/jobs/{jobId}, once: whoever asks again after a lost answer has to remember that there
// was one (jobs.md §13.2).
func (c *Client) StartJob(ctx context.Context, deviceID, jobID string, r contract.SignedAsk) (contract.SignedAnswer, error) {
	var out contract.SignedAnswer
	_, err := c.Do(ctx, Request{Method: http.MethodPut, Path: jobPath(deviceID, jobID), Body: r}, &out)
	return out, err
}

// JobList is an answer of GET /v1/jobs and its mark (jobs.md §12), "" from a hub that gives none.
type JobList struct {
	mark string
	body json.RawMessage
}

// Jobs reads the list anew each time, so whoever gets one may change it.
func (l JobList) Jobs() (contract.JobsResponse, error) {
	var out contract.JobsResponse
	err := json.Unmarshal(l.body, &out)
	return out, err
}

// Jobs is GET /v1/jobs.
func (c *Client) Jobs(ctx context.Context) (contract.JobsResponse, error) {
	l, err := c.JobsAfter(ctx, JobList{})
	if err != nil {
		return contract.JobsResponse{}, err
	}
	return l.Jobs()
}

// JobsAfter is GET /v1/jobs for whoever has last already. When the hub has nothing new it sends no list, and the answer is last.
func (c *Client) JobsAfter(ctx context.Context, last JobList) (JobList, error) {
	next := JobList{mark: last.mark}
	status, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/jobs", Retry: true, Mark: &next.mark}, &next.body)
	if err != nil {
		return JobList{}, err
	}
	if status == http.StatusNotModified {
		return last, nil
	}
	return next, nil
}

// JobOutput is GET /v1/devices/{deviceId}/jobs/{jobId}/output with one part, after news or wait at the latest (0: at once): what
// stands from the byte From on, the lines with Find, or the last Max bytes.
func (c *Client) JobOutput(ctx context.Context, deviceID, jobID, ask string, part contract.JobRead, wait time.Duration) (contract.SignedAnswer, error) {
	q := url.Values{"ask": {ask}}
	switch {
	case part.From != nil:
		q.Set("from", strconv.FormatInt(*part.From, 10))
	case part.Find != "":
		q.Set("find", part.Find)
	default:
		q.Set("tail", strconv.Itoa(part.Max))
	}
	if wait > 0 {
		q.Set("waitMs", strconv.FormatInt(wait.Milliseconds(), 10))
	}
	var out contract.SignedAnswer
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: jobPath(deviceID, jobID) + "/output?" + q.Encode(), Retry: wait == 0}, &out)
	return out, err
}

// StopJob is POST /v1/devices/{deviceId}/jobs/{jobId}/stop. A second one changes nothing.
func (c *Client) StopJob(ctx context.Context, deviceID, jobID string, r contract.SignedAsk) (contract.SignedAnswer, error) {
	var out contract.SignedAnswer
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: jobPath(deviceID, jobID) + "/stop", Body: r, Retry: true}, &out)
	return out, err
}

// DataMissing is GET /v1/data/missing (data-moves.md §8.1): on "" asks what this device needs for a start in cwd, else what of
// that device's results is not here.
func (c *Client) DataMissing(ctx context.Context, spaceID, cwd, on string) (contract.DataMissing, error) {
	q := url.Values{"spaceId": {spaceID}, "cwd": {cwd}}
	if on != "" {
		q.Set("on", on)
	}
	var out contract.DataMissing
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/data/missing?" + q.Encode(), Retry: true}, &out)
	return out, err
}

func jobPath(deviceID, jobID string) string {
	return "/v1/devices/" + url.PathEscape(deviceID) + "/jobs/" + url.PathEscape(jobID)
}
