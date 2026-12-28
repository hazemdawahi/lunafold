package datapipe

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"io"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What both sides of a transfer do the same way (data.md §6.5, §6.6): the proof, the end that takes a version and the end
// that gives it.

func newChallenge() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

// checkProof reads the other side's proof: m must hold mac.
func checkProof(m *contract.DataPipeMessage, mac string) error {
	if m.Type != contract.DataPipeProof || !hmac.Equal([]byte(m.Mac), []byte(mac)) {
		return contract.NewError(contract.CodeUnauthorized, "data pipe: the other side did not prove itself")
	}
	return nil
}

// progress is what the connections of one transfer brought.
type progress struct {
	moved bool  // the last connection brought a piece
	first int64 // the first piece that connection was asked for, counted from 1; 0: none
}

// transfer does this side's part of t, once both sides have proven themselves.
func (c *conn) transfer(ctx context.Context, t contract.DataTransfer, self string, store contract.DataStore, pr *progress) error {
	if t.To == self {
		sink, err := store.Sink(ctx, t)
		if err != nil {
			return err
		}
		defer sink.Close() // saves what came, after a cut too
		return c.take(ctx, sink, pr)
	}
	src, err := store.Source(ctx, t)
	if err != nil {
		return err
	}
	defer src.Close()
	return c.give(ctx, t.Set, src, pr)
}

// take asks for what this device lacks, two batches ahead, and hands each piece to the sink as it comes. A batch is what the sink
// names, or c.batch bytes of it.
func (c *conn) take(ctx context.Context, sink contract.DataSink, pr *progress) error {
	if sink.NeedsManifest() {
		if err := c.send(contract.DataPipeMessage{Type: contract.DataPipeWant, Manifest: true}); err != nil {
			return err
		}
		if err := sink.TakeManifest(ctx, &textReader{c: c}); err != nil {
			return err
		}
	}
	var ahead []int // how many pieces are still to come of each batch
	var from int64
	var pieces []contract.Chunk // of the sink's batch, those that were not asked for yet
	ask := func() (err error) {
		if len(pieces) == 0 {
			if from, pieces, err = sink.Next(ctx); err != nil || len(pieces) == 0 {
				return err
			}
		}
		n := len(pieces)
		if c.batch > 0 {
			size := pieces[0].Size
			for n = 1; n < len(pieces) && size+pieces[n].Size <= c.batch; n++ {
				size += pieces[n].Size
			}
		}
		first, count := from, int64(n)
		ahead = append(ahead, n)
		from, pieces = from+count, pieces[n:]
		return c.send(contract.DataPipeMessage{Type: contract.DataPipeWant, From: &first, Count: &count})
	}
	for range 2 {
		if err := ask(); err != nil {
			return err
		}
	}
	for len(ahead) > 0 {
		b, err := c.bytes()
		if err != nil {
			return err
		}
		if err := sink.Take(ctx, b); err != nil {
			return err
		}
		c.free <- b
		pr.moved = true
		if ahead[0]--; ahead[0] > 0 {
			continue
		}
		ahead = ahead[1:]
		if err := ask(); err != nil {
			return err
		}
	}
	if err := sink.Finish(ctx); err != nil {
		return err
	}
	whole := true
	return c.send(contract.DataPipeMessage{Type: contract.DataPipeDone, Whole: &whole})
}

// textReader reads a manifest's text from bytes frames. Only the empty frame ends it: a lost connection is an error.
type textReader struct {
	c       *conn
	b, rest []byte
	ended   bool
}

func (r *textReader) Read(p []byte) (int, error) {
	if len(r.rest) == 0 {
		if r.b != nil {
			r.c.free <- r.b
			r.b = nil
		}
		if r.ended {
			return 0, io.EOF
		}
		b, err := r.c.bytes()
		if err != nil {
			return 0, err
		}
		if r.ended = len(b) == 0; r.ended {
			r.c.free <- b
			return 0, io.EOF
		}
		r.b, r.rest = b, b
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

// give answers what the other side asks for until it has everything. It gives the manifest once, and each piece once: a side that
// asks for more is not after the version.
func (c *conn) give(ctx context.Context, set contract.DataSet, src contract.DataSource, pr *progress) error {
	pieces, err := mayLeave(set, src)
	if err != nil {
		return err
	}
	last := pr.first
	*pr = progress{}
	told, next := false, int64(0) // the manifest went; the first piece that was not asked for yet
	for {
		m, err := c.message(0) // only silence ends the wait: the other side may be hashing what it has already
		if err != nil {
			return err
		}
		switch {
		case m.Type == contract.DataPipeDone && m.Whole != nil && *m.Whole:
			return nil
		case m.Type == contract.DataPipeDone:
			return contract.NewError(contract.CodeUnavailable, "data pipe: the other side has enough for now")
		case m.Type == contract.DataPipeWant && m.Manifest && !told:
			told = true
			if err = src.Manifest(textWriter{c}); err == nil {
				err = c.write(frameBytes, nil, true)
			}
		case m.Type == contract.DataPipeWant && m.From != nil && m.Count != nil && *m.Count > 0 && *m.From >= next && *m.From <= pieces-*m.Count:
			next = *m.From + *m.Count
			if pr.first == 0 {
				pr.first = *m.From + 1
			}
			// The connection before this one brought something only if this one is asked for a later piece.
			pr.moved = pr.first > last
			n := *m.Count
			err = src.Pieces(ctx, *m.From, n, func(piece []byte) error {
				n--
				return c.write(frameBytes, piece, n == 0)
			})
		default:
			err = broken("a message that makes no sense here")
		}
		if err != nil {
			return err
		}
	}
}

// mayLeave reads the manifest as the other side will, and returns how many pieces it has. A path that no data set may hold
// stops the transfer here too, before a name or a piece leaves.
func mayLeave(set contract.DataSet, src contract.DataSource) (int64, error) {
	r, w := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.CloseWithError(src.Manifest(w))
	}()
	m, err := contract.ReadDataManifest(r, set, func(contract.DataFile) error { return nil })
	r.Close()
	<-done
	return m.Pieces, err
}

// textWriter writes a manifest's text as bytes frames.
type textWriter struct{ c *conn }

func (w textWriter) Write(p []byte) (int, error) {
	for rest := p; len(rest) > 0; {
		n := min(len(rest), contract.ChunkMaxBytes)
		if err := w.c.write(frameBytes, rest[:n], false); err != nil {
			return 0, err
		}
		rest = rest[n:]
	}
	return len(p), nil
}
