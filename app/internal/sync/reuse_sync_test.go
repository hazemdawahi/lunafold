package sync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Getting a file of several pieces (state.md §5.5).

// parts are the temp files that cut downloads left in the folder rel of d.
func (d *device) parts(rel string) (out []string) {
	for _, n := range d.names(rel) {
		if isPart(n) {
			out = append(out, filepath.Join(d.abs(rel), n))
		}
	}
	return out
}

// cutLine is a hub with the file big.bin of size bytes, and a device that asked for it and whose line was cut once half of it had come.
func cutLine(t *testing.T, size int) (c *cluster, l *slowLine, a, b *device, data []byte) {
	t.Helper()
	shortOpTimeout(t, 300*time.Millisecond) // how long a try waits for a line that is gone
	c = newCluster(t)
	l = newLine(t, c, 0)
	a = c.device("Alpha", contract.DeviceLaptop)
	b = c.device("Beta", contract.DeviceLaptop, overLine(l))
	data = noise(7, size)
	a.write("big.bin", string(data))
	a.flush()
	l.stays = true
	l.cutAfter(int64(size) / 2)
	if _, err := b.s.Apply(testCtx(t), testNS); err == nil {
		t.Fatal("the line was cut and the file came")
	}
	return c, l, a, b, data
}

func TestACutDownloadGoesOnAfterARestart(t *testing.T) {
	const size = 24 << 20
	c, l, a, b, data := cutLine(t, size)
	if p := b.parts(""); len(p) != 1 {
		t.Fatalf("temp files after the cut: %v", p)
	}
	b.stop()
	if b.exists("big.bin") {
		t.Fatal("a part of a file has the file's name")
	}
	// The file changes at the router meanwhile: its first piece, and it is a little shorter.
	data = data[:len(data)-5000]
	data[17]++
	a.write("big.bin", string(data))
	a.flush()
	before := l.bytes()
	l.mend()
	b.start()
	b.apply()
	b.wholeSoon(t, time.Minute, "big.bin", data)
	// Half of it was here. One piece was cut, the first one is another one now, and so is the last one.
	if got := l.bytes() - before; got > size/2+2*piece+slack {
		t.Errorf("%d bytes came down after the cut", got)
	}
	if p := b.parts(""); len(p) != 0 {
		t.Errorf("temp files are left: %v", p)
	}
	b.flush()
	if en := c.mustEntry("big.bin"); en.ContentID != digestBytes(data).ContentID {
		t.Error("the router has another file now")
	}
}

// A round that gives way to a person's command, or a stop, can end a download before it looked at the first piece of what a cut one left. All of that stays.
func TestATryThatEndsAtOnceKeepsWhatCame(t *testing.T) {
	text := noise(5, 10_000)
	en := &contract.Entry{Path: "f.bin", Kind: contract.EntryFile, Size: int64(len(text))}
	hub := map[string][]byte{}
	for off := 0; off < len(text); off += 1000 {
		sha := contract.SHA256Hex(text[off : off+1000])
		hub[sha] = text[off : off+1000]
		en.Chunks = append(en.Chunks, contract.Chunk{SHA256: sha, Size: 1000})
	}
	come := 5 // so many pieces, then the line is cut
	e, root := alone(t, blobs{get: func(_ context.Context, sha string) (io.ReadCloser, error) {
		if come == 0 {
			return nil, routerDown()
		}
		come--
		return io.NopCloser(bytes.NewReader(hub[sha])), nil
	}})
	try := func(ctx context.Context) error {
		_, err := e.downloadParts(ctx, &dlJob{it: applyItem{path: "f.bin", entry: en}, name: "f.bin"}, 0, func(localStat) error { return nil })
		return err
	}
	part := filepath.Join(root, partName("dev_alone", "f.bin"))
	ended, end := context.WithCancel(context.Background())
	end()
	if err := try(ended); !errors.Is(err, context.Canceled) {
		t.Fatalf("a try that is over already: %v", err)
	}
	if _, err := os.Lstat(part); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a temp file stays with nothing in it (%v)", err)
	}
	if err := try(context.Background()); err == nil {
		t.Fatal("the line was cut and the file came")
	}
	for range 2 {
		if err := try(ended); !errors.Is(err, context.Canceled) {
			t.Fatalf("a try that is over already: %v", err)
		}
		if got, err := os.ReadFile(part); err != nil || !bytes.Equal(got, text[:5000]) {
			t.Fatalf("of the 5000 bytes that came, %d are left (%v)", len(got), err)
		}
	}
	come = 5 // the rest, and not one more
	if err := try(context.Background()); err != nil {
		t.Fatalf("it began anew: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "f.bin")); err != nil || !bytes.Equal(got, text) {
		t.Fatalf("the file is not whole (%v)", err)
	}
	if _, err := os.Lstat(part); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the temp file is left (%v)", err)
	}
}

// What a cut download left counts only by its hashes, whatever happened to it meanwhile.
func TestWhatACutDownloadLeftIsChecked(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("somebody's text"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(p string) error{
		"other bytes in it": func(p string) error {
			f, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				return err
			}
			_, err = f.WriteAt([]byte("other bytes"), piece/2)
			return errors.Join(err, f.Close())
		},
		"longer than the file": func(p string) error { return os.WriteFile(p, noise(9, 30<<20), 0o644) },
		"empty":                func(p string) error { return os.Truncate(p, 0) },
		"a second name for another file": func(p string) error {
			return errors.Join(os.Remove(p), os.Link(outside, p))
		},
		"a link to another file": func(p string) error {
			if err := os.Remove(p); err != nil {
				return err
			}
			if err := os.Symlink(outside, p); err != nil {
				return os.WriteFile(p, nil, 0o644) // a PC where this user may make none
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, l, _, b, data := cutLine(t, 24<<20)
			p := b.parts("")
			if len(p) != 1 {
				t.Fatalf("temp files after the cut: %v", p)
			}
			b.stop()
			if err := change(p[0]); err != nil {
				t.Fatal(err)
			}
			l.mend()
			b.start()
			b.apply()
			b.wholeSoon(t, time.Minute, "big.bin", data)
			if got, err := os.ReadFile(outside); err != nil || string(got) != "somebody's text" {
				t.Fatalf("the file outside says %q now (%v)", got, err)
			}
			if p := b.parts(""); len(p) != 0 {
				t.Errorf("temp files are left: %v", p)
			}
		})
	}
}

// A scan leaves what a cut download left alone for downloadPartKeepS, whichever process wrote it, and removes it then. It never syncs.
func TestAScanRemovesAnOldPart(t *testing.T) {
	c := newCluster(t)
	root := t.TempDir()
	young, old := partName("dev_alpha", "young.bin"), partName("dev_other", "old.bin")
	keep := contract.DownloadPartKeepS * time.Second
	for n, age := range map[string]time.Duration{young: keep - time.Hour, old: keep + time.Hour} {
		at := time.Now().Add(-age)
		if err := errors.Join(os.WriteFile(filepath.Join(root, n), []byte("a piece"), 0o644), os.Chtimes(filepath.Join(root, n), at, at)); err != nil {
			t.Fatal(err)
		}
	}
	d := c.device("Alpha", contract.DeviceLaptop, withRoot(root), withFiles(map[string]string{"keep.txt": "k"}))
	d.flush()
	if !d.exists(young) || d.exists(old) {
		t.Fatalf("after the scan: %v", d.names(""))
	}
	if got := c.remotePaths(""); len(got) != 1 || got[0] != "keep.txt" {
		t.Fatalf("the router has %v", got)
	}
}

// A full disk gets the room back at once.
func TestAFullDiskKeepsNoPart(t *testing.T) {
	var room atomic.Int64
	free, writer := diskFree, downloadWriter
	t.Cleanup(func() { diskFree, downloadWriter = free, writer }) // after the devices stopped
	room.Store(1 << 40)
	diskFree = func(*localFS) (int64, error) { return room.Load(), nil }
	downloadWriter = func(w io.Writer) io.Writer { return &roomFor{w, room.Load()} }
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	old := noise(3, 20<<20)
	a.write("big.bin", string(old))
	a.flush()
	b.apply()
	room.Store(10 << 20)
	data := append(noise(4, 5<<20), old[5<<20:]...)
	a.write("big.bin", string(data))
	a.flush()
	if _, err := b.s.Apply(testCtx(t), testNS); !contract.IsCode(err, contract.CodeInsufficientStorage) {
		t.Fatalf("Apply on a full disk: %v", err)
	}
	if p := b.parts(""); len(p) != 0 {
		t.Fatalf("temp files on a full disk: %v", p)
	}
	b.mustRead("big.bin", string(old))
	room.Store(1 << 40)
	b.rescan()
	b.wholeSoon(t, time.Minute, "big.bin", data)
}

// Of a group of small files that was cut, what had come whole is here and is not fetched again.
func TestACutGroupKeepsWhatCameWhole(t *testing.T) {
	c := newCluster(t)
	files := map[string]string{}
	for i := range 200 {
		files[fmt.Sprintf("src/f%03d.bin", i)] = string(noise(uint64(i), 32<<10))
	}
	a := c.device("Alpha", contract.DeviceLaptop)
	l := newLine(t, c, 0)
	b := c.device("Beta", contract.DeviceLaptop, overLine(l))
	for p, text := range files {
		a.write(p, text)
	}
	a.flush()
	const total = 200 * 32 << 10
	l.cutAfter(total / 2)
	_, _ = b.s.Apply(testCtx(t), testNS)
	here := 0
	for p := range files {
		if b.exists(p) {
			here++
		}
	}
	if here < 80 {
		t.Errorf("%d files are here after half of the bytes", here)
	}
	eventually(t, time.Minute, "every file", func() bool {
		_, err := b.s.Apply(testCtx(t), testNS)
		return err == nil
	})
	for p, text := range files {
		b.mustRead(p, text)
	}
	if got := l.bytes(); got > total+slack {
		t.Errorf("%d bytes came down for %d bytes of files", got, total)
	}
}

// trickle is the body of a router that sends a byte now and then, for ever.
type trickle struct{ ctx context.Context }

func (r trickle) Read(p []byte) (int, error) {
	select {
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	case <-time.After(5 * time.Millisecond):
		p[0] = 'x'
		return 1, nil
	}
}

func (trickle) Close() error { return nil }

// blobs is a storage that answers GetBlob only.
type blobs struct {
	contract.Storage
	get func(ctx context.Context, sha string) (io.ReadCloser, error)
}

func (s blobs) GetBlob(ctx context.Context, sha string, r *contract.ByteRange) (io.ReadCloser, error) {
	rc, err := s.get(ctx, sha)
	if err == nil && r != nil {
		if _, err = io.CopyN(io.Discard, rc, r.Offset); err != nil {
			return nil, err
		}
	}
	return rc, err
}

func TestARequestThatTricklesEnds(t *testing.T) {
	was := downloadMax
	downloadMax = 200 * time.Millisecond
	t.Cleanup(func() { downloadMax = was })
	st := blobs{get: func(ctx context.Context, _ string) (io.ReadCloser, error) { return trickle{ctx}, nil }}
	began := time.Now()
	err := copyChunks(context.Background(), st, io.Discard, []contract.Chunk{{SHA256: strings.Repeat("a", 64), Size: 1 << 20}}, func(int64) {})
	if !errors.Is(err, context.DeadlineExceeded) || !endsRound(err) || time.Since(began) > 20*time.Second {
		t.Fatalf("after %v: %v", time.Since(began), err)
	}
}

// A database is fetched beside its place, under another name. It takes its pieces from the one that is there, and goes on after a cut.
func TestADatabaseTakesItsPiecesToo(t *testing.T) {
	c := newCluster(t)
	l := newLine(t, c, 0)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop, overLine(l))
	data := append([]byte(dbText("1")), noise(6, 40<<20)...)
	a.write("app.db", string(data))
	a.flush()
	b.apply()
	before := l.bytes()
	for i := range 4 { // in the pieces 3 to 6 of 11
		data[int64(i+3)*piece+99]++
	}
	a.write("app.db", string(data))
	a.flush()
	l.cutAfter(2*piece + piece/2)
	_, _ = b.s.Apply(testCtx(t), testNS)
	eventually(t, time.Minute, "the database", func() bool {
		_, err := b.s.Apply(testCtx(t), testNS)
		return err == nil
	})
	b.wholeSoon(t, time.Minute, "app.db", data)
	if got := l.bytes() - before; got > 5*piece+slack {
		t.Errorf("%d bytes came down for four changed pieces and one cut", got)
	}
	if p := b.parts(""); len(p) != 0 {
		t.Errorf("temp files are left: %v", p)
	}
}

// alone is an engine that only writes files, into a folder of the test.
func alone(t *testing.T, st contract.Storage) (*engine, string) {
	t.Helper()
	root := t.TempDir()
	l, err := openRoot(root, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	s := &Syncer{}
	s.id.deviceID = "dev_alone"
	s.deps.Storage = st
	return &engine{s: s, ns: testNS, fs: l, log: slog.New(slog.DiscardHandler)}, root
}

// Two devices that have one folder, as on a shared disk, fetch the same file at the same time, each its own version. Neither writes
// into the file of the other one, so what gets the name is whole.
func TestTwoDevicesInOneFolder(t *testing.T) {
	texts := [][]byte{noise(1, 10_000), noise(2, 10_000)}
	hub := map[string][]byte{}
	entry := func(text []byte) *contract.Entry {
		en := &contract.Entry{Path: "f.bin", Kind: contract.EntryFile, Size: int64(len(text))}
		for off := 0; off < len(text); off += 1000 {
			sha := contract.SHA256Hex(text[off : off+1000])
			hub[sha] = text[off : off+1000]
			en.Chunks = append(en.Chunks, contract.Chunk{SHA256: sha, Size: 1000})
		}
		return en
	}
	first, second := entry(texts[0]), entry(texts[1])
	get := func(_ context.Context, sha string) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(hub[sha])), nil
	}
	e, root := alone(t, blobs{get: get})
	in := false
	other := &Syncer{} // the second device begins and ends while the first one is in the middle
	other.id.deviceID = "dev_other"
	other.deps.Storage = blobs{get: get}
	e.s.deps.Storage = blobs{get: func(ctx context.Context, sha string) (io.ReadCloser, error) {
		if sha == first.Chunks[5].SHA256 && !in {
			in = true
			o := &engine{s: other, ns: testNS, fs: e.fs, log: e.log}
			if _, err := o.downloadParts(ctx, &dlJob{it: applyItem{path: "f.bin", entry: second}, name: "f.bin"}, 0, func(localStat) error { return nil }); err != nil {
				t.Error(err)
			}
			if got, err := os.ReadFile(filepath.Join(root, "f.bin")); err != nil || !bytes.Equal(got, texts[1]) {
				t.Errorf("the second device's file is not whole (%v)", err)
			}
		}
		return get(ctx, sha)
	}}
	seen := func(localStat) error { // right before the name goes over, the other one's file is still whole
		if got, err := os.ReadFile(filepath.Join(root, "f.bin")); err != nil || !bytes.Equal(got, texts[1]) {
			t.Errorf("the first device wrote into the second one's file (%v)", err)
		}
		return nil
	}
	if _, err := e.downloadParts(context.Background(), &dlJob{it: applyItem{path: "f.bin", entry: first}, name: "f.bin"}, 0, seen); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "f.bin")); err != nil || !in || !bytes.Equal(got, texts[0]) {
		t.Fatalf("the file is not whole (%v)", err)
	}
}

// changedText is another version of old, as people and programs make them.
func changedText(r *rand.Rand, old []byte) []byte {
	b := bytes.Clone(old)
	some := func(most int) []byte { return noise(r.Uint64(), r.IntN(most)) }
	at := func() int { return r.IntN(len(b) + 1) }
	for range 1 + r.IntN(3) {
		switch r.IntN(6) {
		case 0:
			b = append(b, some(3000)...) // a log
		case 1:
			b = b[:at()]
		case 2:
			if i := at(); i < len(b) {
				b[i]++
			}
		case 3:
			i := at()
			b = append(append(bytes.Clone(b[:i]), some(300)...), b[i:]...)
		case 4:
			b = some(20_000)
		case 5:
			copy(b[at():], some(5000))
		}
	}
	return b
}

// Any old file, any new one, and at each step something that goes wrong, while a program writes the old one. A download that
// ends well has made exactly the new file; one that fails has touched nothing; and what is here is not fetched.
func TestReuseRandom(t *testing.T) {
	plain := downloadWriter
	t.Cleanup(func() { downloadWriter = plain })
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 1))
	hub := map[string][]byte{}
	var fetched int64
	fault := 0 // of a request or a write; 0: none
	e, root := alone(t, blobs{get: func(_ context.Context, sha string) (io.ReadCloser, error) {
		data := bytes.Clone(hub[sha])
		var end error = io.EOF
		switch fault {
		case 1:
			return nil, contract.NewError(contract.CodeUnavailable, "the line is cut")
		case 2:
			data, end = data[:r.IntN(len(data))], contract.NewError(contract.CodeUnavailable, "the line is cut")
		case 3:
			data[r.IntN(len(data))]++
		case 4:
			return nil, contract.NewError(contract.CodeNotFound, "no such blob")
		}
		fetched += int64(len(data))
		return &verifyingReader{rc: io.NopCloser(io.MultiReader(bytes.NewReader(data), errReader{end})), h: sha256.New(), want: sha}, nil
	}})
	p := filepath.Join(root, "f.bin")
	tmp := filepath.Join(root, partName("dev_alone", "f.bin"))
	old := noise(1, 9000)
	if err := os.WriteFile(p, old, 0o644); err != nil {
		t.Fatal(err)
	}
	good, bad := 0, 0
	partExec := false // of the temp file that is there
	for round := range 1500 {
		text := changedText(r, old)
		if len(text) == 0 {
			text = []byte("x")
		}
		size := 1 + r.IntN(2000) // of a piece
		var chunks []contract.Chunk
		have, lacks := map[string]int64{}, int64(0) // what the disk has, by place
		note := func(b []byte) {
			for off := 0; off+size <= len(b); off += size {
				have[fmt.Sprint(off, contract.SHA256Hex(b[off:off+size]))] = 1
			}
		}
		note(old)
		if left, err := os.ReadFile(tmp); err == nil {
			note(left)
		}
		for off := 0; off < len(text); off += size {
			b := text[off:min(off+size, len(text))]
			sha := contract.SHA256Hex(b)
			hub[sha] = b
			chunks = append(chunks, contract.Chunk{SHA256: sha, Size: int64(len(b))})
			if have[fmt.Sprint(off, sha)] == 0 {
				lacks += int64(len(b))
			}
		}
		exec := r.IntN(4) == 0 && !e.fs.windows
		en := &contract.Entry{Path: "f.bin", Kind: contract.EntryFile, Size: int64(len(text)), Chunks: chunks, Exec: exec}
		if fault = 0; r.IntN(2) == 0 {
			fault = 1 + r.IntN(7)
		}
		wrote, step, at := 0, 0, r.IntN(len(text)+1)
		downloadWriter = func(w io.Writer) io.Writer {
			return writerFunc(func(b []byte) (int, error) {
				if step++; fault == 7 && step == 2 { // the program saves in place, shorter or longer, while we read
					old = changedText(r, old)
					at := time.Now().Add(time.Duration(round) * time.Second) // two saves within one tick of the disk's clock look the same
					if err := errors.Join(os.WriteFile(p, old, 0o644), os.Chtimes(p, at, at)); err != nil {
						t.Fatal(err)
					}
				}
				if wrote += len(b); wrote > at && (fault == 5 || fault == 6) {
					n, _ := w.Write(b[:r.IntN(len(b))])
					return n, map[int]error{5: syscall.ENOSPC, 6: syscall.EIO}[fault]
				}
				return w.Write(b)
			})
		}
		before, err := e.fs.lstat("f.bin")
		if err != nil {
			t.Fatal(err)
		}
		_, partErr := os.Lstat(tmp)
		fetched = 0
		_, err = e.downloadParts(context.Background(), &dlJob{it: applyItem{path: "f.bin", entry: en}, name: "f.bin"}, 0, func(cur localStat) error {
			if !cur.sameFile(before) {
				return errLocalChanged
			}
			return nil
		})
		got, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if err == nil {
			good++
			if !bytes.Equal(got, text) {
				t.Fatalf("round %d: %d bytes are here, and they are not the %d of the new version (fault %d)", round, len(got), len(text), fault)
			}
			if fault != 7 && (partErr != nil || partExec == exec) && fetched > lacks {
				t.Fatalf("round %d: %d bytes were fetched and %d were missing", round, fetched, lacks)
			}
			old = text
			if err := os.Chmod(p, 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(tmp); err == nil {
				t.Fatalf("round %d: the temp file is there too", round)
			}
			continue
		}
		bad++
		partExec = exec
		if fault == 0 {
			t.Fatalf("round %d: nothing went wrong, and yet: %v", round, err)
		}
		if !bytes.Equal(got, old) {
			t.Fatalf("round %d: the download failed (%v), and the file here is another one", round, err)
		}
		if _, err := os.Lstat(tmp); err == nil && (fault == 5 || fault == 6) {
			t.Fatalf("round %d: a disk that is full, or that did not take a write, still has the temp file", round)
		}
	}
	if good < 300 || bad < 200 {
		t.Fatalf("%d downloads ended well and %d did not: the test tries too little", good, bad)
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// Two computers and a line that is cut again and again, while a program on one of them writes the same big file: in the end
// both have the same files, and every text that a program had finished is in one of them. Only a text that was on Beta when
// the program there saved over it is an earlier version, as after any save.
func TestReuseRandomOnTwoComputers(t *testing.T) {
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 2))
	c := newCluster(t)
	l := newLine(t, c, 0)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop, overLine(l))
	text := noise(seed, 13<<20)
	a.write("run/log.bin", string(text))
	a.flush()
	b.apply()
	for round := range 8 {
		text = bytes.Clone(text)
		switch r.IntN(4) {
		case 0:
			text = append(text, noise(r.Uint64(), r.IntN(6<<20))...)
		case 1:
			text = text[:len(text)/2+r.IntN(len(text)/2)]
		case 2:
			text[r.IntN(len(text))]++
		case 3:
			copy(text[r.IntN(len(text)):], noise(r.Uint64(), 1<<20))
		}
		a.write("run/log.bin", string(text))
		a.flush()
		for range r.IntN(4) {
			l.cutAfter(int64(1 + r.IntN(6<<20)))
			_, _ = b.s.Apply(testCtx(t), testNS)
			if r.IntN(3) == 0 {
				b.restart()
			}
		}
		own, savedOver := []byte(nil), false
		if r.IntN(2) == 0 { // the program on Beta saves its own version
			there, _ := b.read("run/log.bin")
			savedOver = there == string(text)
			own = append(noise(r.Uint64(), 5<<20), text[:1000]...)
			b.write("run/log.bin", string(own))
		}
		l.cutAfter(1 << 40)
		eventually(t, time.Minute, "Beta to have everything", func() bool {
			_, err := b.s.Flush(testCtx(t), testNS)
			return err == nil
		})
		a.apply()
		b.apply()
		found := map[string]bool{}
		for _, n := range a.names("run") {
			if IsTemp(n) {
				continue
			}
			x, _ := a.read("run/" + n)
			y, ok := b.read("run/" + n)
			if !ok || x != y {
				t.Fatalf("round %d: run/%s is not the same on both computers", round, n)
			}
			if served := c.remoteContent("run/" + n); served != x {
				t.Fatalf("round %d: the router has another run/%s", round, n)
			}
			found[contract.SHA256Hex([]byte(x))] = true
		}
		if !savedOver && !found[contract.SHA256Hex(text)] || own != nil && !found[contract.SHA256Hex(own)] {
			t.Fatalf("round %d: a text is gone (saved over: %v); here are %v", round, savedOver, a.names("run"))
		}
		now, _ := a.read("run/log.bin")
		text = []byte(now)
	}
}
