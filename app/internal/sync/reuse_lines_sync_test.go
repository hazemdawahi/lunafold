package sync

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Bad lines (state.md §5.5, files-api.md §1). Line and clock are faster than the ones that a case names, so that it takes seconds.

// fastClock runs times as fast as the real one.
type fastClock struct {
	began time.Time
	times time.Duration
}

func (c fastClock) Now() time.Time { return c.began.Add(time.Since(c.began) * c.times) }
func (c fastClock) NewTimer(d time.Duration) contract.Timer {
	return contract.SystemClock.NewTimer(d / c.times)
}
func (c fastClock) NewTicker(d time.Duration) contract.Ticker {
	return contract.SystemClock.NewTicker(max(d/c.times, time.Millisecond))
}

// badLine gives a device the line l with a clock that runs times as fast. Every so often the line is cut, and the device socket with it.
// It is back 2 s later, or 30 s when nobody said that it was cut (silent).
func badLine(t *testing.T, l *slowLine, times, every time.Duration, silent bool) deviceOption {
	clock := fastClock{time.Now(), times}
	l.clock = clock
	var dev atomic.Pointer[device]
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(every / times):
			}
			d := dev.Load()
			if d == nil {
				continue
			}
			back := 2 * time.Second
			if silent {
				back = 30 * time.Second
				l.silence()
			} else {
				l.cut()
			}
			d.router.SetState(contract.ConnDisconnected)
			time.Sleep(back / times)
			d.router.SetState(contract.ConnReady)
		}
	}()
	return func(c *deviceConfig) {
		c.line, c.clock = l, clock
		c.storage = func(d *device, s contract.Storage) contract.Storage { dev.Store(d); return s }
	}
}

// A line that is cut long before one piece came gets there all the same: what came of a piece stays, and the next request asks for the rest.
func TestALineThatIsCutAgainAndAgainGetsThere(t *testing.T) {
	const times = 20
	shortOpTimeout(t, 2*time.Minute/times)
	for _, tc := range []struct {
		name   string
		rate   int64
		every  time.Duration
		silent bool
		n      int
		size   int
		most   float64 // so often may the files come down
	}{
		{"four files of 20 MB, 300 KB a second, cut every 30 s", 300_000, 30 * time.Second, false, 4, 20_000_000, 1.2},
		{"four files of 20 MB, 300 KB a second, silent every 60 s", 300_000, 60 * time.Second, true, 4, 20_000_000, 1.2},
		{"a file of 12 MB, 50 KB a second, cut every 30 s", 50_000, 30 * time.Second, false, 1, 12_000_000, 1.2},
		{"twenty files of 900 KB, 50 KB a second, cut every 30 s", 50_000, 30 * time.Second, false, 20, 900_000, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t)
			files := map[string]string{}
			for i := range tc.n {
				files[fmt.Sprintf("d%d/f%02d.bin", i%3, i)] = string(noise(uint64(i), tc.size))
			}
			total := int64(tc.n * tc.size)
			c.device("Alpha", contract.DeviceLaptop, withFiles(files)).flush()
			l := newLine(t, c, tc.rate*times)
			began := time.Now()
			b := c.device("Beta", contract.DeviceLaptop, badLine(t, l, times, tc.every, tc.silent))
			whole := func() (n int) {
				for p, want := range files {
					if got, err := os.ReadFile(b.abs(p)); err == nil && string(got) == want {
						n++
					}
				}
				return n
			}
			for end := began.Add(5*time.Duration(total/(tc.rate*times))*time.Second + 20*time.Second); whole() < tc.n && time.Now().Before(end); {
				time.Sleep(200 * time.Millisecond)
			}
			n, came, took := whole(), l.bytes(), time.Since(began)
			t.Logf("%d of %d files are here; %.2f times their bytes came down in %v of the real line (%v at best), %d cuts", n, tc.n,
				float64(came)/float64(total), (times * took).Round(time.Second), time.Duration(total/tc.rate)*time.Second, l.cuts)
			if n < tc.n || float64(came) > tc.most*float64(total) {
				t.Errorf("not all is here, or it came too often")
			}
		})
	}
}

// Every piece of the file is another one now, and a cut download of the version before left more than the line brings between two cuts.
func TestANewVersionComesOverALineThatIsCutAgainAndAgain(t *testing.T) {
	const times, size = 20, 24 << 20
	_, l, a, b, _ := cutLine(t, size)
	b.stop()
	data := noise(8, 12<<20)
	a.write("big.bin", string(data))
	a.flush()
	l.mend()
	l.mu.Lock()
	l.rate, l.down = 75_000*times, 0
	l.mu.Unlock()
	shortOpTimeout(t, 2*time.Minute/times)
	badLine(t, l, times, 30*time.Second, false)(&b.cfg)
	b.start()
	b.wholeSoon(t, time.Minute, "big.bin", data)
	if got := l.bytes(); got > int64(len(data))*12/10 {
		t.Errorf("%d bytes came down for %d", got, len(data))
	}
}

// upLine is a line up whose speed all connections share.
type upLine struct {
	mu   gosync.Mutex
	rate int64
	free time.Time
	up   int64
}

func (l *upLine) take(n int) {
	l.mu.Lock()
	l.up += int64(n)
	if now := time.Now(); l.free.Before(now) {
		l.free = now
	}
	l.free = l.free.Add(time.Duration(int64(n) * int64(time.Second) / l.rate))
	wait := time.Until(l.free)
	l.mu.Unlock()
	time.Sleep(wait)
}

func (l *upLine) pass(c net.Conn, to string) {
	defer c.Close()
	_ = c.(*net.TCPConn).SetReadBuffer(32 << 10)
	hub, err := net.Dial("tcp", to)
	if err != nil {
		return
	}
	defer hub.Close()
	go func() { _, _ = io.Copy(c, hub); c.Close() }()
	buf := make([]byte, 8<<10)
	for {
		n, err := c.Read(buf)
		if n > 0 {
			l.take(n)
			if _, werr := hub.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// Four pieces go up side by side over one slow line, and each goes up once (D-1514). The clock is 10 times as fast, the buffers of the
// system are as they are.
func TestPiecesSideBySideGoUpOnceOnASlowLine(t *testing.T) {
	const times, n = 10, 4
	for _, rate := range []int64{60_000, 100_000} {
		t.Run(fmt.Sprintf("%d KB a second", rate/1000), func(t *testing.T) {
			t.Parallel()
			var whole atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if n, err := io.Copy(io.Discard, r.Body); err == nil && n == r.ContentLength {
					whole.Add(1)
				}
				w.WriteHeader(http.StatusCreated)
			}))
			t.Cleanup(srv.Close)
			l := &upLine{rate: rate * times}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { ln.Close() })
			go func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					go l.pass(c, srv.Listener.Addr().String())
				}
			}()
			s, err := newHTTPStorage(StorageOptions{BaseURL: "http://" + ln.Addr().String(), UserAgent: "lunafold/0.0.0-test", Clock: fastClock{time.Now(), times},
				HTTPClient: &http.Client{Transport: &http.Transport{}}, Token: func(context.Context) (string, error) { return "lfd_fake_test_token", nil }})
			if err != nil {
				t.Fatal(err)
			}
			var bs []contract.BlobSource
			for i := range n {
				data := noise(uint64(i), int(piece))
				bs = append(bs, contract.BlobSource{SHA256: contract.SHA256Hex(data), Size: piece, Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }})
			}
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Duration(n*piece/l.rate)*time.Second)
			defer cancel()
			began := time.Now()
			err = s.PutBlobs(withRetryLimit(ctx, 2*time.Minute), bs)
			l.mu.Lock()
			up := l.up
			l.mu.Unlock()
			t.Logf("%.2f times the bytes went up in %v of the real line, %d pieces are whole at the hub (%v)", float64(up)/float64(n*piece), (times * time.Since(began)).Round(time.Second), whole.Load(), err)
			if err != nil || up > n*piece*11/10 {
				t.Errorf("%d bytes went up for %d (%v)", up, n*piece, err)
			}
		})
	}
}
