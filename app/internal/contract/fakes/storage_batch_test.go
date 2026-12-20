package fakes

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The fake answers batch-get as the router does: it stops before the item that would take the
// response over blobBatchMaxBytes, leaves absent blobs out, and takes at most blobBatchMaxCount
// hashes a request; BatchGet asks again for the rest (files-api.md §5).
func TestBatchStorageStopRule(t *testing.T) {
	ctx := context.Background()
	b := NewBatchStorage(NewStorage("dev_a", "A", nil))
	var hashes []string
	for i := range 10 {
		hashes = append(hashes, b.AddBlob(bytes.Repeat([]byte{byte('a' + i)}, contract.BlobBatchItemMaxBytes)))
	}
	gone := contract.SHA256Hex([]byte("never stored"))
	ask := slices.Insert(slices.Clone(hashes), 3, gone)
	var order []string
	absent, err := b.BatchGet(ctx, ask, func(sha string, data []byte) error {
		if contract.SHA256Hex(data) != sha {
			t.Errorf("blob %s does not match its hash", sha)
		}
		order = append(order, sha)
		return nil
	})
	if err != nil || !slices.Equal(order, hashes) || !slices.Equal(absent, []string{gone}) {
		t.Fatalf("BatchGet: %d blobs in order %v, absent %v, err %v", len(order), slices.Equal(order, hashes), absent, err)
	}
	// 7 blobs of 1 MiB and their manifest fit 8 MiB, the eighth does not
	reqs := b.BatchRequests()
	if len(reqs) != 2 || len(reqs[0]) != 11 || !slices.Equal(reqs[1], hashes[7:]) {
		t.Fatalf("requests = %d (%d and %d hashes)", len(reqs), len(reqs[0]), len(reqs[len(reqs)-1]))
	}

	small := NewBatchStorage(NewStorage("dev_a", "A", nil))
	var many []string
	for i := range contract.BlobBatchMaxCount + 5 {
		many = append(many, small.AddBlob([]byte{byte(i), byte(i >> 8), 1}))
	}
	n := 0
	if absent, err := small.BatchGet(ctx, many, func(string, []byte) error { n++; return nil }); err != nil || len(absent) != 0 || n != len(many) {
		t.Fatalf("BatchGet of %d: %d blobs, absent %v, err %v", len(many), n, absent, err)
	}
	if reqs := small.BatchRequests(); len(reqs) != 2 || len(reqs[0]) != contract.BlobBatchMaxCount || len(reqs[1]) != 5 {
		t.Fatalf("requests over the count limit = %d", len(reqs))
	}

	small.FailNext("BatchGet", contract.NewError(contract.CodeUnavailable, "down"))
	if _, err := small.BatchGet(ctx, many[:2], func(string, []byte) error { return nil }); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("FailNext: %v", err)
	}
	if absent, err := small.BatchGet(ctx, []string{gone}, func(string, []byte) error { return nil }); err != nil || !slices.Equal(absent, []string{gone}) {
		t.Fatalf("only absent: %v, %v", absent, err)
	}
}
