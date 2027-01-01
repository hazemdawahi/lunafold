package sync

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What comes over the line for a change, in bytes (state.md §5.5). Each case logs what it measured.

// noise is n bytes that no two seeds share.
func noise(seed uint64, n int) []byte {
	b := make([]byte, n)
	var key [32]byte
	key[0], key[1] = byte(seed), byte(seed>>8)
	_, _ = rand.NewChaCha8(key).Read(b)
	return b
}

const piece = int64(contract.WorkerChunkBytes)

// slack is what the headers of the requests take, and what the line had passed on when it was cut.
const slack = int64(256 << 10)

// wholeSoon waits until d has the file p with the content want, byte by byte.
func (d *device) wholeSoon(t *testing.T, within time.Duration, p string, want []byte) {
	t.Helper()
	eventually(t, within, p+" to be here whole", func() bool {
		if st, err := os.Lstat(d.abs(p)); err != nil || st.Size() != int64(len(want)) {
			return false
		}
		got, err := os.ReadFile(d.abs(p))
		return err == nil && bytes.Equal(got, want)
	})
}

func TestAChangeOfABigFileBringsOnlyItsPieces(t *testing.T) {
	for _, tc := range []struct {
		name   string
		size   int
		change func([]byte) []byte
	}{
		{"one byte changed in 200 MB", 200_000_000, func(b []byte) []byte { b[123_456_789]++; return b }},
		{"one line more at the end of a 50 MB log", 50_000_000, func(b []byte) []byte { return append(b, "one more line\n"...) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			l := newLine(t, c, 0)
			a := c.device("Alpha", contract.DeviceLaptop)
			b := c.device("Beta", contract.DeviceLaptop, overLine(l))
			data := noise(1, tc.size)
			a.write("run/big.bin", string(data))
			a.flush()
			b.apply()
			b.wholeSoon(t, time.Minute, "run/big.bin", data)
			before := l.bytes()
			data = tc.change(data)
			a.write("run/big.bin", string(data))
			a.flush()
			b.apply()
			b.wholeSoon(t, time.Minute, "run/big.bin", data)
			got := l.bytes() - before
			t.Logf("%s: %d bytes came down", tc.name, got)
			if got > piece+slack {
				t.Errorf("%d bytes came down for one changed piece", got)
			}
		})
	}
}

// The line is 20 times as fast as the one that the case names, and one operation gets a twentieth of its time: the same files
// arrive and the same requests end too early, in a twentieth of the time.
func TestAFirstCopyArrivesOverASlowLine(t *testing.T) {
	const faster = 20
	for _, rate := range []int64{100_000, 300_000} {
		t.Run(fmt.Sprintf("%d KB a second", rate/1000), func(t *testing.T) {
			shortOpTimeout(t, 2*time.Minute/faster)
			c := newCluster(t)
			files, total := map[string]string{}, int64(0)
			for i := range 2000 {
				data := noise(uint64(i), 16<<10)
				files[fmt.Sprintf("src/d%02d/f%04d.bin", i%20, i)] = string(data)
				total += int64(len(data))
			}
			a := c.device("Alpha", contract.DeviceLaptop, withFiles(files))
			a.flush()
			l := newLine(t, c, rate*faster)
			began := time.Now()
			b := c.device("Beta", contract.DeviceLaptop, overLine(l))
			t.Cleanup(func() {
				t.Logf("%d bytes came down for %d bytes of files, in %v (%v on the real line)", l.bytes(), total, time.Since(began).Round(time.Second), faster*time.Since(began).Round(time.Second))
			})
			eventually(t, time.Duration(3*total/(rate*faster))*time.Second, "every file", func() bool {
				time.Sleep(200 * time.Millisecond)
				for p, want := range files {
					if got, err := os.ReadFile(b.abs(p)); err != nil || string(got) != want {
						return false
					}
				}
				return true
			})
			if got := l.bytes(); got > total+total/10+slack {
				t.Errorf("%d bytes came down for %d bytes of files", got, total)
			}
		})
	}
}

func TestACutDownloadGoesOn(t *testing.T) {
	c := newCluster(t)
	l := newLine(t, c, 0)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop, overLine(l))
	data := noise(2, 300_000_000)
	a.write("model.bin", string(data))
	a.flush()
	l.cutAfter(int64(len(data)) / 2)
	_, err := b.s.Apply(testCtx(t), testNS)
	atCut := l.bytes()
	t.Logf("the first try: %v", err)
	eventually(t, time.Minute, "the file to be here", func() bool {
		_, _ = b.s.Apply(testCtx(t), testNS)
		return b.exists("model.bin")
	})
	b.wholeSoon(t, time.Minute, "model.bin", data)
	rest := int64(len(data)) - int64(len(data))/2
	t.Logf("%d bytes were missing at the cut, %d came down after it", rest, l.bytes()-atCut)
	if got := l.bytes(); l.cuts != 1 || got > int64(len(data))+piece+slack {
		t.Errorf("%d bytes came down for a file of %d that was cut once (%d cuts)", got, len(data), l.cuts)
	}
}
