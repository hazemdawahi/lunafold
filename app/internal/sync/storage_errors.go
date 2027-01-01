package sync

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// errorBodyMaxBytes bounds how much of an error body is read (files-api.md §1: JSON bodies ≤ 1 MiB).
const errorBodyMaxBytes = 1 << 20

// errorFromResponse maps a non-accepted HTTP answer to *contract.Error: the code of the router's
// error body (files-api.md §3.1) with this program's own words, else the closest catalog code for
// the status (Cloudflare edge pages, proxies). Retry-After (seconds or an HTTP date) fills
// RetryAfterMs when the body has none.
func errorFromResponse(resp *http.Response) *contract.Error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyMaxBytes))
	var body contract.ErrorResponse
	var e *contract.Error
	if json.Unmarshal(raw, &body) == nil && body.Error.Code != "" {
		e = contract.HubError(body.Error, resp.StatusCode)
		if e.RetryAfterMs == 0 {
			if v, ok := e.Details["retryAfterMs"].(float64); ok && v > 0 {
				e.RetryAfterMs = int64(v)
			}
		}
	} else {
		code := codeForStatus(resp.StatusCode)
		e = contract.NewError(code, fmt.Sprintf("HTTP %d from the router", resp.StatusCode))
		e.Status = resp.StatusCode
	}
	if e.RetryAfterMs == 0 {
		e.RetryAfterMs = parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
	}
	return e
}

// codeForStatus is the catalog code for a status without a Lunafold error body.
func codeForStatus(status int) contract.ErrorCode {
	switch {
	case status == http.StatusUnauthorized:
		return contract.CodeUnauthorized
	case status == http.StatusForbidden:
		return contract.CodeForbidden
	case status == http.StatusNotFound:
		return contract.CodeNotFound
	case status == http.StatusMethodNotAllowed:
		return contract.CodeMethodNotAllowed
	case status == http.StatusRequestEntityTooLarge:
		return contract.CodeTooLarge
	case status == http.StatusTooManyRequests, status == http.StatusRequestTimeout:
		return contract.CodeRateLimited
	case status == http.StatusInternalServerError:
		return contract.CodeInternal
	case status >= 500:
		return contract.CodeUnavailable
	default:
		return contract.CodeBadRequest
	}
}

// parseRetryAfter returns the Retry-After delay in milliseconds (0 when absent or invalid).
func parseRetryAfter(v string, now time.Time) int64 {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		if secs <= 0 {
			return 0
		}
		return secs * 1000
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d.Milliseconds()
		}
	}
	return 0
}
