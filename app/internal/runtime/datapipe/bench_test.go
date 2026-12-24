//go:build !windows

package datapipe

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sync"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// stamp is a store for versions whose files are all alike: it makes the bytes as they are asked for, checks every hash as a
// real store does, and keeps nothing. So a transfer of any size measures the path alone.
type stamp struct {
	mu     sync.Mutex
	pieces map[int64][]byte // by size
}

// alike is a version of files equal files, or of one file, with size bytes together.
func alike(path string, files, size int64) contract.DataSet {
	set := contract.DataSet{SpaceID: spaceID, Path: path, Kind: contract.DataPack, Version: 1, Size: size, Files: files, Origin: laptopID, Home: laptopID}
	if files == 1 {
		set.Kind = contract.DataFileSet
	}
	m, err := contract.WriteDataManifest(io.Discard, (&stamp{}).files(set))
	if err != nil {
		panic(err)
	}
	set.ManifestID = m.ID
	return set
}

func (s *stamp) piece(size int64) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pieces[size] == nil {
		if s.pieces == nil {
			s.pieces = map[int64][]byte{}
		}
		s.pieces[size] = bytes.Repeat([]byte(contract.SHA256Hex(fmt.Append(nil, size))), int(size/64+1))[:size]
	}
	return s.pieces[size]
}

func (s *stamp) files(set contract.DataSet) func(func(contract.DataFile, error) bool) {
	return func(yield func(contract.DataFile, error) bool) {
		sums := map[int64]string{}
		for i := range set.Files {
			f := contract.DataFile{Path: ".", Size: set.Size / set.Files}
			if set.Kind == contract.DataPack {
				f.Path = fmt.Sprintf("%08d", i)
			}
			for n := int64(0); contract.DataPieceSize(f.Size, n) > 0; n++ {
				k := contract.DataPieceSize(f.Size, n)
				if sums[k] == "" {
					sums[k] = contract.SHA256Hex(s.piece(k))
				}
				f.Pieces = append(f.Pieces, contract.Chunk{SHA256: sums[k], Size: k})
			}
			if !yield(f, nil) {
				return
			}
		}
	}
}

func (s *stamp) Source(_ context.Context, t contract.DataTransfer) (contract.DataSource, error) {
	src := &stampSource{s: s, set: t.Set}
	for f := range s.files(t.Set) {
		src.want = append(src.want, f.Pieces...)
	}
	return src, nil
}

func (s *stamp) Sink(_ context.Context, t contract.DataTransfer) (contract.DataSink, error) {
	return &stampSink{set: t.Set}, nil
}

type stampSource struct {
	s    *stamp
	set  contract.DataSet
	want []contract.Chunk
}

func (r *stampSource) Manifest(w io.Writer) error {
	_, err := contract.WriteDataManifest(w, r.s.files(r.set))
	return err
}

func (r *stampSource) Pieces(_ context.Context, from, count int64, fn func([]byte) error) error {
	for _, c := range r.want[from : from+count] {
		b := r.s.piece(c.Size)
		if contract.SHA256Hex(b) != c.SHA256 {
			return contract.NewError(contract.CodeConflict, "")
		}
		if err := fn(b); err != nil {
			return err
		}
	}
	return nil
}

func (r *stampSource) Close() error { return nil }

type stampSink struct {
	set       contract.DataSet
	want      []contract.Chunk
	next, got int
}

func (k *stampSink) NeedsManifest() bool { return k.want == nil }

func (k *stampSink) TakeManifest(_ context.Context, r io.Reader) error {
	_, err := contract.ReadDataManifest(r, k.set, func(f contract.DataFile) error { k.want = append(k.want, f.Pieces...); return nil })
	return err
}

func (k *stampSink) Next(context.Context) (int64, []contract.Chunk, error) {
	from, size := k.next, int64(0)
	for k.next < len(k.want) && k.next-from < contract.DataBatchPieces && size+k.want[k.next].Size <= contract.DataBatchBytes {
		size += k.want[k.next].Size
		k.next++
	}
	return int64(from), k.want[from:k.next], nil
}

func (k *stampSink) Take(_ context.Context, b []byte) error {
	if contract.SHA256Hex(b) != k.want[k.got].SHA256 {
		return contract.NewError(contract.CodeDigestMismatch, "")
	}
	k.got++
	return nil
}

func (k *stampSink) Finish(context.Context) error {
	if k.got != len(k.want) {
		return contract.NewError(contract.CodeInternal, "")
	}
	return nil
}

func (k *stampSink) Close() error { return nil }

// BenchmarkPipe is the speed of the path with nothing read from or written to a disk: one big file and many small ones, over
// the socket alone and through ssh, an sshd on this computer and the relay.
func BenchmarkPipe(b *testing.B) {
	for _, v := range []struct {
		name  string
		files int64
		size  int64
	}{{"one file of 1 GiB", 1, 1 << 30}, {"20000 files of 10 KB", 20000, 20000 * 10000}} {
		set := alike("data", v.files, v.size)
		for _, path := range []string{"socket", "ssh"} {
			for _, way := range []struct{ name, from, to string }{{"push", laptopID, machineID}, {"pull", machineID, laptopID}} {
				b.Run(v.name+"/"+path+"/"+way.name, func(b *testing.B) {
					w := newWorld(b, nil, nil)
					w.serveStore(new(stamp))
					p := w.pipe()
					p.o.Store = new(stamp)
					if path == "ssh" {
						p = NewPipe(PipeOptions{Host: newSSHD(b).leadTo(b, w.dir), Self: laptopID, Store: new(stamp)})
						defer p.Close()
						if err := p.Run(b.Context(), w.transfer(alike("data", 1, 1), laptopID, machineID)); err != nil { // the connection is not what is measured
							b.Fatal(err)
						}
					}
					b.SetBytes(v.size)
					for b.Loop() {
						if err := p.Run(b.Context(), w.transfer(set, way.from, way.to)); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		}
	}
}
