package routerapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The routes of the commands that run on the owner's devices (jobs.md §12, §13), with the token of a computer.

// StartJob is PUT /v1/devices/{deviceId}/jobs/{jobId}, once: whoever asks again after a lost answer has to remember that there
// was one (jobs.md §13.2). A nil error is the device's own word.
func (c *Client) StartJob(ctx context.Context, deviceID, jobID string, r contract.JobStartRequest) (contract.JobStartResult, error) {
	var out contract.JobStartResult
	_, err := c.Do(ctx, Request{Method: http.MethodPut, Path: jobPath(deviceID, jobID), Body: r}, &out)
	return out, err
}

// Jobs is GET /v1/jobs.
func (c *Client) Jobs(ctx context.Context) ([]contract.JobView, error) {
	var out contract.JobsResponse
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/jobs", Retry: true}, &out)
	return out.Jobs, err
}

// JobOutput is GET /v1/devices/{deviceId}/jobs/{jobId}/output with the last tail bytes, after news or wait at the latest (0: at
// once).
func (c *Client) JobOutput(ctx context.Context, deviceID, jobID string, tail int64, wait time.Duration) (contract.JobOutputResponse, error) {
	q := url.Values{"tail": {strconv.FormatInt(tail, 10)}}
	if wait > 0 {
		q.Set("waitMs", strconv.FormatInt(wait.Milliseconds(), 10))
	}
	var out contract.JobOutputResponse
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: jobPath(deviceID, jobID) + "/output?" + q.Encode(), Retry: wait == 0}, &out)
	return out, err
}

// StopJob is POST /v1/devices/{deviceId}/jobs/{jobId}/stop. A second one changes nothing.
func (c *Client) StopJob(ctx context.Context, deviceID, jobID string) (contract.JobView, error) {
	var out contract.JobStopResponse
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: jobPath(deviceID, jobID) + "/stop", Body: struct{}{}, Retry: true}, &out)
	return out.Job, err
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
