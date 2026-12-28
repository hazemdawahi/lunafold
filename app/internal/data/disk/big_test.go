package disk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/data"
)

// sparse makes a file of size bytes with real pieces of 4 MiB at these numbers, and holes between them.
func (d *device) sparse(p string, size int64, pieces ...int64) contract.DataSet {
	d.t.Helper()
	f, err := os.Create(d.abs(p))
	must(d.t, err)
	must(d.t, f.Truncate(size))
	for _, n := range pieces {
		_, err := f.WriteAt(noise(uint64(n), 4*mib), n*4*mib)
		must(d.t, err)
	}
	must(d.t, f.Close())
	d.touch(p)
	return d.settle(p, 1)
}

// 40 GB with three real pieces take no more room here than there, nobody asks for the holes, and a cut after each piece and a
// new process change nothing. With the real flushes.
func TestFortyGigabytes(t *testing.T) {
	notOnPC(t, "holes, so this would write all of it")
	fast := flush
	flush = flushDisk
	defer func() { flush = fast }()
	const size = 40 << 30
	src := newDevice(t, "lap-a", laptop, 0)
	set := src.sparse("train.bin", size, 0, 5000, 10239)
	if st, err := lstat(src.abs("train.bin")); err != nil || st.took > 20*mib {
		t.Skip("this disk has no holes")
	}
	d := newDevice(t, "mac-b", machine, 0)
	var came []int64
	for {
		some, err := d.pull(src, set, 1)
		if came = append(came, some...); err == nil {
			break
		} else if !errors.Is(err, errCut) {
			t.Fatal(err)
		}
		d.kill()
		d.start()
	}
	if !slices.Equal(came, []int64{0, 5000, 10239}) {
		t.Errorf("came %v", came)
	}
	must(t, d.s.Place(ctx, set))
	st, err := lstat(d.abs("train.bin"))
	if err != nil || st.size != size || st.took > 20*mib {
		t.Errorf("%d bytes take %d, %v", st.size, st.took, err)
	}
	if f, _, err := d.s.Keep(ctx, spaceID, "train.bin"); err != nil || f.ContentID() != d.content(set) {
		t.Errorf("the file has other bytes, %v", err)
	}
}

// content is the content id of the one file of a version.
func (d *device) content(set contract.DataSet) (id string) {
	must(d.t, d.s.ReadManifest(set, func(f contract.DataFile) error { id = f.ContentID(); return nil }))
	return id
}

// 2 GB go through a few megabytes of memory: a piece at a time.
func TestMemoryStaysSmall(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	pieces := []int64{}
	for n := int64(0); n < 512; n += 16 {
		pieces = append(pieces, n)
	}
	set := src.sparse("two.bin", 2<<30, pieces...)
	d := newDevice(t, "mac-b", machine, 0)
	runtime.GC()
	var before, now runtime.MemStats
	runtime.ReadMemStats(&before)
	most := uint64(0)
	d.s.before = func(string, string) error {
		runtime.ReadMemStats(&now)
		most = max(most, now.HeapInuse)
		return nil
	}
	began := time.Now()
	d.get(src, set)
	took := time.Since(began)
	if grew := int64(most) - int64(before.HeapInuse); grew > 32*mib {
		t.Errorf("the heap grew by %d MiB", grew/mib)
	} else {
		t.Logf("2 GiB with %d MiB of bytes in %v, the heap grew by %d MiB at most", len(pieces)*4, took.Round(time.Millisecond), grew/mib)
	}
}

const childDir = "LUNAFOLD_TEST_DISK_CHILD"

// A process that is killed for real, at any moment, leaves a version that goes on in the next one. The records are the real ones.
func TestAKilledProcess(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("m.bin", noise(1, 90*mib))
	set := src.settle("m.bin", 1)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	must(t, os.MkdirAll(filepath.Join(dir, "work", "proj"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "work", "proj", "README"), nil, 0o644))
	text, err := os.ReadFile(src.s.manifest(set.ManifestID))
	must(t, err)
	about, err := json.Marshal(set)
	must(t, errors.Join(err, os.WriteFile(filepath.Join(dir, "manifest"), text, 0o644), os.WriteFile(filepath.Join(dir, "set"), about, 0o644)))
	kills, killed, begun := 0, false, filepath.Join(dir, "begun")
	for ended := false; !ended; {
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), childDir+"="+dir)
		var out bytes.Buffer
		c.Stdout, c.Stderr = &out, &out
		must(t, c.Start())
		done := make(chan error, 1)
		go func() { done <- c.Wait() }()
		if kills < 15 {
			for !exists(begun) && len(done) == 0 {
				time.Sleep(time.Millisecond)
			}
			time.Sleep(time.Duration(rand.IntN(60)) * time.Millisecond)
			killed = c.Process.Kill() == nil
			kills++
		}
		err := <-done
		_ = os.Remove(begun)
		if ended = err == nil; !ended && !strings.Contains(err.Error(), "killed") && (runtime.GOOS != "windows" || !killed || out.Len() > 0) {
			t.Fatalf("%v: %s", err, out.String())
		}
	}
	got, err := os.ReadFile(filepath.Join(dir, "work", "proj", "m.bin"))
	if err != nil || !bytes.Equal(got, noise(1, 90*mib)) {
		t.Errorf("the file has other bytes, %v", err)
	}
	came, err := os.ReadFile(filepath.Join(dir, "came"))
	must(t, err)
	if n := bytes.Count(came, []byte("\n")); n < 23 || n > 23+15*4 { // a batch is two pieces, and two can be on their way
		t.Errorf("%d pieces came for 23", n)
	} else {
		t.Logf("%d pieces came for 23, over %d kills", n, kills)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "work", ".lunafold-data", "mac-b", "partial", "*")); len(left) != 0 {
		t.Errorf("%v stay", left)
	}
}

// beKilled is the other process of TestAKilledProcess: it brings the version and places it.
func beKilled(dir string) error {
	var set contract.DataSet
	about, err := os.ReadFile(filepath.Join(dir, "set"))
	if err == nil {
		err = json.Unmarshal(about, &set)
	}
	text, terr := os.ReadFile(filepath.Join(dir, "manifest"))
	self := func() string { return "mac-b" }
	nobody := func(context.Context, string) ([]contract.DataOpen, error) { return nil, nil }
	rec, rerr := data.Open(data.Options{StateDir: filepath.Join(dir, "state"), Self: self, Role: machine, Use: nobody})
	if err := errors.Join(err, terr, rerr); err != nil {
		return err
	}
	var runs func(string, string) bool
	if onPC {
		runs = func(string, string) bool { return false }
	}
	s, err := openWith(ctx, Options{StateDir: filepath.Join(dir, "state"), Role: machine, Self: self, DeviceName: self, Runs: runs,
		Kind: func(string) contract.DeviceKind { return laptop },
		Spaces: func() []contract.LocalSpace {
			return []contract.LocalSpace{{SpaceID: spaceID, Path: filepath.Join(dir, "work", "proj")}}
		},
		Retention: func() time.Duration { return day }, Records: rec, Use: nobody, Clock: contract.SystemClock,
		Disk: func(string) (int64, int64, error) { return 900 << 30, 1 << 40, nil }}, func(s *Store) { s.batchBytes = 8 * mib })
	if err != nil {
		return err
	}
	if _, ok := rec.Here(spaceID, set.Path); ok {
		return s.Close()
	}
	came, err := os.OpenFile(filepath.Join(dir, "came"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_ = os.WriteFile(filepath.Join(dir, "begun"), nil, 0o644)
	bytes90 := noise(1, 90*mib)
	k, err := s.Sink(ctx, contract.DataTransfer{Set: set})
	if err == nil && k.NeedsManifest() {
		err = k.TakeManifest(ctx, bytes.NewReader(text))
	}
	for err == nil {
		var at int64
		var pieces []contract.Chunk
		if at, pieces, err = k.Next(ctx); len(pieces) == 0 {
			break
		}
		for i := range pieces {
			off := (at + int64(i)) * 4 * mib
			fmt.Fprintln(came, at+int64(i))
			err = errors.Join(err, k.Take(ctx, bytes90[off:min(off+4*mib, 90*mib)]))
		}
	}
	if err == nil {
		err = k.Finish(ctx)
	}
	if err == nil {
		err = errors.Join(k.Close(), s.Place(ctx, set), s.Close(), rec.Close())
	}
	return err
}

// BenchmarkTransfer is the disk side alone, from kept bytes to a placed version, with the real flushes: 1 GiB in one file, and
// 10,000 files of 4 KiB.
func BenchmarkTransfer(b *testing.B) {
	fast := flush
	flush = flushDisk
	defer func() { flush = fast }()
	for _, c := range []struct{ files, size int }{{1, 1 << 30}, {10000, 4096}} {
		b.Run(fmt.Sprintf("%dx%d", c.files, c.size), func(b *testing.B) {
			src := newDevice(b, "lap-a", laptop, 0)
			names := []string{}
			for i := range c.files {
				names = append(names, fmt.Sprintf("data/%05d", i))
				src.write(names[i], noise(uint64(i), c.size))
			}
			began := time.Now()
			set := src.settle("data", 1, names...)
			kept := time.Since(began)
			b.SetBytes(int64(c.files) * int64(c.size))
			b.ReportAllocs()
			for b.Loop() {
				d := newDevice(b, "mac-b", machine, 0)
				d.get(src, set)
			}
			b.ReportMetric(float64(c.files*c.size)/mib/kept.Seconds(), "keep-MB/s")
		})
	}
}
