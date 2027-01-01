package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
)

// StorageOptions configure the HTTP Storage client (files-api.md).
type StorageOptions struct {
	// BaseURL is the router origin, e.g. "https://lunafold-ab12cd.example.workers.dev" (config.md §1
	// routerUrl, no trailing slash, without /v1).
	BaseURL string
	// Token returns the device token (lfd_…) for a request. It is called per attempt, so a rotated
	// token is picked up on the next retry. Never logged.
	Token func(ctx context.Context) (string, error)
	// UserAgent is sent on every request: contract.UserAgent(version, os, arch, kind) (stream.md §1).
	UserAgent string
	// HTTPClient defaults to a client without an overall timeout (ctx bounds every call).
	HTTPClient *http.Client
	// Clock times retry waits (default contract.SystemClock).
	Clock contract.Clock
	// Caps returns the effective plan caps from welcome/settings.changed; nil means Paid caps.
	Caps func() contract.Caps
	// UploadConcurrency is the number of parallel blob uploads (default uploadConcurrency).
	UploadConcurrency int
}

// HTTPStorage is the device's files-api.md client. It implements contract.Storage and adds
// BatchGet, Devices, Guards and RejectGuard.
type HTTPStorage struct {
	base        *url.URL
	token       func(ctx context.Context) (string, error)
	userAgent   string
	client      *http.Client
	clock       contract.Clock
	caps        func() contract.Caps
	concurrency int
	// stall abandons an attempt that waits on the network this long without progress (stallWatch);
	// offlineAfterMs.
	stall time.Duration
	// sleep waits between retries; tests replace it.
	sleep func(ctx context.Context, d time.Duration) error
	// room and roomNow are what the router told last (Room; nil: nothing), hold what HoldOf hands out.
	room, roomNow, roomBig atomic.Pointer[int64]
	hold                   *pace.Hold
	bodies                 atomic.Int64 // the requests with a body that are on their way (stallWatch)
	died                   atomic.Int64 // when the device's socket found the line dead (LineDied)
}

var (
	_ contract.Storage    = (*HTTPStorage)(nil)
	_ contract.RoomTeller = (*HTTPStorage)(nil)
)

// NewStorage returns the HTTP Storage client.
func NewStorage(opts StorageOptions) (contract.Storage, error) {
	return newHTTPStorage(opts)
}

func newHTTPStorage(opts StorageOptions) (*HTTPStorage, error) {
	u, err := url.Parse(strings.TrimRight(opts.BaseURL, "/"))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "storage: invalid base URL %q", opts.BaseURL)
	}
	if opts.Token == nil {
		return nil, contract.NewError(contract.CodeInvalidRequest, "storage: Token is required")
	}
	if opts.UserAgent == "" {
		return nil, contract.NewError(contract.CodeInvalidRequest, "storage: UserAgent is required")
	}
	s := &HTTPStorage{base: u, token: opts.Token, userAgent: opts.UserAgent, client: opts.HTTPClient,
		clock: opts.Clock, caps: opts.Caps, concurrency: opts.UploadConcurrency,
		stall: contract.OfflineAfterMs * time.Millisecond, hold: newHold()}
	if s.client == nil {
		s.client = &http.Client{}
	}
	if s.clock == nil {
		s.clock = contract.SystemClock
	}
	if s.caps == nil {
		s.caps = func() contract.Caps { return contract.CapsFor(contract.PlanPaid) }
	}
	if s.concurrency <= 0 {
		s.concurrency = contract.UploadConcurrency
	}
	s.sleep = s.clockSleep
	return s, nil
}

func (s *HTTPStorage) clockSleep(ctx context.Context, d time.Duration) error {
	t := s.clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C():
		return nil
	}
}

// request is one logical HTTP call; body is re-opened for every attempt.
type request struct {
	method string
	path   string
	query  url.Values
	header http.Header
	ctype  string
	length int64
	body   func() (io.ReadCloser, error)
	// okStatus lists the accepted statuses (default 200).
	okStatus []int
}

func jsonRequest(method, path string, v any, ok ...int) (request, error) {
	b, err := contract.Marshal(v)
	if err != nil {
		return request{}, contract.NewError(contract.CodeInvalidRequest, err.Error())
	}
	return request{method: method, path: path, ctype: "application/json", length: int64(len(b)),
		body: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }, okStatus: ok}, nil
}

// attemptError is a failed attempt; unknown marks one whose request may have reached the router.
type attemptError struct {
	err     *contract.Error
	unknown bool
}

// do sends req, retrying retryable errors until ctx ends, except two that the caller handles: locked, and
// platform_quota_exceeded, which holds until the next UTC day: a call that slept that long would keep the locks of its
// caller. The same body bytes, and so the same idempotencyKey, go out on every attempt. It returns the
// response of an accepted status; the caller closes its body. unknownBefore reports whether an
// earlier attempt may have been processed by the router.
func (s *HTTPStorage) do(ctx context.Context, req request) (resp *http.Response, unknownBefore bool, err error) {
	limit, limited := ctx.Value(retryLimitKey{}).(time.Duration)
	var failing time.Time // the first failed attempt (retryLimitKey)
	for attempt := 0; ; attempt++ {
		resp, aerr := s.attempt(ctx, req)
		if aerr == nil {
			return resp, unknownBefore, nil
		}
		if ctx.Err() != nil {
			return nil, unknownBefore, fmt.Errorf("storage %s %s: %w", req.method, req.path, ctx.Err())
		}
		e := aerr.err
		if !e.Retryable || e.Code == contract.CodeLocked || e.Code == contract.CodePlatformQuotaExceeded {
			return nil, unknownBefore, e
		}
		unknownBefore = unknownBefore || aerr.unknown
		wait := retryWait(e, attempt)
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < wait {
			return nil, unknownBefore, e
		}
		if limited {
			now := s.clock.Now()
			if failing.IsZero() {
				failing = now
			}
			if now.Add(wait).Sub(failing) > limit {
				return nil, unknownBefore, e
			}
		}
		if err := s.pause(ctx, wait); err != nil {
			if errors.Is(err, errPullDue) {
				return nil, unknownBefore, e
			}
			return nil, unknownBefore, fmt.Errorf("storage %s %s: %w", req.method, req.path, err)
		}
	}
}

// retryWaitsKey: in the context of the engine's retry round (engine.retryRound), a context the
// engine ends when a head came to pull. An operation that keeps failing then stops retrying and
// returns its last error, so the round ends and the pull runs before the next one.
type retryWaitsKey struct{}

func withRetryWaits(ctx, waits context.Context) context.Context {
	return context.WithValue(ctx, retryWaitsKey{}, waits)
}

// retryLimitKey: in the context of a blob upload (engine.uploadBlobs), how long a request that keeps
// failing is sent again, counted from its first failed attempt. An upload has no deadline for all
// its pieces (D-99, D-322), so without this limit a router that is away would hold the round, and
// with it every pull and every call of the runtime, for as long as it is away. An attempt that
// makes progress is never cut by it.
type retryLimitKey struct{}

// WithRetryLimit is withRetryLimit for the sync of the agents' state (state.md §13.6).
func WithRetryLimit(ctx context.Context, d time.Duration) context.Context {
	return withRetryLimit(ctx, d)
}

func withRetryLimit(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, retryLimitKey{}, d)
}

// errPullDue ends a wait between attempts (retryWaitsKey).
var errPullDue = errors.New("storage: a pull is due")

// pause waits d between attempts; in a retry round it also ends when a pull came due.
func (s *HTTPStorage) pause(ctx context.Context, d time.Duration) error {
	waits, _ := ctx.Value(retryWaitsKey{}).(context.Context)
	if waits == nil {
		return s.sleep(ctx, d)
	}
	pctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(waits, func() { cancel(errPullDue) })()
	err := s.sleep(pctx, d)
	if errors.Is(context.Cause(pctx), errPullDue) {
		return errPullDue
	}
	return err
}

// retryWait is the router's retryAfterMs when given, else full-jitter backoff on the
// reconnectBaseMs/reconnectFactor/reconnectMaxMs schedule (config.md §9).
func retryWait(e *contract.Error, attempt int) time.Duration {
	if e.RetryAfterMs > 0 {
		return time.Duration(e.RetryAfterMs) * time.Millisecond
	}
	ceil := float64(contract.ReconnectBaseMs)
	for i := 0; i < attempt && ceil < contract.ReconnectMaxMs; i++ {
		ceil *= contract.ReconnectFactor
	}
	ceil = min(ceil, contract.ReconnectMaxMs)
	return time.Duration(rand.Float64()*ceil) * time.Millisecond
}

func (s *HTTPStorage) attempt(ctx context.Context, req request) (*http.Response, *attemptError) {
	u := *s.base
	u.Path = s.base.Path + req.path
	u.RawPath = ""
	if len(req.query) > 0 {
		u.RawQuery = req.query.Encode()
	}
	actx, cancel := context.WithCancelCause(ctx)
	watch := startStallWatch(s.clock, s.stall, &s.bodies, &s.died, cancel)
	release := func() {
		watch.stop()
		cancel(nil)
	}
	var body io.ReadCloser
	if req.body != nil {
		b, err := req.body()
		if err != nil {
			release()
			return nil, &attemptError{err: localError(err)}
		}
		body = &progressBody{rc: b, w: watch}
		s.bodies.Add(1)
		defer s.bodies.Add(-1)
	}
	hreq, err := http.NewRequestWithContext(httptrace.WithClientTrace(actx, watch.trace()), req.method, u.String(), body)
	if err != nil {
		if body != nil {
			body.Close()
		}
		release()
		return nil, &attemptError{err: contract.NewError(contract.CodeInvalidRequest, err.Error())}
	}
	if req.body != nil {
		hreq.ContentLength = req.length
		hreq.Header.Set("Content-Type", req.ctype)
	}
	for k, vs := range req.header {
		hreq.Header[k] = vs
	}
	tok, err := s.token(ctx)
	if err != nil {
		if body != nil {
			body.Close()
		}
		release()
		return nil, &attemptError{err: contract.NewError(contract.CodeUnauthorized, "device token unavailable: "+err.Error())}
	}
	hreq.Header.Set("Authorization", "Bearer "+tok)
	hreq.Header.Set("User-Agent", s.userAgent)
	hreq.Header.Set("Accept", "application/json")
	watch.enter()
	resp, err := s.client.Do(hreq)
	watch.leave()
	if err != nil {
		release()
		var le *localBodyError
		if errors.As(err, &le) {
			return nil, &attemptError{err: le.err}
		}
		if errors.Is(context.Cause(actx), errStalled) && ctx.Err() == nil {
			err = errStalled
		}
		e := contract.NewError(contract.CodeUnavailable, "request failed: "+err.Error())
		return nil, &attemptError{err: e, unknown: true}
	}
	resp.Body = &watchedBody{rc: resp.Body, w: watch, ctx: actx, release: release}
	ok := req.okStatus
	if len(ok) == 0 {
		ok = []int{http.StatusOK}
	}
	for _, st := range ok {
		if resp.StatusCode == st {
			return resp, nil
		}
	}
	defer resp.Body.Close()
	e := errorFromResponse(resp)
	return nil, &attemptError{err: e, unknown: e.Status >= 500}
}

// localBodyError aborts a request whose body source failed (file changed or vanished).
type localBodyError struct{ err *contract.Error }

func (e *localBodyError) Error() string { return e.err.Error() }

func localError(err error) *contract.Error {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce
	}
	var le *localBodyError
	if errors.As(err, &le) {
		return le.err
	}
	return contract.NewError(contract.CodeInternal, err.Error())
}

// getJSON and postJSON decode a JSON answer into out.
func (s *HTTPStorage) getJSON(ctx context.Context, path string, q url.Values, out any) error {
	resp, _, err := s.do(ctx, request{method: http.MethodGet, path: path, query: q})
	if err != nil {
		return err
	}
	return decodeBody(resp, out)
}

func (s *HTTPStorage) sendJSON(ctx context.Context, method, path string, in, out any, ok ...int) error {
	req, err := jsonRequest(method, path, in, ok...)
	if err != nil {
		return err
	}
	resp, _, err := s.do(ctx, req)
	if err != nil {
		return err
	}
	return decodeBody(resp, out)
}

func decodeBody(resp *http.Response, out any) error {
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return contract.NewError(contract.CodeUnavailable, "invalid response body: "+err.Error())
	}
	return nil
}

func nsPath(ns, suffix string) string { return "/v1/ns/" + url.PathEscape(ns) + suffix }
