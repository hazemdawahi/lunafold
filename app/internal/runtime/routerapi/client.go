// Package routerapi is the device's HTTP client for the router (files-api.md): error bodies,
// User-Agent, retries of retryable errors, and the routes the runtime and CLI use.
package routerapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// maxErrorBody bounds how much of an error response is read. The answer to a removed machine holds lists (trust.md §10.2).
const maxErrorBody = 2 * contract.TrustAnswerMaxBytes

// Client calls the router with a bearer token.
type Client struct {
	BaseURL   string // router origin, no trailing slash
	UserAgent string
	HTTP      *http.Client
	// Token returns the device token; tokens are never logged.
	Token func(ctx context.Context) (string, error)
	// Attempts is the number of tries for retryable failures of idempotent calls (default 3).
	Attempts int
	// Sleep waits between attempts (tests replace it).
	Sleep func(ctx context.Context, d time.Duration) error
}

// WithToken returns a copy that authenticates with a fixed token (an in-memory admin token).
func (c *Client) WithToken(token string) *Client {
	cp := *c
	cp.Token = func(context.Context) (string, error) { return token, nil }
	return &cp
}

// HTTPClient is what the requests go through.
func (c *Client) HTTPClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Request describes one call.
type Request struct {
	Method string
	Path   string // starts with /v1
	Body   any    // JSON-encoded when non-nil
	// NoAuth sends no Authorization header (enrollment).
	NoAuth bool
	// Retry allows retries of retryable failures (idempotent calls only).
	Retry bool
	// Claim is the secret of a computer that asks to join (trust.md §15.2); it goes in a header and never into a log.
	Claim string
	// Mark is the mark of what the caller has already, "" for nothing (jobs.md §12). When that is still all, the status is 304
	// and out stays as it is; else Mark is that of the new answer. Nil asks for no mark.
	Mark *string
}

// Do performs the request and decodes a 2xx JSON body into out (when non-nil). It returns the
// HTTP status. Router error bodies become *contract.Error.
func (c *Client) Do(ctx context.Context, req Request, out any) (int, error) {
	attempts := 1
	if req.Retry {
		attempts = c.Attempts
		if attempts <= 0 {
			attempts = 3
		}
	}
	sleep := c.Sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		status, retryAfter, err := c.once(ctx, req, out)
		if err == nil {
			return status, nil
		}
		lastErr = err
		if !retryable(err) || i == attempts-1 || ctx.Err() != nil {
			return status, err
		}
		wait := time.Duration(rand.Int64N(int64(time.Second)<<i)) + retryAfter
		if wait > 30*time.Second {
			if contract.IsCode(err, contract.CodePlatformQuotaExceeded) {
				return status, err // it holds until the next UTC day, which no call waits for (files-api.md §1)
			}
			wait = 30 * time.Second
		}
		if err := sleep(ctx, wait); err != nil {
			return status, lastErr
		}
	}
	return 0, lastErr
}

func retryable(err error) bool {
	var e *contract.Error
	if errors.As(err, &e) {
		return e.Retryable
	}
	var ne *netError
	return errors.As(err, &ne)
}

// netError marks transport failures (always retryable for idempotent calls).
type netError struct{ err error }

// Error is read by a person too, so the cause is for the log alone (LogValue), as with an error of the hub (contract.HubError).
func (e *netError) Error() string { return "this computer has no connection to your hub" }
func (e *netError) Unwrap() error { return e.err }
func (e *netError) LogValue() slog.Value {
	return slog.StringValue("router unreachable: " + e.err.Error())
}

// answerError is an answer that is not of a hub, such as the page of a network that wants a sign-in first.
type answerError struct {
	of  string
	err error
}

func (e *answerError) Error() string { return contract.HubWords("") }
func (e *answerError) Unwrap() error { return e.err }
func (e *answerError) LogValue() slog.Value {
	return slog.StringValue("routerapi: decode " + e.of + ": " + e.err.Error())
}

// Unreachable reports whether err is a transport failure: the router did not answer.
func Unreachable(err error) bool {
	var ne *netError
	return errors.As(err, &ne)
}

func (c *Client) once(ctx context.Context, req Request, out any) (int, time.Duration, error) {
	var body io.Reader
	if req.Body != nil {
		data, err := contract.Marshal(req.Body)
		if err != nil {
			return 0, 0, fmt.Errorf("routerapi: encode: %w", err)
		}
		body = bytes.NewReader(data)
	}
	hreq, err := http.NewRequestWithContext(ctx, req.Method, strings.TrimRight(c.BaseURL, "/")+req.Path, body)
	if err != nil {
		return 0, 0, fmt.Errorf("routerapi: %w", err)
	}
	if req.Body != nil {
		hreq.Header.Set("Content-Type", "application/json")
	}
	hreq.Header.Set("Accept", "application/json")
	if c.UserAgent != "" {
		hreq.Header.Set("User-Agent", c.UserAgent)
	}
	if req.Claim != "" {
		hreq.Header.Set("Lunafold-Claim", req.Claim)
	}
	if !req.NoAuth {
		if c.Token == nil {
			return 0, 0, contract.NewError(contract.CodeUnauthorized, "no device token")
		}
		tok, err := c.Token(ctx)
		if err != nil {
			return 0, 0, err
		}
		hreq.Header.Set("Authorization", "Bearer "+tok)
	}
	if req.Mark != nil && *req.Mark != "" {
		hreq.Header.Set("If-None-Match", *req.Mark)
	}
	var conn atomic.Pointer[net.Conn]
	hreq = hreq.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { conn.Store(&i.Conn) }}))
	resp, err := c.HTTPClient().Do(hreq)
	if err != nil {
		// No answer in its time: the connection is taken for dead and closed. On HTTP/2 the next request would go out on it again
		// (files-api.md §1, "Stalled requests").
		var late net.Error
		if on := conn.Load(); on != nil && errors.As(err, &late) && late.Timeout() {
			_ = (*on).Close()
		}
		if ctx.Err() != nil {
			return 0, 0, ctx.Err()
		}
		return 0, 0, &netError{err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified && req.Mark != nil && *req.Mark != "" {
		return resp.StatusCode, 0, nil
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if out == nil || resp.StatusCode == http.StatusNoContent {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBody))
			return resp.StatusCode, 0, nil
		}
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return resp.StatusCode, 0, &answerError{of: req.Method + " " + req.Path, err: err}
		}
		if req.Mark != nil {
			*req.Mark = resp.Header.Get("ETag")
		}
		return resp.StatusCode, 0, nil
	}
	e := decodeError(resp)
	var retryAfter time.Duration
	if e.RetryAfterMs > 0 {
		retryAfter = time.Duration(e.RetryAfterMs) * time.Millisecond
	}
	return resp.StatusCode, retryAfter, e
}

func decodeError(resp *http.Response) *contract.Error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	var er contract.ErrorResponse
	if err := json.Unmarshal(data, &er); err == nil && er.Error.Code != "" {
		return contract.HubError(er.Error, resp.StatusCode)
	}
	code := contract.CodeInternal
	retry := resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		code = contract.CodeUnauthorized
	case http.StatusForbidden:
		code = contract.CodeForbidden
	case http.StatusNotFound:
		code = contract.CodeNotFound
	case http.StatusTooManyRequests:
		code = contract.CodeRateLimited
	case http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusGatewayTimeout:
		code = contract.CodeUnavailable
	}
	e := contract.HubError(contract.ErrorBody{Code: code, Message: fmt.Sprintf("router answered %d", resp.StatusCode)}, resp.StatusCode)
	e.Retryable = retry
	return e
}
