package sync

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Index reads one page of GET /v1/ns/{ns}/index (files-api.md §7.1).
func (s *HTTPStorage) Index(ctx context.Context, ns string, opts contract.IndexOptions) (contract.IndexPage, error) {
	q := url.Values{}
	if opts.Prefix != "" {
		q.Set("prefix", opts.Prefix)
	}
	if opts.Cursor != "" {
		q.Set("cursor", opts.Cursor)
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	setWithin(q, opts.Within)
	var page contract.IndexPage
	err := s.getJSON(ctx, nsPath(ns, "/index"), q, &page)
	return page, err
}

// setWithin asks only for what belongs to a server's projects (server-projects.md §2); nil asks for everything.
func setWithin(q url.Values, list []string) {
	if list != nil {
		q.Set("within", contract.WithinText(list))
	}
}

// Changes reads one page of the change feed (state.md §6); feed_expired comes back as *Error.
func (s *HTTPStorage) Changes(ctx context.Context, ns string, since int64, opts contract.ChangesOptions) (contract.ChangesPage, error) {
	q := url.Values{"since": {strconv.FormatInt(since, 10)}}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Compact {
		q.Set("compact", "1")
	}
	setWithin(q, opts.Within)
	var page contract.ChangesPage
	err := s.getJSON(ctx, nsPath(ns, "/changes"), q, &page)
	return page, err
}

// Commit sends a commit; retries resend the same body, so the same idempotencyKey (files-api.md §1).
func (s *HTTPStorage) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	var res contract.CommitResult
	if err := checkIdempotencyKey(req.IdempotencyKey); err != nil {
		return res, err
	}
	hreq, err := jsonRequest(http.MethodPost, nsPath(ns, "/commit"), req)
	if err != nil {
		return res, err
	}
	if hreq.length > contract.CommitBodyMaxBytes {
		return res, contract.NewError(contract.CodeTooLarge, "commit body too large").WithDetails(map[string]any{
			"limitName": "commitBodyMaxBytes", "limit": contract.CommitBodyMaxBytes, "actual": hreq.length})
	}
	resp, _, err := s.do(ctx, hreq)
	if err != nil {
		return res, err
	}
	err = decodeBody(resp, &res)
	return res, err
}

func checkIdempotencyKey(k string) error {
	if len(k) < 16 || len(k) > 128 {
		return contract.NewError(contract.CodeInvalidRequest, "idempotencyKey must be 16–128 characters").
			WithDetails(map[string]any{"field": "idempotencyKey", "reason": "length"})
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return contract.NewError(contract.CodeInvalidRequest, "idempotencyKey has an invalid character").
				WithDetails(map[string]any{"field": "idempotencyKey", "reason": "charset"})
		}
	}
	return nil
}

// Locks lists the locks under prefix (files-api.md §8.6).
func (s *HTTPStorage) Locks(ctx context.Context, ns, prefix string) ([]contract.Lock, error) {
	q := url.Values{}
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	var out contract.LocksResponse
	if err := s.getJSON(ctx, nsPath(ns, "/locks"), q, &out); err != nil {
		return nil, err
	}
	if out.Locks == nil {
		out.Locks = []contract.Lock{}
	}
	return out.Locks, nil
}

// AcquireLock takes an advisory lock (201 Lock with its token).
func (s *HTTPStorage) AcquireLock(ctx context.Context, ns string, req contract.CreateLockRequest) (contract.Lock, error) {
	var l contract.Lock
	err := s.sendJSON(ctx, http.MethodPost, nsPath(ns, "/locks"), req, &l, http.StatusCreated, http.StatusOK)
	return l, err
}

// RefreshLock extends one of this device's locks.
func (s *HTTPStorage) RefreshLock(ctx context.Context, ns, lockID string, req contract.RefreshLockRequest) (contract.Lock, error) {
	var l contract.Lock
	err := s.sendJSON(ctx, http.MethodPost, nsPath(ns, "/locks/"+url.PathEscape(lockID)+"/refresh"), req, &l)
	return l, err
}

// ReleaseLock deletes a lock. When an earlier attempt may have succeeded, not_found counts as done.
func (s *HTTPStorage) ReleaseLock(ctx context.Context, ns, lockID string, force bool) error {
	f := "0"
	if force {
		f = "1"
	}
	req := request{method: http.MethodDelete, path: nsPath(ns, "/locks/"+url.PathEscape(lockID)),
		query: url.Values{"force": {f}}, okStatus: []int{http.StatusNoContent, http.StatusOK}}
	resp, unknown, err := s.do(ctx, req)
	if err != nil {
		if unknown && contract.IsCode(err, contract.CodeNotFound) {
			return nil
		}
		return err
	}
	return decodeBody(resp, nil)
}

// History reads one page of a path's versions, newest first (files-api.md §8.3).
func (s *HTTPStorage) History(ctx context.Context, ns string, opts contract.HistoryOptions) (contract.HistoryPage, error) {
	q := url.Values{"path": {opts.Path}}
	if opts.BeforeSeq > 0 {
		q.Set("beforeSeq", strconv.FormatInt(opts.BeforeSeq, 10))
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(min(opts.Limit, contract.HistoryPageMax)))
	}
	var page contract.HistoryPage
	err := s.getJSON(ctx, nsPath(ns, "/history"), q, &page)
	return page, err
}

// EntryAt reads the entry at path as it was right after commit atSeq, with its chunks (files-api.md §7.3).
func (s *HTTPStorage) EntryAt(ctx context.Context, ns, path string, atSeq int64) (contract.Entry, error) {
	var e contract.Entry
	q := url.Values{"path": {path}, "chunks": {"1"}, "atSeq": {strconv.FormatInt(atSeq, 10)}}
	err := s.getJSON(ctx, nsPath(ns, "/entry"), q, &e)
	return e, err
}

// Restore creates a commit that puts back a path as it was after seq (files-api.md §8.4).
func (s *HTTPStorage) Restore(ctx context.Context, ns string, req contract.RestoreRequest) (contract.CommitResult, error) {
	var res contract.CommitResult
	if err := checkIdempotencyKey(req.IdempotencyKey); err != nil {
		return res, err
	}
	err := s.sendJSON(ctx, http.MethodPost, nsPath(ns, "/restore"), req, &res)
	return res, err
}

// Deleted lists recently deleted paths (files-api.md §8.5).
func (s *HTTPStorage) Deleted(ctx context.Context, ns string, opts contract.DeletedOptions) (contract.DeletedPage, error) {
	q := url.Values{}
	if opts.Prefix != "" {
		q.Set("prefix", opts.Prefix)
	}
	if opts.Cursor != "" {
		q.Set("cursor", opts.Cursor)
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Chunks {
		q.Set("chunks", "1")
	}
	var page contract.DeletedPage
	err := s.getJSON(ctx, nsPath(ns, "/deleted"), q, &page)
	return page, err
}

// Devices lists the deployment's devices (GET /v1/devices, device auth). The syncer uses it to tell
// laptop writers from machine writers (state.md §10.4).
func (s *HTTPStorage) Devices(ctx context.Context) ([]contract.Device, error) {
	var out contract.DevicesResponse
	if err := s.getJSON(ctx, "/v1/devices", nil, &out); err != nil {
		return nil, err
	}
	return out.Devices, nil
}

// Guards lists guard confirmations (GET /v1/guards?state=pending|all, files-api.md §8.8).
func (s *HTTPStorage) Guards(ctx context.Context, all bool) ([]contract.GuardConfirmation, error) {
	state := "pending"
	if all {
		state = "all"
	}
	var out contract.GuardsResponse
	if err := s.getJSON(ctx, "/v1/guards", url.Values{"state": {state}}, &out); err != nil {
		return nil, err
	}
	return out.Guards, nil
}

// RejectGuard rejects a held commit of this device (`lunafold sync reject`, files-api.md §8.8).
func (s *HTTPStorage) RejectGuard(ctx context.Context, confirmationID string) (contract.GuardConfirmation, error) {
	var out contract.GuardRejectResponse
	err := s.sendJSON(ctx, http.MethodPost, "/v1/guards/"+url.PathEscape(confirmationID)+"/reject", contract.EmptyObject{}, &out)
	return out.Guard, err
}

// Compare asks another machine which stamps it knows (state.md §18.10), once: another one may be on. The caller checks the answer.
func (s *HTTPStorage) Compare(ctx context.Context, deviceID string, q contract.CompareRequest) (contract.Signed, error) {
	var res struct {
		Answer contract.Signed `json:"answer"`
	}
	hreq, err := jsonRequest(http.MethodPost, "/v1/devices/"+url.PathEscape(deviceID)+"/compare", q)
	if err != nil {
		return res.Answer, err
	}
	once, end := context.WithCancel(context.Background())
	end()
	resp, _, err := s.do(withRetryWaits(ctx, once), hreq)
	if err != nil {
		return res.Answer, err
	}
	err = decodeBody(resp, &res)
	return res.Answer, err
}
