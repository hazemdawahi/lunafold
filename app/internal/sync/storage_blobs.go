package sync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash"
	"io"
	"net/http"
	"strconv"

	"golang.org/x/sync/errgroup"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
)

func validSHA(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func digestMismatch(sha string) *contract.Error {
	return contract.NewError(contract.CodeDigestMismatch, "blob "+sha+" does not match its hash").
		WithDetails(map[string]any{"sha256": sha})
}

// Room implements contract.RoomTeller.
func (s *HTTPStorage) Room(now bool) (int64, bool) {
	free := s.room.Load()
	if now {
		free = s.roomNow.Load()
	}
	if free == nil {
		return 0, false
	}
	return *free, true
}

// RoomBig implements contract.BigRoomTeller.
func (s *HTTPStorage) RoomBig() (int64, bool) {
	if free := s.roomBig.Load(); free != nil {
		return *free, true
	}
	return 0, false
}

// Hold is the device's one hold of uploads that can wait (HoldOf).
func (s *HTTPStorage) Hold() *pace.Hold { return s.hold }

// uploadHeader says of the upload of ctx that it can wait (files-api.md §5).
func uploadHeader(ctx context.Context) http.Header {
	if contract.UploadNow(ctx) {
		return nil
	}
	return http.Header{contract.UploadHeader: {contract.UploadHeaderWait}}
}

// MissingBlobs returns the hashes the router lacks, in request order (duplicates once), in calls of
// at most blobMissingQueryMax hashes (Free: 900), files-api.md §5.
func (s *HTTPStorage) MissingBlobs(ctx context.Context, hashes []string) ([]string, error) {
	seen := make(map[string]bool, len(hashes))
	uniq := make([]string, 0, len(hashes))
	for _, h := range hashes {
		if !validSHA(h) {
			return nil, contract.Errorf(contract.CodeInvalidRequest, "invalid sha256 %q", h)
		}
		if !seen[h] {
			seen[h] = true
			uniq = append(uniq, h)
		}
	}
	limit := int(s.caps().BlobMissingQueryMax)
	if limit <= 0 {
		limit = contract.BlobMissingQueryMax
	}
	missing := map[string]bool{}
	for start := 0; start < len(uniq); start += limit {
		part := uniq[start:min(start+limit, len(uniq))]
		var out contract.BlobsMissingResponse
		req, err := jsonRequest(http.MethodPost, "/v1/blobs/missing", contract.BlobsMissingRequest{SHA256s: part})
		if err != nil {
			return nil, err
		}
		req.header = uploadHeader(ctx)
		resp, _, err := s.do(ctx, req)
		if err == nil {
			err = decodeBody(resp, &out)
		}
		if err != nil {
			return nil, err
		}
		s.room.Store(out.Room)
		s.roomNow.Store(out.RoomNow)
		s.roomBig.Store(out.RoomBig)
		for _, h := range out.Missing {
			missing[h] = true
		}
	}
	res := []string{}
	for _, h := range uniq {
		if missing[h] {
			res = append(res, h)
		}
	}
	return res, nil
}

// PutBlobs uploads blobs: items up to blobBatchItemMaxBytes go in batches (≤ blobBatchMaxCount items,
// ≤ blobBatchMaxBytes body), larger ones as single PUTs, uploadConcurrency requests at a time.
func (s *HTTPStorage) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	seen := map[string]bool{}
	var small, large []contract.BlobSource
	for _, b := range blobs {
		if !validSHA(b.SHA256) || b.Size < 1 || b.Size > contract.ChunkMaxBytes || b.Open == nil {
			return contract.Errorf(contract.CodeInvalidRequest, "invalid blob source %q (%d bytes)", b.SHA256, b.Size)
		}
		if seen[b.SHA256] {
			continue
		}
		seen[b.SHA256] = true
		if b.Size <= contract.BlobBatchItemMaxBytes {
			small = append(small, b)
		} else {
			large = append(large, b)
		}
	}
	batches := planBatches(small)
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(s.concurrency)
	for _, batch := range batches {
		if len(batch) == 1 {
			large = append(large, batch[0])
			continue
		}
		g.Go(func() error { return s.putBatch(gctx, batch) })
	}
	for _, b := range large {
		g.Go(func() error { return s.putBlob(gctx, b) })
	}
	return g.Wait()
}

// manifestItemBytes is the encoded size of one manifest item plus its separating comma.
func manifestItemBytes(size int64) int64 {
	return int64(len(`{"sha256":"`)+64+len(`","size":`)+len(strconv.FormatInt(size, 10))+len(`}`)) + 1
}

const manifestFrameBytes = int64(4 + len(`{"items":[]}`))

// planBatches groups small blobs into batches within blobBatchMaxCount and blobBatchMaxBytes.
func planBatches(items []contract.BlobSource) [][]contract.BlobSource {
	var out [][]contract.BlobSource
	var cur []contract.BlobSource
	total := manifestFrameBytes
	for _, b := range items {
		add := b.Size + manifestItemBytes(b.Size)
		if len(cur) > 0 && (len(cur) == contract.BlobBatchMaxCount || total+add > contract.BlobBatchMaxBytes) {
			out = append(out, cur)
			cur, total = nil, manifestFrameBytes
		}
		cur = append(cur, b)
		total += add
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

func (s *HTTPStorage) putBlob(ctx context.Context, b contract.BlobSource) error {
	req := request{method: http.MethodPut, path: "/v1/blobs/" + b.SHA256, ctype: "application/octet-stream",
		header: uploadHeader(ctx), length: b.Size, okStatus: []int{http.StatusOK, http.StatusCreated},
		body: func() (io.ReadCloser, error) { return openChecked(b) }}
	resp, _, err := s.do(ctx, req)
	if err != nil {
		return err
	}
	return decodeBody(resp, nil)
}

func (s *HTTPStorage) putBatch(ctx context.Context, batch []contract.BlobSource) error {
	manifest := contract.BlobBatchManifest{Items: make([]contract.BlobBatchItem, len(batch))}
	var total int64
	for i, b := range batch {
		manifest.Items[i] = contract.BlobBatchItem{SHA256: b.SHA256, Size: b.Size}
		total += b.Size
	}
	mb, err := contract.Marshal(manifest)
	if err != nil {
		return contract.NewError(contract.CodeInternal, err.Error())
	}
	req := request{method: http.MethodPost, path: "/v1/blobs/batch", ctype: contract.BlobBatchContentType,
		header: uploadHeader(ctx), length: 4 + int64(len(mb)) + total,
		body: func() (io.ReadCloser, error) {
			head := make([]byte, 4+len(mb))
			binary.BigEndian.PutUint32(head, uint32(len(mb)))
			copy(head[4:], mb)
			return &batchBody{head: bytes.NewReader(head), items: batch}, nil
		}}
	var out contract.BlobBatchResponse
	resp, _, err := s.do(ctx, req)
	if err != nil {
		return err
	}
	if err := decodeBody(resp, &out); err != nil {
		return err
	}
	stored := map[string]bool{}
	for _, r := range out.Results {
		switch r.Status {
		case "stored", "existed":
			stored[r.SHA256] = true
		case "digest_mismatch":
			return digestMismatch(r.SHA256)
		}
	}
	for _, b := range batch {
		if !stored[b.SHA256] {
			return contract.Errorf(contract.CodeUnavailable, "blob batch: no result for %s", b.SHA256)
		}
	}
	return nil
}

// batchBody streams the manifest frame and then each item, opened in turn and checked.
type batchBody struct {
	head  *bytes.Reader
	items []contract.BlobSource
	cur   io.ReadCloser
}

func (b *batchBody) Read(p []byte) (int, error) {
	if b.head.Len() > 0 {
		return b.head.Read(p)
	}
	for {
		if b.cur == nil {
			if len(b.items) == 0 {
				return 0, io.EOF
			}
			r, err := openChecked(b.items[0])
			if err != nil {
				return 0, err
			}
			b.cur, b.items = r, b.items[1:]
		}
		n, err := b.cur.Read(p)
		if err == io.EOF {
			b.cur.Close()
			b.cur = nil
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

func (b *batchBody) Close() error {
	if b.cur != nil {
		return b.cur.Close()
	}
	return nil
}

// openChecked opens a blob source and fails the request with digest_mismatch when the bytes do not
// match the declared size and hash (the source changed while reading): before the first byte is sent
// for a small one, as every settings file is, before the last byte for the others.
func openChecked(b contract.BlobSource) (io.ReadCloser, error) {
	r, err := b.Open()
	var data []byte
	small := b.Size <= contract.BlobBatchItemMaxBytes
	if err == nil && small {
		data, err = io.ReadAll(io.LimitReader(r, b.Size+1))
		r.Close()
	}
	switch {
	case err != nil:
		return nil, &localBodyError{err: contract.NewError(contract.CodeDigestMismatch, "blob source: "+err.Error()).
			WithDetails(map[string]any{"sha256": b.SHA256})}
	case !small:
		return &checkedReader{r: r, want: b.SHA256, left: b.Size, h: sha256.New()}, nil
	case contract.SHA256Hex(data) != b.SHA256:
		return nil, &localBodyError{err: digestMismatch(b.SHA256)}
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

type checkedReader struct {
	r    io.ReadCloser
	want string
	left int64
	h    hash.Hash
}

func (c *checkedReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		var one [1]byte
		if n, _ := c.r.Read(one[:]); n > 0 {
			return 0, &localBodyError{err: digestMismatch(c.want)}
		}
		return 0, io.EOF
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.h.Write(p[:n])
	c.left -= int64(n)
	if c.left == 0 {
		if hex.EncodeToString(c.h.Sum(nil)) != c.want {
			return 0, &localBodyError{err: digestMismatch(c.want)}
		}
		return n, nil
	}
	if err == io.EOF {
		return n, &localBodyError{err: digestMismatch(c.want)}
	}
	if err != nil {
		return n, &localBodyError{err: contract.NewError(contract.CodeDigestMismatch, "blob source: "+err.Error()).
			WithDetails(map[string]any{"sha256": c.want})}
	}
	return n, nil
}

func (c *checkedReader) Close() error { return c.r.Close() }

// GetBlob streams a blob or a range of it. Whole-blob reads are hashed while read: the final Read
// returns digest_mismatch when the bytes do not match.
func (s *HTTPStorage) GetBlob(ctx context.Context, sha string, r *contract.ByteRange) (io.ReadCloser, error) {
	if !validSHA(sha) {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "invalid sha256 %q", sha)
	}
	req := request{method: http.MethodGet, path: "/v1/blobs/" + sha, okStatus: []int{http.StatusOK}}
	if r != nil {
		if r.Offset < 0 {
			return nil, contract.NewError(contract.CodeInvalidRequest, "negative range offset")
		}
		v := "bytes=" + strconv.FormatInt(r.Offset, 10) + "-"
		if r.Length > 0 {
			v += strconv.FormatInt(r.Offset+r.Length-1, 10)
		}
		req.header = http.Header{"Range": {v}}
		req.okStatus = []int{http.StatusPartialContent, http.StatusOK}
	}
	resp, _, err := s.do(ctx, req)
	if err != nil {
		return nil, err
	}
	if r != nil && resp.StatusCode == http.StatusOK {
		// The router ignored the range: skip to it.
		if _, err := io.CopyN(io.Discard, resp.Body, r.Offset); err != nil {
			resp.Body.Close()
			return nil, contract.NewError(contract.CodeRangeNotSatisfiable, "blob shorter than the range offset")
		}
		if r.Length > 0 {
			return struct {
				io.Reader
				io.Closer
			}{io.LimitReader(resp.Body, r.Length), resp.Body}, nil
		}
		return resp.Body, nil
	}
	if r != nil {
		return resp.Body, nil
	}
	return &verifyingReader{rc: resp.Body, h: sha256.New(), want: sha}, nil
}

type verifyingReader struct {
	rc   io.ReadCloser
	h    hash.Hash
	want string
	err  error
}

func (v *verifyingReader) Read(p []byte) (int, error) {
	if v.err != nil {
		return 0, v.err
	}
	n, err := v.rc.Read(p)
	v.h.Write(p[:n])
	if err == io.EOF {
		if hex.EncodeToString(v.h.Sum(nil)) != v.want {
			v.err = digestMismatch(v.want)
			return n, v.err
		}
		return n, io.EOF
	}
	if err != nil {
		return n, contract.NewError(contract.CodeUnavailable, "blob read: "+err.Error())
	}
	return n, nil
}

func (v *verifyingReader) Close() error { return v.rc.Close() }

// BatchGet fetches blobs with POST /v1/blobs/batch-get (devices, files-api.md §5) and calls fn with
// each verified blob in request order. Blobs the router does not have are left out; it returns the
// hashes it did not deliver. The router stops before blobBatchMaxBytes, so BatchGet asks again for
// the rest.
func (s *HTTPStorage) BatchGet(ctx context.Context, hashes []string, fn func(sha string, data []byte) error) (absent []string, err error) {
	pending := append([]string(nil), hashes...)
	for len(pending) > 0 {
		part := pending[:min(len(pending), contract.BlobBatchMaxCount)]
		got, err := s.batchGetOnce(ctx, part, fn)
		if err != nil {
			return nil, err
		}
		last := -1
		for i, h := range part {
			if got[h] {
				last = i
			}
		}
		// Every single blob fits in a batch, so an empty answer means none is stored; hashes
		// before the last delivered one were skipped because they are absent.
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

func (s *HTTPStorage) batchGetOnce(ctx context.Context, part []string, fn func(string, []byte) error) (map[string]bool, error) {
	req, err := jsonRequest(http.MethodPost, "/v1/blobs/batch-get", contract.BlobBatchGetRequest{SHA256s: part})
	if err != nil {
		return nil, err
	}
	resp, _, err := s.do(ctx, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	items, err := readBatchManifest(resp.Body)
	if err != nil {
		return nil, err
	}
	got := map[string]bool{}
	for _, it := range items {
		if it.Size < 0 || it.Size > contract.ChunkMaxBytes || !validSHA(it.SHA256) {
			return nil, contract.NewError(contract.CodeUnavailable, "blob batch: invalid manifest item")
		}
		data := make([]byte, it.Size)
		if _, err := io.ReadFull(resp.Body, data); err != nil {
			return nil, contract.NewError(contract.CodeUnavailable, "blob batch: truncated body").WithDetails(map[string]any{"sha256": it.SHA256})
		}
		if contract.SHA256Hex(data) != it.SHA256 {
			return nil, digestMismatch(it.SHA256)
		}
		got[it.SHA256] = true
		if err := fn(it.SHA256, data); err != nil {
			return nil, err
		}
	}
	return got, nil
}

func readBatchManifest(r io.Reader) ([]contract.BlobBatchItem, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, contract.NewError(contract.CodeUnavailable, "blob batch: missing manifest length")
	}
	n := binary.BigEndian.Uint32(head[:])
	if n > contract.BlobBatchMaxBytes {
		return nil, contract.NewError(contract.CodeUnavailable, "blob batch: manifest too large")
	}
	mb := make([]byte, n)
	if _, err := io.ReadFull(r, mb); err != nil {
		return nil, contract.NewError(contract.CodeUnavailable, "blob batch: truncated manifest")
	}
	var m contract.BlobBatchManifest
	if err := json.Unmarshal(mb, &m); err != nil {
		return nil, contract.NewError(contract.CodeUnavailable, "blob batch: invalid manifest")
	}
	return m.Items, nil
}
