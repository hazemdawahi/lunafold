//go:build darwin || linux

package datasync

import (
	"context"
	"io"
	"iter"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datapipe"
)

// hose is the disk of either end of a transfer without the disk: every piece of the file is the same one.
type hose struct {
	Store
	set    contract.DataSet
	file   contract.DataFile
	piece  []byte
	placed chan struct{}
	came   atomic.Int64
}

func newHose(t *testing.T, size int64) *hose {
	h := &hose{piece: make([]byte, contract.WorkerChunkBytes), placed: make(chan struct{})}
	id := contract.SHA256Hex(h.piece)
	for at := int64(0); at < size; at += int64(len(h.piece)) {
		h.file.Pieces = append(h.file.Pieces, contract.Chunk{SHA256: id, Size: int64(len(h.piece))})
	}
	h.file.Path, h.file.Size = ".", int64(len(h.file.Pieces)*len(h.piece))
	m, err := contract.WriteDataManifest(io.Discard, h.files())
	if err != nil {
		t.Fatal(err)
	}
	h.set = contract.DataSet{SpaceID: spaceID, Path: "data/train.bin", Kind: contract.DataFileSet, Version: 1, ManifestID: m.ID, Size: h.file.Size, Files: 1,
		Origin: macID, Home: macID, ChangedAt: 1, GoneIn: 1}
	return h
}

func (h *hose) files() iter.Seq2[contract.DataFile, error] {
	return func(yield func(contract.DataFile, error) bool) { yield(h.file, nil) }
}
func (h *hose) Tidy(context.Context) error                       { return nil }
func (h *hose) Disks([]string) ([]contract.DataDisk, error)      { return nil, nil }
func (h *hose) Place(context.Context, ...contract.DataSet) error { close(h.placed); return nil }
func (h *hose) ReadManifest(_ contract.DataSet, fn func(contract.DataFile) error) error {
	return fn(h.file)
}
func (h *hose) Source(context.Context, contract.DataTransfer) (contract.DataSource, error) {
	return hoseEnd{h, new(int64)}, nil
}
func (h *hose) Sink(context.Context, contract.DataTransfer) (contract.DataSink, error) {
	return hoseEnd{h, new(int64)}, nil
}

type hoseEnd struct {
	*hose
	at *int64
}

func (e hoseEnd) Manifest(w io.Writer) error {
	_, err := contract.WriteDataManifest(w, e.files())
	return err
}
func (e hoseEnd) Pieces(_ context.Context, _, count int64, fn func([]byte) error) error {
	for range count {
		if err := fn(e.piece); err != nil {
			return err
		}
	}
	return nil
}
func (e hoseEnd) NeedsManifest() bool { return *e.at == 0 }
func (e hoseEnd) TakeManifest(_ context.Context, r io.Reader) error {
	_, err := io.Copy(io.Discard, r)
	return err
}
func (e hoseEnd) Next(context.Context) (int64, []contract.Chunk, error) {
	from := *e.at
	*e.at = min(from+contract.DataBatchBytes/contract.WorkerChunkBytes, int64(len(e.file.Pieces)))
	return from, e.file.Pieces[from:*e.at], nil
}
func (e hoseEnd) Take(_ context.Context, piece []byte) error {
	e.came.Add(int64(len(piece)))
	return nil
}
func (e hoseEnd) Finish(context.Context) error { return nil }
func (e hoseEnd) Close() error                 { return nil }

// blank are records without anything in them.
type blank struct{ Layer }

func (blank) Look(context.Context, string, How) (Look, error)   { return Look{}, nil }
func (blank) Here(string, string) (s contract.DataSet, ok bool) { return s, false }
func (blank) Held() iter.Seq[contract.DataSet]                  { return slices.Values[[]contract.DataSet](nil) }

// Many GB pass through both ends of the pipe and both loops in this process, and it needs less than 50 MB more. 40 GB of them with
// LUNAFOLD_TEST_DATA_GB=40.
func TestMemoryWhileManyPass(t *testing.T) {
	gb, _ := strconv.ParseInt(os.Getenv("LUNAFOLD_TEST_DATA_GB"), 10, 64)
	gives, takes := newHose(t, max(gb, 2)*gib), newHose(t, max(gb, 2)*gib)
	ctx, cancel := context.WithCancel(t.Context())
	line, logs := &memory{}, &lockedLog{}
	log := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	spaces := func() []string { return []string{spaceID} }
	gpu := New(Options{Self: gpuID, Spaces: spaces, Layer: blank{}, Store: takes, Logger: log})
	mac := New(Options{Self: macID, Spaces: spaces, Layer: blank{}, Store: gives, Logger: log, Reach: func() []contract.DataReach { return []contract.DataReach{{DeviceID: gpuID}} },
		Pipe: func(_ string, _ bool, s contract.DataStore) (Pipe, error) {
			return datapipe.NewPipe(datapipe.PipeOptions{Host: datapipe.Host{Dir: "/nowhere"}, Self: macID, Store: s, Logger: log,
				Start: func(string, ...string) (io.ReadWriteCloser, error) { return line.dial() }}), nil
		}})
	l, err := line.listen()
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{}, 3)
	go func() { _ = mac.Run(ctx); ended <- struct{}{} }()
	go func() { _ = gpu.Run(ctx); ended <- struct{}{} }()
	go func() {
		_ = (&datapipe.Server{Self: gpuID, Store: gpu.Served(), Transfer: gpu.Lookup, Logger: log}).Serve(ctx, l)
		ended <- struct{}{}
	}()
	defer func() {
		cancel()
		for range 3 {
			<-ended
		}
	}()
	<-mac.runs
	<-gpu.runs

	used := func() int64 {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapInuse + m.StackInuse)
	}
	runtime.GC()
	before, most := used(), int64(0)
	o := contract.DataTransferOrder{Transfer: contract.DataTransfer{TransferID: contract.NewID(contract.IDPrefixDataTransfer, time.Now()), Set: gives.set, From: macID, To: gpuID,
		Secret: contract.SHA256Hex(nil)}}
	for _, end := range []*Loop{gpu, mac} {
		if _, err := end.OnTransfer(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	began := time.Now()
	for came, at := int64(-1), began; ; {
		select {
		case <-takes.placed:
			if n := takes.came.Load(); n != gives.set.Size {
				t.Errorf("%d bytes came of %d", n, gives.set.Size)
			}
			t.Logf("%d GB in %s, with at most %d MB more", gives.set.Size/gib, time.Since(began).Round(time.Millisecond), (most-before)/mib)
			if most-before > 50*mib {
				t.Errorf("%d MB more", (most-before)/mib)
			}
			return
		case <-time.After(20 * time.Millisecond):
			most = max(most, used())
			if n := takes.came.Load(); n != came {
				came, at = n, time.Now()
			} else if time.Since(at) > time.Minute {
				t.Fatalf("nothing moves after %d MB\n%s", n/mib, logs)
			}
		}
	}
}
