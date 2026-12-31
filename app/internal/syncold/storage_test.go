package sync

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// listenA1 listens on 127.0.0.1 in this builder's port range (18100-18199).
func listenA1(t testing.TB) net.Listener {
	t.Helper()
	for p := 18100; p <= 18199; p++ {
		if l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p)); err == nil {
			return l
		}
	}
	t.Fatal("no free port in 18100-18199")
	return nil
}

type stubCall struct {
	method, path string
	query        url.Values
	header       http.Header
	body         []byte
}

// stubRouter records the requests an HTTPStorage sends and the retry waits it takes.
type stubRouter struct {
	mu    gosync.Mutex
	calls []stubCall
	waits []time.Duration
}

func (r *stubRouter) add(c stubCall) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, c)
	return len(r.calls)
}

func (r *stubRouter) Calls() []stubCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]stubCall(nil), r.calls...)
}

func (r *stubRouter) Waits() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Duration(nil), r.waits...)
}

type stubHandler func(w http.ResponseWriter, r *http.Request, body []byte, n int)

// newStubStorage serves h on a local port and returns a client whose retry waits are recorded
// instead of slept.
func newStubStorage(t *testing.T, opts StorageOptions, h stubHandler) (*HTTPStorage, *stubRouter) {
	t.Helper()
	stub := &stubRouter{}
	srv := &httptest.Server{Listener: listenA1(t), Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		n := stub.add(stubCall{method: r.Method, path: r.URL.Path, query: r.URL.Query(), header: r.Header.Clone(), body: body})
		h(w, r, body, n)
	})}}
	srv.Start()
	t.Cleanup(srv.Close)
	if opts.BaseURL == "" {
		opts.BaseURL = srv.URL + "/"
	}
	if opts.Token == nil {
		opts.Token = func(context.Context) (string, error) { return "lfd_fake_test_token", nil }
	}
	if opts.UserAgent == "" {
		opts.UserAgent = "lunafold/0.0.0-test (darwin; arm64; laptop)"
	}
	s, err := newHTTPStorage(opts)
	if err != nil {
		t.Fatal(err)
	}
	s.sleep = func(ctx context.Context, d time.Duration) error {
		stub.mu.Lock()
		stub.waits = append(stub.waits, d)
		stub.mu.Unlock()
		return ctx.Err()
	}
	return s, stub
}

func writeErrBody(w http.ResponseWriter, status int, code contract.ErrorCode, retryable bool, retryAfterMs int64, details map[string]any) {
	b := contract.ErrorBody{Code: code, Message: string(code), Retryable: retryable, Details: details}
	if retryAfterMs > 0 {
		b.RetryAfterMs = &retryAfterMs
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(contract.ErrorResponse{Error: b})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func blobOf(data []byte) contract.BlobSource {
	return contract.BlobSource{SHA256: contract.SHA256Hex(data), Size: int64(len(data)),
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }}
}

func testKey() string { return contract.NewULID(time.Now()) }

func mkdirCommit(key string, paths ...string) contract.CommitRequest {
	req := contract.CommitRequest{IdempotencyKey: key}
	for _, p := range paths {
		req.Changes = append(req.Changes, contract.Mkdir(p, contract.BaseAbsent(), 1700000000000))
	}
	return req
}

func TestNewStorageValidatesOptions(t *testing.T) {
	tok := func(context.Context) (string, error) { return "lfd_fake", nil }
	for _, o := range []StorageOptions{
		{BaseURL: "ftp://x", Token: tok, UserAgent: "ua"},
		{BaseURL: "http://", Token: tok, UserAgent: "ua"},
		{BaseURL: "http://127.0.0.1:18100", UserAgent: "ua"},
		{BaseURL: "http://127.0.0.1:18100", Token: tok},
	} {
		if _, err := NewStorage(o); !contract.IsCode(err, contract.CodeInvalidRequest) {
			t.Errorf("NewStorage(%+v) = %v, want invalid_request", o.BaseURL, err)
		}
	}
}

func TestStorageCommitRetriesResendSameKeyAndBody(t *testing.T) {
	var tokens atomic.Int32
	s, stub := newStubStorage(t, StorageOptions{Token: func(context.Context) (string, error) {
		return "lfd_fake_" + strconv.Itoa(int(tokens.Add(1))), nil
	}}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		switch n {
		case 1:
			writeErrBody(w, 503, contract.CodeUnavailable, true, 0, nil)
		case 2:
			// The connection drops after the request was sent: the outcome is unknown.
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
		default:
			writeJSON(w, 200, contract.CommitResult{Seq: 7, CommittedAt: 1})
		}
	})
	key := testKey()
	res, err := s.Commit(context.Background(), "spc_A", mkdirCommit(key, "a", "a/b"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Seq != 7 {
		t.Fatalf("seq = %d", res.Seq)
	}
	calls := stub.Calls()
	if len(calls) != 3 || len(stub.Waits()) != 2 {
		t.Fatalf("%d calls, %d waits; want 3 and 2", len(calls), len(stub.Waits()))
	}
	for i, c := range calls {
		if c.method != http.MethodPost || c.path != "/v1/ns/spc_A/commit" {
			t.Errorf("call %d: %s %s", i, c.method, c.path)
		}
		if !bytes.Equal(c.body, calls[0].body) {
			t.Errorf("call %d body differs from the first attempt", i)
		}
		var got contract.CommitRequest
		if err := json.Unmarshal(c.body, &got); err != nil || got.IdempotencyKey != key {
			t.Errorf("call %d: idempotencyKey %q (%v), want %q", i, got.IdempotencyKey, err, key)
		}
		if want := "Bearer lfd_fake_" + strconv.Itoa(i+1); c.header.Get("Authorization") != want {
			t.Errorf("call %d: Authorization %q, want a token fetched per attempt", i, c.header.Get("Authorization"))
		}
		if c.header.Get("User-Agent") != "lunafold/0.0.0-test (darwin; arm64; laptop)" || c.header.Get("Content-Type") != "application/json" {
			t.Errorf("call %d headers: %v", i, c.header)
		}
	}
	for _, w := range stub.Waits() {
		if w < 0 || w > time.Duration(contract.ReconnectMaxMs)*time.Millisecond {
			t.Errorf("backoff wait %v outside [0, reconnectMaxMs]", w)
		}
	}
}

func TestStorageRetryWaitsFollowRouterHints(t *testing.T) {
	cases := []struct {
		name   string
		header string
		bodyMs int64
		detail bool
		want   time.Duration
	}{
		{"Retry-After seconds", "3", 0, false, 3 * time.Second},
		{"retryAfterMs wins over the header", "3", 1500, false, 1500 * time.Millisecond},
		{"details.retryAfterMs", "", 0, true, 2500 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, stub := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
				if n == 1 {
					if tc.header != "" {
						w.Header().Set("Retry-After", tc.header)
					}
					var details map[string]any
					if tc.detail {
						details = map[string]any{"retryAfterMs": 2500}
					}
					writeErrBody(w, 429, contract.CodeRateLimited, true, tc.bodyMs, details)
					return
				}
				writeJSON(w, 200, contract.ChangesPage{Head: 3, Changes: []contract.ChangeRecord{}, NextSince: 3})
			})
			page, err := s.Changes(context.Background(), "spc_A", 0, contract.ChangesOptions{})
			if err != nil || page.Head != 3 {
				t.Fatalf("Changes = %+v, %v", page, err)
			}
			if w := stub.Waits(); len(w) != 1 || w[0] != tc.want {
				t.Fatalf("waits %v, want [%v]", w, tc.want)
			}
		})
	}
}

func TestStorageErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		status int
		header string
		body   string
		code   contract.ErrorCode
		retry  bool
		after  int64
	}{
		{"router body", 409, "", `{"error":{"code":"conflict","message":"base preconditions failed","retryable":false,"details":{"conflicts":[{"path":"a"}]}}}`, contract.CodeConflict, false, 0},
		{"body retryAfterMs", 503, "", `{"error":{"code":"unavailable","message":"x","retryable":true,"retryAfterMs":1500}}`, contract.CodeUnavailable, true, 1500},
		{"details retryAfterMs", 429, "", `{"error":{"code":"rate_limited","message":"x","retryable":true,"details":{"retryAfterMs":2500}}}`, contract.CodeRateLimited, true, 2500},
		{"header seconds", 429, "7", `{"error":{"code":"rate_limited","message":"x","retryable":true}}`, contract.CodeRateLimited, true, 7000},
		{"edge html 502", 502, "", "<html><body>Bad gateway</body></html>", contract.CodeUnavailable, true, 0},
		{"edge 500 text", 500, "", "oops", contract.CodeInternal, true, 0},
		{"edge 429 header", 429, "2", "", contract.CodeRateLimited, true, 2000},
		{"401 empty", 401, "", "", contract.CodeUnauthorized, false, 0},
		{"403 text", 403, "", "forbidden", contract.CodeForbidden, false, 0},
		{"404 text", 404, "", "nope", contract.CodeNotFound, false, 0},
		{"413 text", 413, "", "too big", contract.CodeTooLarge, false, 0},
		{"400 garbage", 400, "", "garbage{", contract.CodeBadRequest, false, 0},
		{"json without code", 503, "", `{"error":{}}`, contract.CodeUnavailable, true, 0},
		{"negative Retry-After", 503, "-4", "", contract.CodeUnavailable, true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{StatusCode: tc.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tc.body))}
			if tc.header != "" {
				resp.Header.Set("Retry-After", tc.header)
			}
			e := errorFromResponse(resp)
			if e.Code != tc.code || e.Retryable != tc.retry || e.RetryAfterMs != tc.after || e.Status != tc.status {
				t.Fatalf("got code=%s retryable=%v after=%d status=%d; want %s %v %d %d",
					e.Code, e.Retryable, e.RetryAfterMs, e.Status, tc.code, tc.retry, tc.after, tc.status)
			}
			if tc.name == "router body" {
				if l, _ := e.Details["conflicts"].([]any); len(l) != 1 {
					t.Fatalf("details not kept: %v", e.Details)
				}
			}
		})
	}
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	if got := parseRetryAfter(now.Add(5*time.Second).Format(http.TimeFormat), now); got != 5000 {
		t.Errorf("HTTP-date Retry-After = %d, want 5000", got)
	}
	if got := parseRetryAfter(now.Add(-time.Minute).Format(http.TimeFormat), now); got != 0 {
		t.Errorf("past HTTP-date Retry-After = %d, want 0", got)
	}
}

func TestStorageFinalErrorsAreNotRetried(t *testing.T) {
	lock := map[string]any{"path": "a", "lock": map[string]any{"lockId": "lck_1", "path": "a"}}
	cases := []struct {
		status    int
		code      contract.ErrorCode
		retryable bool
		details   map[string]any
	}{
		{423, contract.CodeLocked, true, lock},
		{409, contract.CodeConflict, false, nil},
		{403, contract.CodeNeverSyncedPath, false, map[string]any{"path": ".env"}},
		{401, contract.CodeUnauthorized, false, nil},
		{422, contract.CodeIdempotencyMismatch, false, nil},
		{503, contract.CodePlatformQuotaExceeded, true, map[string]any{"quota": "doRowsWrittenPerDay", "retryAfterMs": 36_000_000}},
	}
	for _, tc := range cases {
		t.Run(string(tc.code), func(t *testing.T) {
			s, stub := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
				writeErrBody(w, tc.status, tc.code, tc.retryable, 0, tc.details)
			})
			_, err := s.Commit(context.Background(), "spc_A", mkdirCommit(testKey(), "a"))
			var ce *contract.Error
			if !errors.As(err, &ce) || ce.Code != tc.code || ce.Status != tc.status {
				t.Fatalf("err = %v, want %s", err, tc.code)
			}
			if len(stub.Calls()) != 1 || len(stub.Waits()) != 0 {
				t.Fatalf("%d calls, %d waits; want exactly one attempt", len(stub.Calls()), len(stub.Waits()))
			}
			if tc.code == contract.CodeLocked {
				if l, _ := ce.Details["lock"].(map[string]any); l["lockId"] != "lck_1" {
					t.Fatalf("lock details lost: %v", ce.Details)
				}
			}
		})
	}
}

func TestStorageStopsAtContextDeadline(t *testing.T) {
	s, stub := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		writeErrBody(w, 503, contract.CodeUnavailable, true, 60000, nil)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	_, err := s.Index(ctx, "spc_A", contract.IndexOptions{})
	if !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("err = %v, want the last unavailable", err)
	}
	if len(stub.Calls()) != 1 || len(stub.Waits()) != 0 || time.Since(start) > time.Second {
		t.Fatalf("a wait past the deadline was taken: %d calls, waits %v", len(stub.Calls()), stub.Waits())
	}

	// A cancelled context ends the retry loop with the context error.
	ctx2, cancel2 := context.WithCancel(context.Background())
	s2, _ := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		cancel2()
		writeErrBody(w, 503, contract.CodeUnavailable, true, 10, nil)
	})
	if _, err := s2.Index(ctx2, "spc_A", contract.IndexOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// In the engine's retry round (retryWaitsKey), an operation the router keeps failing stops
// waiting for its next attempt once a pull came due, and returns the router's error: the round
// ends and the pull runs first. An attempt in progress runs to its end.
func TestStorageRetryRoundStopsWaitingForAPull(t *testing.T) {
	t.Run("between attempts", func(t *testing.T) {
		s, stub := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
			writeErrBody(w, 500, contract.CodeInternal, true, 0, nil)
		})
		s.sleep = func(ctx context.Context, d time.Duration) error { // a wait only its context ends
			<-ctx.Done()
			return ctx.Err()
		}
		waits, pullDue := context.WithCancel(context.Background())
		ctx, cancel := context.WithTimeout(withRetryWaits(context.Background(), waits), 5*time.Second)
		defer cancel()
		go func() {
			for len(stub.Calls()) == 0 {
				time.Sleep(time.Millisecond)
			}
			pullDue()
		}()
		start := time.Now()
		_, err := s.Commit(ctx, "spc_A", mkdirCommit(testKey(), "a"))
		if took := time.Since(start); !contract.IsCode(err, contract.CodeInternal) || len(stub.Calls()) != 1 || took > 2*time.Second {
			t.Fatalf("Commit = %v after %v and %d attempts; want the router's error once the pull came due", err, took, len(stub.Calls()))
		}
	})
	t.Run("an attempt in progress", func(t *testing.T) {
		s, _ := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
			time.Sleep(200 * time.Millisecond)
			writeJSON(w, 200, contract.CommitResult{Seq: 7, CommittedAt: 1})
		})
		waits, pullDue := context.WithCancel(context.Background())
		pullDue()
		res, err := s.Commit(withRetryWaits(context.Background(), waits), "spc_A", mkdirCommit(testKey(), "a"))
		if err != nil || res.Seq != 7 {
			t.Fatalf("Commit = %+v, %v", res, err)
		}
	})
}

func TestStorageWaitsOnTheInjectedClock(t *testing.T) {
	clock := fakes.NewClock(time.Unix(1700000000, 0))
	s, stub := newStubStorage(t, StorageOptions{Clock: clock}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		if n == 1 {
			writeErrBody(w, 503, contract.CodeUnavailable, true, 1000, nil)
			return
		}
		writeJSON(w, 200, contract.IndexPage{AsOfSeq: 4, Entries: []contract.Entry{}})
	})
	s.sleep = s.clockSleep
	done := make(chan error, 1)
	go func() {
		_, err := s.Index(context.Background(), "spc_A", contract.IndexOptions{})
		done <- err
	}()
	for i := 0; ; i++ {
		select {
		case err := <-done:
			if err != nil || len(stub.Calls()) != 2 {
				t.Fatalf("err = %v after %d calls", err, len(stub.Calls()))
			}
			return
		case <-time.After(10 * time.Millisecond):
			if len(stub.Calls()) == 2 {
				continue
			}
			if i > 500 {
				t.Fatal("retry never happened")
			}
			clock.Advance(time.Second)
		}
	}
}

func TestStorageTokenFailureSendsNothing(t *testing.T) {
	s, stub := newStubStorage(t, StorageOptions{Token: func(context.Context) (string, error) {
		return "", errors.New("keychain locked")
	}}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		writeJSON(w, 200, contract.IndexPage{})
	})
	if _, err := s.Index(context.Background(), "spc_A", contract.IndexOptions{}); !contract.IsCode(err, contract.CodeUnauthorized) {
		t.Fatalf("err = %v", err)
	}
	if len(stub.Calls()) != 0 {
		t.Fatal("a request went out without a token")
	}
}

func TestStorageCommitValidatesLocally(t *testing.T) {
	s, stub := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		writeJSON(w, 200, contract.CommitResult{Seq: 1})
	})
	ctx := context.Background()
	for _, key := range []string{"short", strings.Repeat("k", 129), "has space in the key!!"} {
		if _, err := s.Commit(ctx, "spc_A", mkdirCommit(key, "a")); !contract.IsCode(err, contract.CodeInvalidRequest) {
			t.Errorf("key %q: err = %v", key, err)
		}
	}
	big := mkdirCommit(testKey(), strings.Repeat("x", contract.CommitBodyMaxBytes))
	_, err := s.Commit(ctx, "spc_A", big)
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != contract.CodeTooLarge || ce.Details["limitName"] != "commitBodyMaxBytes" {
		t.Fatalf("err = %v, want too_large commitBodyMaxBytes", err)
	}
	if _, err := s.Restore(ctx, "spc_A", contract.RestoreRequest{Path: "a", Seq: 1, IdempotencyKey: "x"}); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Errorf("Restore with a short key: %v", err)
	}
	if len(stub.Calls()) != 0 {
		t.Fatalf("%d requests sent for invalid commits", len(stub.Calls()))
	}
}

func TestStorageQueries(t *testing.T) {
	var restores atomic.Int32
	s, stub := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/index"):
			writeJSON(w, 200, contract.IndexPage{AsOfSeq: 9, Entries: []contract.Entry{{Path: "a b/c", Kind: contract.EntryFile, Version: 9}}})
		case strings.HasSuffix(r.URL.Path, "/changes"):
			writeJSON(w, 200, contract.ChangesPage{Head: 9, NextSince: 9})
		case strings.HasSuffix(r.URL.Path, "/history"):
			writeJSON(w, 200, contract.HistoryPage{})
		case strings.HasSuffix(r.URL.Path, "/entry"):
			writeJSON(w, 200, contract.Entry{Path: "a", Kind: contract.EntryFile, Version: 6, Chunks: []contract.Chunk{{SHA256: "aa", Size: 1}}})
		case strings.HasSuffix(r.URL.Path, "/deleted"):
			writeJSON(w, 200, contract.DeletedPage{Items: []contract.DeletedItem{{Path: "gone.txt", DeletedSeq: 7}}})
		case strings.HasSuffix(r.URL.Path, "/restore") && restores.Add(1) == 1:
			writeErrBody(w, 503, contract.CodeUnavailable, true, 0, nil)
		case strings.HasSuffix(r.URL.Path, "/restore"):
			writeJSON(w, 200, contract.CommitResult{Seq: 10})
		case r.URL.Path == "/v1/devices":
			writeJSON(w, 200, contract.DevicesResponse{Devices: []contract.Device{{DeviceID: "dev_1", Kind: contract.DeviceMachine}}})
		case r.URL.Path == "/v1/guards":
			writeJSON(w, 200, contract.GuardsResponse{Guards: []contract.GuardConfirmation{{ConfirmationID: "gcf_1"}}})
		case strings.HasSuffix(r.URL.Path, "/locks"):
			writeJSON(w, 200, map[string]any{"locks": nil})
		default:
			writeErrBody(w, 404, contract.CodeNotFound, false, 0, nil)
		}
	})
	ctx := context.Background()
	page, err := s.Index(ctx, "spc_A", contract.IndexOptions{Prefix: "a b/", Cursor: "a b/a", Limit: 10})
	if err != nil || page.AsOfSeq != 9 || len(page.Entries) != 1 {
		t.Fatalf("Index = %+v, %v", page, err)
	}
	if _, err := s.Changes(ctx, "spc_A", 5, contract.ChangesOptions{Limit: 100, Compact: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.History(ctx, "spc_A", contract.HistoryOptions{Path: "a", Limit: 500, BeforeSeq: 8}); err != nil {
		t.Fatal(err)
	}
	del, err := s.Deleted(ctx, "spc_A", contract.DeletedOptions{Prefix: "docs/", Cursor: "c1", Limit: 50, Chunks: true})
	if err != nil || len(del.Items) != 1 || del.Items[0].Path != "gone.txt" {
		t.Fatalf("Deleted = %+v, %v", del, err)
	}
	rreq := contract.RestoreRequest{IdempotencyKey: testKey(), Path: "gone.txt", Seq: 7}
	if res, err := s.Restore(ctx, "spc_A", rreq); err != nil || res.Seq != 10 {
		t.Fatalf("Restore = %+v, %v", res, err)
	}
	devs, err := s.Devices(ctx)
	if err != nil || len(devs) != 1 || devs[0].Kind != contract.DeviceMachine {
		t.Fatalf("Devices = %+v, %v", devs, err)
	}
	gs, err := s.Guards(ctx, false)
	if err != nil || len(gs) != 1 {
		t.Fatalf("Guards = %+v, %v", gs, err)
	}
	locks, err := s.Locks(ctx, "spc_A", "")
	if err != nil || locks == nil || len(locks) != 0 {
		t.Fatalf("Locks = %#v, %v", locks, err)
	}
	if en, err := s.EntryAt(ctx, "spc_A", "a", 6); err != nil || en.Version != 6 || len(en.Chunks) != 1 {
		t.Fatalf("EntryAt = %+v, %v", en, err)
	}
	calls := stub.Calls()
	want := []struct {
		path  string
		query url.Values
	}{
		{"/v1/ns/spc_A/index", url.Values{"prefix": {"a b/"}, "cursor": {"a b/a"}, "limit": {"10"}}},
		{"/v1/ns/spc_A/changes", url.Values{"since": {"5"}, "limit": {"100"}, "compact": {"1"}}},
		{"/v1/ns/spc_A/history", url.Values{"path": {"a"}, "limit": {"100"}, "beforeSeq": {"8"}}},
		{"/v1/ns/spc_A/deleted", url.Values{"prefix": {"docs/"}, "cursor": {"c1"}, "limit": {"50"}, "chunks": {"1"}}},
		{"/v1/ns/spc_A/restore", url.Values{}},
		{"/v1/ns/spc_A/restore", url.Values{}},
		{"/v1/devices", url.Values{}},
		{"/v1/guards", url.Values{"state": {"pending"}}},
		{"/v1/ns/spc_A/locks", url.Values{}},
		{"/v1/ns/spc_A/entry", url.Values{"path": {"a"}, "chunks": {"1"}, "atSeq": {"6"}}},
	}
	if len(calls) != len(want) {
		t.Fatalf("%d calls, want %d", len(calls), len(want))
	}
	for i, w := range want {
		if calls[i].path != w.path || calls[i].query.Encode() != w.query.Encode() {
			t.Errorf("call %d: %s?%s, want %s?%s", i, calls[i].path, calls[i].query.Encode(), w.path, w.query.Encode())
		}
	}
	// The restore retry resends the same body, idempotency key included.
	if calls[4].method != http.MethodPost || !bytes.Equal(calls[4].body, calls[5].body) ||
		!bytes.Contains(calls[4].body, []byte(rreq.IdempotencyKey)) {
		t.Fatalf("restore bodies %s / %s", calls[4].body, calls[5].body)
	}
}

func TestStorageMissingBlobsSplitsByPlanCap(t *testing.T) {
	var hashes []string
	for i := 0; i < 2000; i++ {
		hashes = append(hashes, contract.SHA256Hex([]byte(strconv.Itoa(i))))
	}
	missing := map[string]bool{}
	for i, h := range hashes {
		if i%3 == 0 {
			missing[h] = true
		}
	}
	free := contract.CapsFor(contract.PlanFree)
	s, stub := newStubStorage(t, StorageOptions{Caps: func() contract.Caps { return free }}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		var req contract.BlobsMissingRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeErrBody(w, 400, contract.CodeInvalidRequest, false, 0, nil)
			return
		}
		out := contract.BlobsMissingResponse{Missing: []string{}}
		for i := len(req.SHA256s) - 1; i >= 0; i-- { // any order on the wire
			if missing[req.SHA256s[i]] {
				out.Missing = append(out.Missing, req.SHA256s[i])
			}
		}
		writeJSON(w, 200, out)
	})
	input := append(append([]string(nil), hashes...), hashes[:10]...) // duplicates are asked once
	got, err := s.MissingBlobs(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	var sizes []int
	for _, c := range stub.Calls() {
		var req contract.BlobsMissingRequest
		_ = json.Unmarshal(c.body, &req)
		sizes = append(sizes, len(req.SHA256s))
	}
	if fmt.Sprint(sizes) != "[900 900 200]" {
		t.Fatalf("request sizes %v, want [900 900 200] (Free blobMissingQueryMax)", sizes)
	}
	var want []string
	for i, h := range hashes {
		if i%3 == 0 {
			want = append(want, h)
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatal("missing hashes not in request order")
	}
	if _, err := s.MissingBlobs(context.Background(), []string{"ABC"}); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Fatalf("invalid hash: %v", err)
	}
	if len(stub.Calls()) != 3 {
		t.Fatal("an invalid hash reached the router")
	}
}

// parseBlobBatch decodes the blob-batch framing (files-api.md §5).
func parseBlobBatch(body []byte) ([]contract.BlobBatchItem, [][]byte, error) {
	if len(body) < 4 {
		return nil, nil, errors.New("short")
	}
	n := binary.BigEndian.Uint32(body)
	if int(n) > len(body)-4 {
		return nil, nil, errors.New("manifest length")
	}
	var m contract.BlobBatchManifest
	if err := json.Unmarshal(body[4:4+n], &m); err != nil {
		return nil, nil, err
	}
	rest := body[4+n:]
	var datas [][]byte
	for _, it := range m.Items {
		if int64(len(rest)) < it.Size {
			return nil, nil, errors.New("truncated")
		}
		datas = append(datas, rest[:it.Size])
		rest = rest[it.Size:]
	}
	if len(rest) != 0 {
		return nil, nil, errors.New("trailing bytes")
	}
	return m.Items, datas, nil
}

func writeBlobBatch(w http.ResponseWriter, blobs [][]byte) {
	m := contract.BlobBatchManifest{Items: []contract.BlobBatchItem{}}
	for _, b := range blobs {
		m.Items = append(m.Items, contract.BlobBatchItem{SHA256: contract.SHA256Hex(b), Size: int64(len(b))})
	}
	mb, _ := json.Marshal(m)
	var head [4]byte
	binary.BigEndian.PutUint32(head[:], uint32(len(mb)))
	w.Header().Set("Content-Type", contract.BlobBatchContentType)
	w.WriteHeader(200)
	_, _ = w.Write(head[:])
	_, _ = w.Write(mb)
	for _, b := range blobs {
		_, _ = w.Write(b)
	}
}

func TestStoragePutBlobsBatchesAndSingles(t *testing.T) {
	var blobs []contract.BlobSource
	for i := 0; i < 300; i++ {
		blobs = append(blobs, blobOf([]byte(fmt.Sprintf("tiny blob %04d", i))))
	}
	for i := 0; i < 9; i++ {
		blobs = append(blobs, blobOf(bytes.Repeat([]byte{byte('a' + i)}, contract.BlobBatchItemMaxBytes)))
	}
	blobs = append(blobs, blobOf(bytes.Repeat([]byte("L"), 2<<20)), blobs[0])
	var mu gosync.Mutex
	stored := map[string]int{}
	var batches, puts atomic.Int32
	var failedOnce atomic.Bool
	s, _ := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		if r.ContentLength != int64(len(body)) {
			writeErrBody(w, 400, contract.CodeInvalidRequest, false, 0, nil)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/blobs/batch":
			if r.Header.Get("Content-Type") != contract.BlobBatchContentType || len(body) > contract.BlobBatchMaxBytes {
				writeErrBody(w, 400, contract.CodeInvalidRequest, false, 0, nil)
				return
			}
			if !failedOnce.Swap(true) {
				writeErrBody(w, 503, contract.CodeUnavailable, true, 0, nil)
				return
			}
			items, datas, err := parseBlobBatch(body)
			if err != nil || len(items) > contract.BlobBatchMaxCount {
				writeErrBody(w, 400, contract.CodeInvalidRequest, false, 0, nil)
				return
			}
			batches.Add(1)
			res := contract.BlobBatchResponse{}
			mu.Lock()
			for i, it := range items {
				if contract.SHA256Hex(datas[i]) != it.SHA256 {
					res.Results = append(res.Results, contract.BlobBatchResult{SHA256: it.SHA256, Status: "digest_mismatch"})
					continue
				}
				stored[it.SHA256]++
				res.Results = append(res.Results, contract.BlobBatchResult{SHA256: it.SHA256, Status: "stored"})
			}
			mu.Unlock()
			writeJSON(w, 200, res)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/blobs/"):
			sha := strings.TrimPrefix(r.URL.Path, "/v1/blobs/")
			if contract.SHA256Hex(body) != sha {
				writeErrBody(w, 422, contract.CodeDigestMismatch, false, 0, nil)
				return
			}
			puts.Add(1)
			mu.Lock()
			stored[sha]++
			mu.Unlock()
			writeJSON(w, 201, contract.BlobPutResponse{SHA256: sha, Size: int64(len(body))})
		default:
			writeErrBody(w, 404, contract.CodeNotFound, false, 0, nil)
		}
	})
	if err := s.PutBlobs(context.Background(), blobs); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 310 {
		t.Fatalf("%d distinct blobs stored, want 310", len(stored))
	}
	for sha, n := range stored {
		if n != 1 {
			t.Fatalf("blob %s stored %d times", sha, n)
		}
	}
	if puts.Load() != 1 || batches.Load() < 2 || batches.Load() > 3 {
		t.Fatalf("%d batches and %d single PUTs; want 2-3 batches and 1 PUT", batches.Load(), puts.Load())
	}
}

func TestStoragePutBlobsDigestMismatch(t *testing.T) {
	good, bad := []byte("good bytes"), []byte("bad bytes")
	t.Run("router reports a mismatch", func(t *testing.T) {
		s, _ := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
			items, _, _ := parseBlobBatch(body)
			res := contract.BlobBatchResponse{}
			for _, it := range items {
				st := "stored"
				if it.SHA256 == contract.SHA256Hex(bad) {
					st = "digest_mismatch"
				}
				res.Results = append(res.Results, contract.BlobBatchResult{SHA256: it.SHA256, Status: st})
			}
			writeJSON(w, 200, res)
		})
		err := s.PutBlobs(context.Background(), []contract.BlobSource{blobOf(good), blobOf(bad)})
		var ce *contract.Error
		if !errors.As(err, &ce) || ce.Code != contract.CodeDigestMismatch || ce.Details["sha256"] != contract.SHA256Hex(bad) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("source changed while uploading", func(t *testing.T) {
		s, stub := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
			writeJSON(w, 201, contract.BlobPutResponse{})
		})
		src := blobOf(bytes.Repeat([]byte("x"), 2<<20))
		src.Open = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("y"), 2<<20))), nil
		}
		err := s.PutBlobs(context.Background(), []contract.BlobSource{src})
		var ce *contract.Error
		if !errors.As(err, &ce) || ce.Code != contract.CodeDigestMismatch || ce.Details["sha256"] != src.SHA256 {
			t.Fatalf("err = %v", err)
		}
		if len(stub.Waits()) != 0 {
			t.Fatal("a local digest mismatch was retried")
		}
	})
	// A settings file that got a key since it was checked must not leave the computer: not one byte of it is sent.
	t.Run("a small source changed before the upload", func(t *testing.T) {
		for name, saved := range map[string]string{"shorter": "fake", "same size": "fake token", "longer": "fake token and more"} {
			src := blobOf([]byte("good bytes"))
			src.Open = blobOf([]byte(saved)).Open
			for _, blobs := range [][]contract.BlobSource{{src}, {blobOf([]byte("another")), src}} { // alone, and in a batch
				var stub *stubRouter
				t.Cleanup(func() { // after the server's own cleanup: a request that was cut off is recorded by then
					for _, call := range stub.Calls() {
						if bytes.Contains(call.body, []byte("fake")) {
							t.Errorf("%s: the router got %q", name, call.body)
						}
					}
				})
				var s *HTTPStorage
				s, stub = newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, _ *http.Request, _ []byte, _ int) { w.WriteHeader(500) })
				if err := s.PutBlobs(context.Background(), blobs); !contract.IsCode(err, contract.CodeDigestMismatch) {
					t.Errorf("%s: err = %v", name, err)
				}
			}
		}
	})
	// The caller leaves the file out by the hash and sends the rest again (uploadBlobs).
	t.Run("source cannot be opened", func(t *testing.T) {
		for name, others := range map[string][]contract.BlobSource{"alone": nil, "in a batch": {blobOf(good)}} {
			s, stub := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
				writeJSON(w, 201, contract.BlobPutResponse{})
			})
			src := blobOf(bad)
			src.Open = func() (io.ReadCloser, error) { return nil, errors.New("another program has the file") }
			err := s.PutBlobs(context.Background(), append(others, src))
			var ce *contract.Error
			if !errors.As(err, &ce) || ce.Code != contract.CodeDigestMismatch || ce.Details["sha256"] != src.SHA256 || len(stub.Waits()) != 0 {
				t.Fatalf("%s: err = %v after %d waits", name, err, len(stub.Waits()))
			}
		}
	})
	t.Run("invalid sources", func(t *testing.T) {
		s, stub := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {})
		for _, b := range []contract.BlobSource{{SHA256: "abc", Size: 1, Open: blobOf(good).Open}, {SHA256: contract.SHA256Hex(good), Size: 0, Open: blobOf(good).Open},
			{SHA256: contract.SHA256Hex(good), Size: contract.ChunkMaxBytes + 1, Open: blobOf(good).Open}} {
			if err := s.PutBlobs(context.Background(), []contract.BlobSource{b}); !contract.IsCode(err, contract.CodeInvalidRequest) {
				t.Errorf("source %+v: %v", b.Size, err)
			}
		}
		if len(stub.Calls()) != 0 {
			t.Fatal("invalid sources were sent")
		}
	})
}

func TestStorageGetBlobVerifiesAndRanges(t *testing.T) {
	data := []byte("0123456789abcdefghij")
	sha := contract.SHA256Hex(data)
	corrupt := contract.SHA256Hex([]byte("other"))
	ignoreRange := false
	s, _ := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		name := strings.TrimPrefix(r.URL.Path, "/v1/blobs/")
		if name == corrupt {
			_, _ = w.Write(data)
			return
		}
		if rg := r.Header.Get("Range"); rg != "" && !ignoreRange {
			var a, b int
			if _, err := fmt.Sscanf(rg, "bytes=%d-%d", &a, &b); err != nil {
				b = len(data) - 1
				fmt.Sscanf(rg, "bytes=%d-", &a)
			}
			w.WriteHeader(206)
			_, _ = w.Write(data[a : b+1])
			return
		}
		_, _ = w.Write(data)
	})
	ctx := context.Background()
	read := func(sha string, r *contract.ByteRange) (string, error) {
		rc, err := s.GetBlob(ctx, sha, r)
		if err != nil {
			return "", err
		}
		defer rc.Close()
		b, err := io.ReadAll(rc)
		return string(b), err
	}
	if got, err := read(sha, nil); err != nil || got != string(data) {
		t.Fatalf("whole blob = %q, %v", got, err)
	}
	if _, err := read(corrupt, nil); !contract.IsCode(err, contract.CodeDigestMismatch) {
		t.Fatalf("corrupt blob: %v", err)
	}
	for _, ignore := range []bool{false, true} {
		ignoreRange = ignore
		if got, err := read(sha, &contract.ByteRange{Offset: 4, Length: 6}); err != nil || got != "456789" {
			t.Fatalf("range (router ignores Range: %v) = %q, %v", ignore, got, err)
		}
		if got, err := read(sha, &contract.ByteRange{Offset: 16}); err != nil || got != "ghij" {
			t.Fatalf("open range (router ignores Range: %v) = %q, %v", ignore, got, err)
		}
	}
	if _, err := s.GetBlob(ctx, "nothex", nil); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Fatalf("invalid hash: %v", err)
	}
}

func TestStorageBatchGet(t *testing.T) {
	blobs := map[string][]byte{}
	var order []string
	for _, s := range []string{"A", "B", "C", "D", "E", "F"} {
		b := []byte("blob " + s)
		h := contract.SHA256Hex(b)
		order = append(order, h)
		if s != "B" && s != "F" {
			blobs[h] = b
		}
	}
	s, stub := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		var req contract.BlobBatchGetRequest
		_ = json.Unmarshal(body, &req)
		var out [][]byte
		for _, h := range req.SHA256s {
			if b, ok := blobs[h]; ok && len(out) < 2 { // the router stops early, as at blobBatchMaxBytes
				out = append(out, b)
			}
		}
		writeBlobBatch(w, out)
	})
	var got []string
	absent, err := s.BatchGet(context.Background(), order, func(sha string, data []byte) error {
		if contract.SHA256Hex(data) != sha {
			t.Errorf("unverified blob %s", sha)
		}
		got = append(got, sha)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got) != fmt.Sprint([]string{order[0], order[2], order[3], order[4]}) {
		t.Fatalf("delivered %v", got)
	}
	if fmt.Sprint(absent) != fmt.Sprint([]string{order[1], order[5]}) {
		t.Fatalf("absent %v, want B and F", absent)
	}
	if n := len(stub.Calls()); n != 3 {
		t.Fatalf("%d calls, want 3 (A C, D E, then F alone)", n)
	}

	// A blob whose bytes do not match its hash fails the batch.
	bad, _ := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		m := contract.BlobBatchManifest{Items: []contract.BlobBatchItem{{SHA256: order[0], Size: 6}}}
		mb, _ := json.Marshal(m)
		var head [4]byte
		binary.BigEndian.PutUint32(head[:], uint32(len(mb)))
		_, _ = w.Write(append(append(head[:], mb...), "forged"...))
	})
	if _, err := bad.BatchGet(context.Background(), order[:1], func(string, []byte) error { return nil }); !contract.IsCode(err, contract.CodeDigestMismatch) {
		t.Fatalf("forged blob: %v", err)
	}
}

func TestStorageReleaseLockUnknownOutcome(t *testing.T) {
	s, _ := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		if r.URL.Query().Get("force") != "0" {
			writeErrBody(w, 400, contract.CodeInvalidRequest, false, 0, nil)
			return
		}
		if n == 1 {
			// Released, but the answer is lost.
			writeErrBody(w, 503, contract.CodeUnavailable, true, 0, nil)
			return
		}
		writeErrBody(w, 404, contract.CodeNotFound, false, 0, nil)
	})
	if err := s.ReleaseLock(context.Background(), "spc_A", "lck_1", false); err != nil {
		t.Fatalf("not_found after an unknown outcome must count as released: %v", err)
	}
	s2, _ := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		writeErrBody(w, 404, contract.CodeNotFound, false, 0, nil)
	})
	if err := s2.ReleaseLock(context.Background(), "spc_A", "lck_1", false); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("plain not_found: %v", err)
	}
}

func TestStorageLocksRoundTrip(t *testing.T) {
	s, stub := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/refresh"):
			writeJSON(w, 200, contract.Lock{LockID: "lck_1", Depth: contract.DepthZero, ExpiresAt: 2})
		case r.Method == http.MethodPost:
			writeJSON(w, 201, contract.Lock{LockID: "lck_1", Depth: contract.DepthZero, ExpiresAt: 1})
		case r.Method == http.MethodDelete:
			w.WriteHeader(204)
		}
	})
	ctx := context.Background()
	timeout := int64(60)
	l, err := s.AcquireLock(ctx, "spc_A", contract.CreateLockRequest{Path: "a.docx", Reason: contract.LockReasonOpenInApp, TimeoutS: &timeout})
	if err != nil || l.LockID != "lck_1" {
		t.Fatalf("AcquireLock = %+v, %v", l, err)
	}
	if l, err = s.RefreshLock(ctx, "spc_A", "lck_1", contract.RefreshLockRequest{TimeoutS: &timeout}); err != nil || l.ExpiresAt != 2 {
		t.Fatalf("RefreshLock = %+v, %v", l, err)
	}
	if err := s.ReleaseLock(ctx, "spc_A", "lck_1", false); err != nil {
		t.Fatal(err)
	}
	calls := stub.Calls()
	if calls[0].path != "/v1/ns/spc_A/locks" || calls[1].path != "/v1/ns/spc_A/locks/lck_1/refresh" || calls[2].path != "/v1/ns/spc_A/locks/lck_1" {
		t.Fatalf("paths %s %s %s", calls[0].path, calls[1].path, calls[2].path)
	}
}
