package agentstate

import (
	"context"
	"io"
	"maps"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Batch reads (state.md §13.6, files-api.md §5, D-137): a file of one chunk of at most
// blobBatchItemMaxBytes comes through batch-get, in groups that fit one response, uploadConcurrency
// requests at a time. A storage without the batch read gets one request per blob.

// blobMissing is the error of a file whose blob the router does not have; the next pass tries again.
func blobMissing(sha string) error {
	return contract.Errorf(contract.CodeInternal, "blob_missing: the router does not have blob %s", sha)
}

// readChunk reads one chunk of the file at logical path lp with a request of its own.
func readChunk(ctx context.Context, st contract.Storage, c contract.Chunk, lp string) ([]byte, error) {
	r, err := st.GetBlob(ctx, c.SHA256, nil)
	if err != nil {
		return nil, err
	}
	// one byte over the chunk's size is enough to see a mismatch
	data, err := io.ReadAll(io.LimitReader(r, c.Size+1))
	if cerr := r.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "download %s: %v", lp, err)
	}
	return data, nil
}

// fetchBlobs reads the blobs of chunks, each the one chunk of a small file and together one planned
// group: one batch-get, or one request per blob when the storage has no batch read. It returns the
// blobs by hash and, by hash, why one was not read. A failed batch request fails the whole group, an
// absent blob only its own files; there is no fallback to single requests. It touches no syncer
// state, so it runs with the lock released.
func fetchBlobs(ctx context.Context, st contract.Storage, chunks []contract.Chunk) (got map[string][]byte, failed map[string]error) {
	got, failed = map[string][]byte{}, map[string]error{}
	if len(chunks) == 0 {
		return got, failed
	}
	bg, ok := st.(lfsync.BlobBatchGetter)
	if !ok {
		for _, c := range chunks {
			if got[c.SHA256] != nil || failed[c.SHA256] != nil {
				continue
			}
			if data, err := readChunk(ctx, st, c, c.SHA256); err != nil {
				failed[c.SHA256] = err
			} else {
				got[c.SHA256] = data
			}
		}
		return got, failed
	}
	all := make([]int, len(chunks))
	for i := range all {
		all[i] = i
	}
	hashes := lfsync.GroupHashes(chunks, all)
	absent, err := bg.BatchGet(ctx, hashes, func(sha string, data []byte) error {
		got[sha] = data
		return nil
	})
	if err != nil {
		for _, h := range hashes {
			failed[h] = err
		}
		return map[string][]byte{}, failed
	}
	for _, h := range absent {
		failed[h] = blobMissing(h)
	}
	return got, failed
}

// withBlobs calls fn(i) for every entry of list in order. Ahead of each stretch of entries it reads
// the blobs of the small files in it that want(i) reports as needed, in groups, uploadConcurrency
// requests at a time; download then takes them from s.pre. An error of fn ends the loop. The lock
// stays held: the shared class and a session's files need a stable view (state.md §13.6).
func (s *Sync) withBlobs(ctx context.Context, list []contract.Entry, want func(i int) bool, fn func(i int) error) error {
	var small []int
	var chunks []contract.Chunk
	for i := range list {
		if lfsync.SmallFile(&list[i]) && want(i) {
			small = append(small, i)
			chunks = append(chunks, list[i].Chunks[0])
		}
	}
	defer func() { s.pre, s.preErr = nil, nil }()
	groups := lfsync.PlanBlobGroups(chunks)
	next := 0
	for g := 0; g < len(groups); g += s.conc {
		window := groups[g:min(g+s.conc, len(groups))]
		s.pre, s.preErr = readGroups(ctx, s.deps.Storage, chunks, window)
		tail := window[len(window)-1]
		for last := small[tail[len(tail)-1]]; next <= last; next++ {
			if err := fn(next); err != nil {
				return err
			}
		}
	}
	s.pre, s.preErr = nil, nil
	for ; next < len(list); next++ {
		if err := fn(next); err != nil {
			return err
		}
	}
	return nil
}

// readGroups reads planned groups of chunks at the same time and merges what they return.
func readGroups(ctx context.Context, st contract.Storage, chunks []contract.Chunk, groups [][]int) (map[string][]byte, map[string]error) {
	got, failed := map[string][]byte{}, map[string]error{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, group := range groups {
		part := make([]contract.Chunk, len(group))
		for k, i := range group {
			part[k] = chunks[i]
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			g, f := fetchBlobs(ctx, st, part)
			mu.Lock()
			defer mu.Unlock()
			for h, data := range g {
				got[h] = data
			}
			for h, err := range f {
				failed[h] = err
			}
		}()
	}
	wg.Wait()
	for h := range got {
		delete(failed, h) // read by one group, failed in another: the bytes are there
	}
	return got, failed
}

// readChunks reads chunks by their hashes: small ones in groups (fetchBlobs), the others with a request each, conc at a time.
func readChunks(ctx context.Context, st contract.Storage, chunks []contract.Chunk, conc int) (map[string][]byte, map[string]error) {
	var small, big []contract.Chunk
	for _, c := range chunks {
		if c.Size <= contract.BlobBatchItemMaxBytes {
			small = append(small, c)
		} else {
			big = append(big, c)
		}
	}
	got, failed := map[string][]byte{}, map[string]error{}
	groups := lfsync.PlanBlobGroups(small)
	for i := 0; i < len(groups); i += conc {
		g, f := readGroups(ctx, st, small, groups[i:min(i+conc, len(groups))])
		maps.Copy(got, g)
		maps.Copy(failed, f)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, conc)
	for _, c := range big {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			data, err := readChunk(ctx, st, c, c.SHA256)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed[c.SHA256] = err
			} else {
				got[c.SHA256] = data
			}
		})
	}
	wg.Wait()
	return got, failed
}
