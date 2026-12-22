package sync

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// An upload has no deadline for all its pieces (D-99, D-322; reliability audit, gap 34).

// shortOpTimeout shortens opTimeout until the test ends. Call it before the test's devices exist:
// their stop then comes before the value goes back.
func shortOpTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := opTimeout
	opTimeout = d
	t.Cleanup(func() { opTimeout = old })
}

// threeChunks is a file of three chunks with distinct content.
func threeChunks() []byte {
	data := make([]byte, 2*contract.WorkerChunkBytes+4096)
	for i := range data {
		data[i] = byte(i*31 + i/contract.WorkerChunkBytes)
	}
	return data
}

// slowUpload makes every PutBlobs of d take d more after its blobs are stored, unless its context
// ends first.
func (d *device) slowUpload(took time.Duration) {
	d.st.mu.Lock()
	d.st.onPutBlobs = func(ctx context.Context, _ []contract.BlobSource) error {
		select {
		case <-time.After(took):
			return nil
		case <-ctx.Done():
			return fmt.Errorf("the upload was cut: %w", ctx.Err())
		}
	}
	d.st.mu.Unlock()
}

// The puts of an upload may take longer than opTimeout, the limit of one router operation. Before
// D-322 the missing check and every put of the batch shared that one deadline: on a slow link no
// piece ended in time, the router stores nothing of a request that was cut, and the round started
// the same pieces again, for ever. The upload still ends when its caller gives up.
func TestAnUploadMayOutlastTheOperationTimeout(t *testing.T) {
	shortOpTimeout(t, 150*time.Millisecond)
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.slowUpload(600 * time.Millisecond)
	a.write("slow.bin", "a file whose upload takes longer than one operation may")
	if _, err := a.s.Flush(testCtx(t), testNS); err != nil {
		t.Fatalf("Flush of an upload of 600 ms with opTimeout at 150 ms: %v", err)
	}
	c.mustEntry("slow.bin")
	if st := a.s.Status()[0]; st.LastError != nil || st.PendingUploads != 0 {
		t.Fatalf("status after the upload: %+v", st)
	}

	a.write("slower.bin", "another file on the slow link")
	ctx, cancel := context.WithTimeout(testCtx(t), 100*time.Millisecond)
	defer cancel()
	if _, err := a.s.Flush(ctx, testNS); err == nil {
		t.Fatal("an upload outlasted the caller that gave up")
	}
}

// Reliability audit U11: an upload that took longer than blobRecheckAfterMs by the wall clock (a
// device that slept 8 days in the middle of it) asks the router again which chunks it lacks, and
// stores them again, before the commit names them: the router's cleanup may have removed a chunk
// that no entry named yet.
func TestCommitChecksTheBlobsAgainAfterALongStop(t *testing.T) {
	data := threeChunks()
	r := newRetryRig(t, contract.DeviceLaptop)
	gate, blocked := make(chan struct{}), make(chan struct{}, 1)
	var once gosync.Once
	r.d.st.mu.Lock()
	r.d.st.onPutBlobs = func(ctx context.Context, _ []contract.BlobSource) error {
		first := false
		once.Do(func() { first = true })
		if !first {
			return nil
		}
		blocked <- struct{}{}
		select {
		case <-gate:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	r.d.st.mu.Unlock()
	checks := r.d.st.missingChecks()
	r.d.write("big.bin", string(data))
	done := make(chan error, 1)
	go func() {
		_, err := r.d.s.Flush(r.ctx, testNS)
		done <- err
	}()
	select {
	case <-blocked:
	case err := <-done:
		t.Fatalf("the upload ended before its first put: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatal("no put")
	}
	r.clk.Advance(8 * 24 * time.Hour)
	chunks := digestBytes(data).Chunks
	r.c.base.DropBlob(chunks[0].SHA256)
	close(gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := r.d.st.missingChecks() - checks; n < 2 {
		t.Fatalf("%d missing check before the commit, want a second one after the long stop", n)
	}
	for _, ch := range r.c.mustEntry("big.bin").Chunks {
		if _, ok := r.c.base.Blob(ch.SHA256); !ok {
			t.Fatalf("the committed entry names chunk %s, which is not stored", ch.SHA256)
		}
	}
}

// The device can sleep in the middle of the check too (a check of many chunks is several requests).
// Its answer is then as old as an upload that slept, also when it found nothing missing: the check
// runs again before the commit names what the router's cleanup took meanwhile.
func TestCommitChecksTheBlobsAgainWhenTheCheckItselfTookDays(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	sha := r.c.base.AddBlob([]byte("stored already"))
	slept := false
	r.d.st.mu.Lock()
	r.d.st.onMissing = func() {
		if !slept {
			slept = true
			r.clk.Advance(8 * 24 * time.Hour)
			r.c.base.DropBlob(sha)
		}
	}
	r.d.st.mu.Unlock()
	r.d.write("met.txt", "stored already")
	if _, err := r.d.s.Flush(r.ctx, testNS); err != nil {
		t.Fatal(err)
	}
	if got := r.c.remoteContent("met.txt"); got != "stored already" {
		t.Fatalf("met.txt is stored as %q", got)
	}
}

// The router refuses a commit that names a chunk its cleanup took after the check (blob_missing,
// state.md §2.2). The same round checks, uploads and commits again.
func TestARefusedCommitIsUploadedAgainInTheSameRound(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	sha := digestBytes([]byte("taken after the check")).Chunks[0].SHA256
	refused := false
	r.d.st.mu.Lock()
	r.d.st.onCommit = func(contract.CommitRequest) error {
		if refused {
			return nil
		}
		refused = true
		r.c.base.DropBlob(sha)
		return contract.NewError(contract.CodeBlobMissing, "a chunk is not stored any more").WithDetails(map[string]any{"sha256": sha})
	}
	r.d.st.mu.Unlock()
	r.d.write("taken.txt", "taken after the check")
	if _, err := r.d.s.Flush(r.ctx, testNS); err != nil {
		t.Fatal(err)
	}
	if got := r.c.remoteContent("taken.txt"); !refused || got != "taken after the check" {
		t.Fatalf("refused %v, taken.txt is stored as %q", refused, got)
	}
}

// Nothing of a commit is stored before all of its files are uploaded, and the router keeps a chunk
// that no commit named for gcGraceDays. A commit of 1,000 videos can take longer than that to send:
// its first chunks would be gone again before it ends, every time. So a commit holds at most
// commitContentMaxBytes of file content, and a larger file goes alone.
func TestACommitHoldsAtMostCommitContentMaxBytesOfFiles(t *testing.T) {
	const mib = contract.CommitContentMaxBytes / 1024
	var list []change
	for i, size := range []int64{400 * mib, 400 * mib, 400 * mib, 3072 * mib, mib, 1023 * mib, 1} {
		list = append(list, change{path: fmt.Sprintf("videos/clip-%d.mov", i), op: contract.OpPut, kind: contract.EntryFile, digest: Digest{Size: size}})
	}
	var files []int
	for _, batch := range splitBatches(list) {
		files = append(files, len(batch))
	}
	if want := []int{2, 1, 1, 2, 1}; fmt.Sprint(files) != fmt.Sprint(want) {
		t.Fatalf("files in each commit: %v, want %v", files, want)
	}
}

// A put that keeps failing is sent again for the upload's retry limit, counted from its first
// failed attempt, and then given up with the router's error: the round ends though its context has
// no deadline. Without the limit the request is sent again for as long as its context lives. (A
// test of the limit D-322 adds; the code before it had none.)
func TestStorageGivesUpAFailingUploadAfterItsRetryLimit(t *testing.T) {
	clock := fakes.NewClock(time.Unix(1700000000, 0))
	var s *HTTPStorage
	s, stub := newStubStorage(t, StorageOptions{Clock: clock}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		writeErrBody(w, 503, contract.CodeUnavailable, true, 30_000, nil)
	})
	recorded := s.sleep
	s.sleep = func(ctx context.Context, d time.Duration) error {
		clock.Advance(d) // a wait between attempts takes its time
		return recorded(ctx, d)
	}
	blob := blobOf(bytes.Repeat([]byte("x"), contract.BlobBatchItemMaxBytes+1)) // a single PUT
	err := s.PutBlobs(withRetryLimit(context.Background(), 2*time.Minute), []contract.BlobSource{blob})
	if !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("err = %v, want the router's unavailable", err)
	}
	// attempts at 0, 30, 60, 90 and 120 s; a sixth would start past the limit
	if n := len(stub.Calls()); n != 5 {
		t.Fatalf("%d attempts in a retry limit of 2 minutes with waits of 30 s, want 5", n)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := 0
	s2, _ := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, _ int) {
		if n++; n == 50 {
			cancel()
		}
		writeErrBody(w, 503, contract.CodeUnavailable, true, 30_000, nil)
	})
	if err := s2.PutBlobs(ctx, []contract.BlobSource{blob}); err == nil || n != 50 {
		t.Fatalf("with no limit: %d attempts, err %v; want attempts until the context ended", n, err)
	}
}
