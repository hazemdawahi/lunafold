package hoststop

import (
	"context"
	"io"
	gosync "sync"
	"sync/atomic"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
	"github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Storage is the device's client for files and blobs (sync.HTTPStorage), with all that the file sync and the agent state
// look for in it beside contract.Storage: a Meter hides what is not named here.
type Storage interface {
	contract.Storage
	contract.RoomTeller
	contract.BigRoomTeller
	sync.BlobBatchGetter
	// Hold is the device's one hold of uploads that can wait (sync.HoldOf).
	Hold() *pace.Hold
	// Devices tells a version that a laptop wrote from one of a machine.
	Devices(ctx context.Context) ([]contract.Device, error)
	// ListSessions says where each stored session was at work last.
	ListSessions(ctx context.Context) ([]contract.SessionSummary, error)
	// Compare asks another machine which changes it knows (state.md §18.10).
	Compare(ctx context.Context, deviceID string, q contract.CompareRequest) (contract.Signed, error)
}

// Meter is a Storage that sees what gets through. The file sync and the agent state work through one Meter, so that Save
// can tell a slow router from one that takes nothing.
type Meter struct {
	Storage
	bytes atomic.Int64 // of everybody who works through it
	// Big, if any, are the bytes of big files that moved or that a look at them read, since the start: they go past the router
	// (data-moves.md §1). Set before the first use.
	Big func() int64

	mu gosync.Mutex
	// sent is how far the blobs of uploads that failed got: the same bytes sent again are no progress.
	sent map[string]int64
}

// NewMeter wraps s.
func NewMeter(s Storage) *Meter { return &Meter{Storage: s, sent: map[string]int64{}} }

func (m *Meter) big() int64 {
	if m.Big == nil {
		return 0
	}
	return m.Big()
}

// all are the bytes that tell whether something still gets through.
func (m *Meter) all() int64 { return m.bytes.Load() + m.big() }

// count is what one Flush did: its context carries it.
type count struct {
	bytes   atomic.Int64 // that got through, up or down
	changes atomic.Int64 // commits, and files that changed while they were sent

	mu   gosync.Mutex
	puts []file // what the commits took
}

type countKey struct{}

func (m *Meter) moved(ctx context.Context, n int64) {
	m.bytes.Add(n)
	if c, ok := ctx.Value(countKey{}).(*count); ok {
		c.bytes.Add(n)
	}
}

func changed(ctx context.Context) {
	if c, ok := ctx.Value(countKey{}).(*count); ok {
		c.changes.Add(1)
	}
}

// PutBlobs is contract.Storage.
func (m *Meter) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	counted := make([]contract.BlobSource, len(blobs))
	for i, b := range blobs {
		open, sha := b.Open, b.SHA256
		if open != nil {
			b.Open = func() (io.ReadCloser, error) {
				r, err := open()
				if err != nil {
					return nil, err
				}
				at := int64(0)
				return reading{r, func(n int) {
					at += int64(n)
					m.mu.Lock()
					more := at - m.sent[sha]
					if more > 0 {
						m.sent[sha] = at
					}
					m.mu.Unlock()
					if more > 0 {
						m.moved(ctx, more)
					}
				}}, nil
			}
		}
		counted[i] = b
	}
	err := m.Storage.PutBlobs(ctx, counted)
	switch {
	case err == nil:
		m.mu.Lock()
		for _, b := range blobs {
			delete(m.sent, b.SHA256)
		}
		m.mu.Unlock()
	case contract.IsCode(err, contract.CodeDigestMismatch):
		changed(ctx)
	}
	return err
}

// GetBlob is contract.Storage: a Flush takes what the other machines did before it sends its own.
func (m *Meter) GetBlob(ctx context.Context, sha256 string, r *contract.ByteRange) (io.ReadCloser, error) {
	body, err := m.Storage.GetBlob(ctx, sha256, r)
	if err != nil {
		return nil, err
	}
	return reading{body, func(n int) { m.moved(ctx, int64(n)) }}, nil
}

// BatchGet is sync.BlobBatchGetter.
func (m *Meter) BatchGet(ctx context.Context, hashes []string, fn func(sha string, data []byte) error) ([]string, error) {
	return m.Storage.BatchGet(ctx, hashes, func(sha string, data []byte) error {
		m.moved(ctx, int64(len(data)))
		return fn(sha, data)
	})
}

// Commit is contract.Storage.
func (m *Meter) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	res, err := m.Storage.Commit(ctx, ns, req)
	if err == nil {
		m.moved(ctx, 1)
		changed(ctx)
		if c, ok := ctx.Value(countKey{}).(*count); ok {
			c.mu.Lock()
			defer c.mu.Unlock()
			for _, ch := range req.Changes {
				if ch.Op == contract.OpPut {
					c.puts = append(c.puts, file{ns, ch.Path})
				}
			}
		}
	}
	return res, err
}

type reading struct {
	io.ReadCloser
	read func(n int)
}

func (r reading) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if n > 0 {
		r.read(n)
	}
	return n, err
}
