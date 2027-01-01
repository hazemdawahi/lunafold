package sync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The temp files of cut downloads and the disk (state.md §5.5).

// memHub has the pieces of files in memory. after counts down the bytes that it sends before it is cut; below 0 it never is.
type memHub struct {
	pieces map[string][]byte
	sent   int
	after  int
}

func (h *memHub) entry(p string, text []byte, size int) *contract.Entry {
	if h.pieces == nil {
		h.pieces, h.after = map[string][]byte{}, -1
	}
	en := &contract.Entry{Path: p, Kind: contract.EntryFile, Size: int64(len(text))}
	for off := 0; off < len(text); off += size {
		b := text[off:min(off+size, len(text))]
		sha := contract.SHA256Hex(b)
		h.pieces[sha] = b
		en.Chunks = append(en.Chunks, contract.Chunk{SHA256: sha, Size: int64(len(b))})
	}
	return en
}

// memStorage is the storage of h.
type memStorage struct {
	contract.Storage
	h *memHub
}

func (s memStorage) GetBlob(_ context.Context, sha string, r *contract.ByteRange) (io.ReadCloser, error) {
	data := s.h.pieces[sha]
	if r != nil {
		data = data[r.Offset:]
	}
	var end error = io.EOF
	if s.h.after >= 0 {
		if s.h.after < len(data) {
			data, end = data[:s.h.after], routerDown()
		}
		s.h.after -= len(data)
	}
	s.h.sent += len(data)
	return io.NopCloser(io.MultiReader(bytes.NewReader(data), errReader{end})), nil
}

// fetch downloads en as the file name, whose pieces can be in the file from.
func fetch(ctx context.Context, e *engine, en *contract.Entry, name, from string, mtimeMs int64, check func(localStat) error) error {
	_, err := e.downloadParts(ctx, &dlJob{it: applyItem{path: name, entry: en}, name: name, from: from}, mtimeMs, check)
	return err
}

func anyStat(localStat) error { return nil }

// What came of a piece before the line was cut is not asked for again, and it counts only by the hash of the whole piece.
func TestACutPieceGoesOnInsideItself(t *testing.T) {
	for _, what := range []string{"as it was", "a round that gave way in between", "with other bytes in it", "shorter by now", "gone", "a new version of the file"} {
		t.Run(what, func(t *testing.T) {
			h := &memHub{}
			text := noise(1, 10_000)
			en := h.entry("f.bin", text, 4000)
			e, root := alone(t, memStorage{h: h})
			part := filepath.Join(root, partName("dev_alone", "f.bin"))
			h.after = 7000
			if err := fetch(context.Background(), e, en, "f.bin", "", 0, anyStat); err == nil {
				t.Fatal("the line was cut and the file came")
			}
			if got, err := os.ReadFile(part); err != nil || !bytes.Equal(got, text[:7000]) {
				t.Fatalf("%d bytes of 7000 stayed (%v)", len(got), err)
			}
			h.sent, h.after = 0, -1
			want := 3000
			var err error
			switch what {
			case "a round that gave way in between":
				ctx, end := context.WithCancel(context.Background())
				end()
				if err := fetch(ctx, e, en, "f.bin", "", 0, anyStat); !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case "with other bytes in it":
				bad := bytes.Clone(text[:7000])
				bad[5000]++
				err, want = os.WriteFile(part, bad, 0o644), 3000+4000 // the rest of the piece, then all of it, and the last one
			case "shorter by now":
				err, want = os.Truncate(part, 6000), 4000
			case "gone":
				err, want = os.Remove(part), 10_000
			case "a new version of the file":
				text = noise(2, 10_000)
				en, want = h.entry("f.bin", text, 4000), 10_000
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := fetch(context.Background(), e, en, "f.bin", "", 0, anyStat); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(filepath.Join(root, "f.bin")); err != nil || !bytes.Equal(got, text) {
				t.Fatalf("the file is not whole (%v)", err)
			}
			if h.sent != want {
				t.Errorf("%d bytes came after the cut, want %d", h.sent, want)
			}
		})
	}
}

// After an error of the disk the system can show bytes that the disk never took. Nothing of such a try is used again.
func TestWhatADiskDidNotTakeIsNotUsed(t *testing.T) {
	for err, want := range map[error]bool{
		&os.PathError{Op: "sync", Path: "f", Err: syscall.EIO}: true, &os.PathError{Op: "close", Path: "f", Err: syscall.EIO}: true,
		&os.PathError{Op: "write", Path: "f", Err: syscall.ENOSPC}: true, routerDown(): false, context.Canceled: false, context.DeadlineExceeded: false,
		&os.PathError{Op: "write", Path: "f", Err: errInUse}: false, errLocalChanged: false,
	} {
		if fromDisk(err) != want {
			t.Errorf("fromDisk(%v) is %v", err, !want)
		}
	}
	h := &memHub{}
	text := noise(3, 10_000)
	en := h.entry("f.bin", text, 1000)
	e, root := alone(t, memStorage{h: h})
	plain, n := downloadWriter, 0
	t.Cleanup(func() { downloadWriter = plain })
	downloadWriter = func(w io.Writer) io.Writer {
		return writerFunc(func(b []byte) (int, error) {
			if n++; n == 8 {
				return 0, &os.PathError{Op: "write", Path: "f", Err: syscall.EIO}
			}
			return w.Write(b)
		})
	}
	if err := fetch(context.Background(), e, en, "f.bin", "", 0, anyStat); !errors.Is(err, syscall.EIO) {
		t.Fatalf("a write that failed: %v", err)
	}
	if es, err := os.ReadDir(root); err != nil || len(es) != 0 {
		t.Fatalf("left after an error of the disk: %v (%v)", es, err)
	}
	h.sent = 0
	if err := fetch(context.Background(), e, en, "f.bin", "", 0, anyStat); err != nil || h.sent != len(text) {
		t.Errorf("%d bytes of %d came after an error of the disk (%v)", h.sent, len(text), err)
	}
}

// Everything came, and a program has the place at the last look. The temp file has the file's own old time by then, and a scan removes
// what nobody wrote to for downloadPartKeepS: its time is the present again.
func TestAPartOfAnOldFileIsNotOld(t *testing.T) {
	h := &memHub{}
	en := h.entry("f.bin", noise(4, 10_000), 1000)
	e, root := alone(t, memStorage{h: h})
	err := fetch(context.Background(), e, en, "f.bin", "", time.Now().Add(-10*24*time.Hour).UnixMilli(), func(localStat) error { return errInUse })
	st, serr := os.Stat(filepath.Join(root, partName("dev_alone", "f.bin")))
	if !errors.Is(err, errInUse) || serr != nil || time.Since(st.ModTime()).Abs() > time.Hour {
		t.Fatalf("after a look that failed with %v: %v (%v)", err, st, serr)
	}
}

// Pieces that are taken from this disk count as progress: a server gives up on files that show none (handoffSyncStallMs).
func TestPiecesFromTheDiskAreProgress(t *testing.T) {
	h := &memHub{}
	text := noise(5, 10_000)
	en := h.entry("f.bin", text, 1000)
	e, root := alone(t, memStorage{h: h})
	if err := os.WriteFile(filepath.Join(root, "f.bin"), text, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fetch(context.Background(), e, en, "f.bin", "", 0, anyStat); err != nil || h.sent != 0 || e.downloaded.Load() != int64(len(text)) {
		t.Errorf("%d bytes came over the line and %d count (%v)", h.sent, e.downloaded.Load(), err)
	}
}

// A program writes the pieces of the old file again and again, now with the bytes of the new version and now with others. The hash of a
// piece is that of the bytes that are written, not of an earlier look at them: what gets the name is the new version, or the try fails.
func TestAProgramFlipsThePiecesOfTheOldFile(t *testing.T) {
	const size, pieces = 64 << 10, 12
	h := &memHub{}
	text, other := noise(6, size*pieces), noise(7, size*pieces)
	en := h.entry("f.bin", text, size)
	e, root := alone(t, memStorage{h: h})
	p := filepath.Join(root, "f.bin")
	stop, over := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		for r := rand.New(rand.NewPCG(1, 1)); ; {
			select {
			case <-stop:
				return
			default:
			}
			f, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				continue
			}
			for range 40 {
				at := r.IntN(pieces) * size
				_, _ = f.WriteAt(other[at:at+size], int64(at))
				_, _ = f.WriteAt(text[at:at+size], int64(at))
			}
			f.Close()
		}
	}()
	defer func() { close(stop); <-over }()
	good := 0
	for i := range 400 {
		_ = os.WriteFile(p, text, 0o644)
		name := fmt.Sprintf("g%d.bin", i)
		if fetch(context.Background(), e, en, name, "f.bin", 0, anyStat) != nil {
			continue
		}
		good++
		if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || !bytes.Equal(got, text) {
			t.Fatalf("try %d ended well, and the file is another one (%v)", i, err)
		}
		_ = os.Remove(filepath.Join(root, name))
	}
	if taken := int(e.downloaded.Load()) - h.sent; good < 200 || taken < 200*size {
		t.Errorf("%d of 400 ended well with %d bytes of the old file: the test tries too little", good, taken)
	}
}

// used is how many bytes the files in root have.
func used(root string) (n int64) {
	_ = filepath.Walk(root, func(_ string, st os.FileInfo, err error) error {
		if err == nil && st.Mode().IsRegular() {
			n += st.Size()
		}
		return nil
	})
	return n
}

// A folder that fits on a server when its first copy begins fits also after that one was cut: what came has its room already.
func TestACutFirstCopyStillFitsOnAServer(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]int
		room  int64
		cut   int64
	}{
		"one big file":                   {map[string]int{"big.bin": 24 << 20}, 61 << 20, 12 << 20},
		"one is here, one is on its way": {map[string]int{"a.bin": 20 << 20, "b.bin": 19 << 20}, 100 << 20, 30 << 20},
	} {
		t.Run(name, func(t *testing.T) {
			shortOpTimeout(t, 300*time.Millisecond)
			plain := diskFree
			diskFree = func(l *localFS) (int64, error) { return tc.room - used(l.root), nil }
			t.Cleanup(func() { diskFree = plain })
			c := newCluster(t)
			files := map[string]string{}
			for p, size := range tc.files {
				files[p] = string(noise(uint64(size), size))
			}
			c.device("Alpha", contract.DeviceLaptop, withFiles(files)).flush()
			l := newLine(t, c, 0)
			l.stays = true
			l.cutAfter(tc.cut)
			b := c.device("Gpu", contract.DeviceMachine, overLine(l))
			if used(b.root) < tc.cut/2 {
				t.Fatalf("only %d bytes came before the cut", used(b.root))
			}
			l.mend()
			var err error
			for range 6 {
				if _, err = b.s.Apply(testCtx(t), testNS); err == nil {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if err != nil {
				t.Fatalf("the first copy does not go on: %v", err)
			}
			for p, text := range files {
				b.mustRead(p, text)
			}
		})
	}
}

// What a cut download left of a file goes with that file: checkpoints that come and go under new names do not fill the disk.
func TestNothingStaysOfAFileThatIsGone(t *testing.T) {
	const size = 12 << 20
	shortOpTimeout(t, 200*time.Millisecond)
	c := newCluster(t)
	l := newLine(t, c, 0)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop, overLine(l))
	for i, how := range []string{"deleted", "deleted while Beta was off", "renamed", "its folder deleted"} {
		p := fmt.Sprintf("run/s%d/step-%d.bin", i, i)
		a.write(p, string(noise(uint64(i), size)))
		a.flush()
		l.mu.Lock()
		l.stays = true
		l.mu.Unlock()
		l.cutAfter(size * 3 / 4)
		_, _ = b.s.Apply(testCtx(t), testNS)
		if n := used(b.abs("run")); n < size/4 {
			t.Fatalf("%s: only %d bytes came before the cut", how, n)
		}
		switch how {
		case "deleted":
			a.remove(p)
		case "deleted while Beta was off":
			b.stop()
			a.remove(p)
		case "renamed":
			if err := os.Rename(a.abs(p), a.abs(p+".old")); err != nil {
				t.Fatal(err)
			}
		case "its folder deleted":
			a.remove(filepath.Dir(p))
		}
		a.flush()
		l.mend()
		if how == "deleted while Beta was off" {
			b.start()
		}
		eventually(t, time.Minute, "Beta", func() bool { _, err := b.s.Apply(testCtx(t), testNS); return err == nil })
		want := int64(0)
		if how == "renamed" {
			want = size
			a.remove(p + ".old")
		}
		if got := used(b.abs("run")); got != want {
			t.Errorf("%s: %d bytes are here, want %d: %v", how, got, want, b.names(filepath.Dir(p)))
		}
		a.flush()
		b.apply()
	}
}
