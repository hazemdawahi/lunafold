package fakes

import (
	"bytes"
	"context"
	"strconv"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// BatchStorage is a Storage that also reads blobs through POST /v1/blobs/batch-get the way the
// router answers it (files-api.md §5): at most blobBatchMaxCount hashes a request, the stored blobs
// in request order with absent ones left out, and a stop before the item that would take the
// response over blobBatchMaxBytes. BatchGet is the device client's call: it asks again for what a
// response left out and reports the absent hashes. Storage itself has no BatchGet, so a syncer
// given a plain Storage keeps one GetBlob per file. FailNext("BatchGet", err) fails one request.
type BatchStorage struct {
	*Storage
	reqMu sync.Mutex
	reqs  [][]string
}

// NewBatchStorage wraps s (usually a device's As view).
func NewBatchStorage(s *Storage) *BatchStorage { return &BatchStorage{Storage: s} }

// BatchRequests returns the hashes of every batch-get request made so far.
func (b *BatchStorage) BatchRequests() [][]string {
	b.reqMu.Lock()
	defer b.reqMu.Unlock()
	out := make([][]string, len(b.reqs))
	for i, r := range b.reqs {
		out[i] = append([]string(nil), r...)
	}
	return out
}

// BatchGet calls fn with each stored blob of hashes in request order and returns the hashes that
// are not stored.
func (b *BatchStorage) BatchGet(ctx context.Context, hashes []string, fn func(sha string, data []byte) error) (absent []string, err error) {
	pending := append([]string(nil), hashes...)
	for len(pending) > 0 {
		part := pending[:min(len(pending), contract.BlobBatchMaxCount)]
		got, err := b.batchGetOnce(ctx, part, fn)
		if err != nil {
			return nil, err
		}
		last := -1
		for i, h := range part {
			if got[h] {
				last = i
			}
		}
		// an empty answer means none is stored; hashes before the last delivered one are absent
		for i := 0; i < len(part) && (last < 0 || i < last); i++ {
			if !got[part[i]] {
				absent = append(absent, part[i])
			}
		}
		next := []string{}
		if last >= 0 {
			next = append(next, part[last+1:]...)
		}
		pending = append(next, pending[len(part):]...)
	}
	return absent, nil
}

// batchGetOnce is one request: the router's framing sizes and stop rule.
func (b *BatchStorage) batchGetOnce(ctx context.Context, part []string, fn func(string, []byte) error) (map[string]bool, error) {
	if err := b.fail("BatchGet"); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.reqMu.Lock()
	b.reqs = append(b.reqs, append([]string(nil), part...))
	b.reqMu.Unlock()
	used := 4 + len(`{"items":[]}`)
	got := map[string]bool{}
	for _, h := range part {
		data, ok := b.Blob(h)
		if !ok {
			continue
		}
		item := len(`{"sha256":"","size":}`) + len(h) + len(strconv.Itoa(len(data)))
		if len(got) > 0 {
			item++
		}
		if used+item+len(data) > contract.BlobBatchMaxBytes {
			break
		}
		used += item + len(data)
		got[h] = true
		if err := fn(h, bytes.Clone(data)); err != nil {
			return nil, err
		}
	}
	return got, nil
}
