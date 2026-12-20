package sync

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Batch reads (files-api.md §5, D-137): a file of one chunk of at most blobBatchItemMaxBytes is
// fetched through POST /v1/blobs/batch-get, in groups that fit one response. The space sync and the
// agent state sync share these pieces.

// BlobBatchGetter is the batch read a contract.Storage may offer (HTTPStorage does). BatchGet calls
// fn with each verified blob of hashes in request order and returns the hashes the router does not
// have. A syncer whose Storage lacks it fetches one blob per request.
type BlobBatchGetter interface {
	BatchGet(ctx context.Context, hashes []string, fn func(sha string, data []byte) error) (absent []string, err error)
}

// SmallFile reports whether e is fetched through batch-get: a file of exactly one chunk of at most
// blobBatchItemMaxBytes. An empty file and a symlink need no blob.
func SmallFile(e *contract.Entry) bool {
	return e != nil && e.Kind == contract.EntryFile && len(e.Chunks) == 1 && e.Chunks[0].Size <= contract.BlobBatchItemMaxBytes
}

// PlanBlobGroups groups items, each the one chunk of a small file, into batch-get requests in
// order. A group is a list of item indexes: its distinct hashes are at most blobBatchMaxCount and
// their framed size stays within blobBatchMaxBytes (the upload planner's formula, which is the
// router's stop rule or one byte stricter), so the router answers a group in one response.
func PlanBlobGroups(chunks []contract.Chunk) [][]int {
	var out [][]int
	var cur []int
	seen := map[string]bool{}
	total := manifestFrameBytes
	for i, c := range chunks {
		if seen[c.SHA256] {
			cur = append(cur, i)
			continue
		}
		add := c.Size + manifestItemBytes(c.Size)
		if len(cur) > 0 && (len(seen) == contract.BlobBatchMaxCount || total+add > contract.BlobBatchMaxBytes) {
			out = append(out, cur)
			cur, seen, total = nil, map[string]bool{}, manifestFrameBytes
		}
		cur = append(cur, i)
		seen[c.SHA256] = true
		total += add
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// GroupHashes are the distinct hashes of a planned group, in order.
func GroupHashes(chunks []contract.Chunk, group []int) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(group))
	for _, i := range group {
		if h := chunks[i].SHA256; !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}
