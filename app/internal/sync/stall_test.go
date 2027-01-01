package sync

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// stallLimit is the production limit (offlineAfterMs).
const stallLimit = contract.OfflineAfterMs * time.Millisecond

// advanceUntil moves the fake clock forward in steps of `step` until done fires (or fails the test).
func advanceUntil[T any](t *testing.T, clock *fakes.Clock, step time.Duration, done <-chan T) T {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case v := <-done:
			return v
		case <-time.After(20 * time.Millisecond):
			if time.Now().After(deadline) {
				t.Fatal("the call never returned: a silent connection holds it")
			}
			clock.Advance(step)
		}
	}
}

// A router that takes the request and then says nothing (a half-open path: no FIN, no RST) must
// not hold the call forever: the attempt is abandoned after offlineAfterMs without progress and
// retried, and the retry gets the answer.
func TestStorageAbandonsASilentRequestAndRetries(t *testing.T) {
	clock := fakes.NewClock(time.Unix(1700000000, 0))
	silent := make(chan struct{})
	s, stub := newStubStorage(t, StorageOptions{Clock: clock}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		if n == 1 {
			<-silent
			return
		}
		writeJSON(w, 200, contract.IndexPage{AsOfSeq: 7, Entries: []contract.Entry{}})
	})
	t.Cleanup(func() { close(silent) }) // before the server's Close, which waits for the handler
	done := make(chan error, 1)
	go func() {
		page, err := s.Index(context.Background(), "spc_A", contract.IndexOptions{})
		if err == nil && page.AsOfSeq != 7 {
			err = contract.Errorf(contract.CodeInternal, "asOfSeq %d", page.AsOfSeq)
		}
		done <- err
	}()
	for len(stub.Calls()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	// Less than the limit changes nothing.
	clock.Advance(stallLimit - time.Second)
	time.Sleep(50 * time.Millisecond)
	if n := len(stub.Calls()); n != 1 {
		t.Fatalf("%d calls before offlineAfterMs passed, want 1", n)
	}
	if err := advanceUntil(t, clock, time.Second, done); err != nil {
		t.Fatalf("Index: %v", err)
	}
	if n := len(stub.Calls()); n != 2 {
		t.Fatalf("%d calls, want the silent one and its retry", n)
	}
}

// A body that stops mid-way fails the read as unavailable after offlineAfterMs; time the caller
// spends between reads does not count.
func TestStorageAbandonsASilentResponseBody(t *testing.T) {
	clock := fakes.NewClock(time.Unix(1700000000, 0))
	silent := make(chan struct{})
	data := bytes.Repeat([]byte("lunafold"), 4096) // 32 KiB
	sha := contract.SHA256Hex(data)
	s, _ := newStubStorage(t, StorageOptions{Clock: clock}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", "32768")
		w.WriteHeader(200)
		_, _ = w.Write(data[:16384])
		w.(http.Flusher).Flush()
		<-silent
	})
	t.Cleanup(func() { close(silent) }) // before the server's Close, which waits for the handler
	rc, err := s.GetBlob(context.Background(), sha, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	got := make([]byte, 0, len(data))
	buf := make([]byte, 4096)
	for len(got) < 16384 {
		n, err := rc.Read(buf)
		if err != nil {
			t.Fatalf("read the first half: %v", err)
		}
		got = append(got, buf[:n]...)
	}
	// The caller pauses between reads: that is not a stall.
	clock.Advance(2 * stallLimit)
	time.Sleep(50 * time.Millisecond)
	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	go func() {
		n, err := rc.Read(buf)
		done <- result{n, err}
	}()
	r := advanceUntil(t, clock, time.Second, done)
	if r.n != 0 || !contract.IsCode(r.err, contract.CodeUnavailable) {
		t.Fatalf("read on a silent body = %d, %v; want 0, unavailable", r.n, r.err)
	}
}

// Progress keeps an attempt alive however long it takes: a body that arrives slowly is read whole.
func TestStorageKeepsAProgressingResponse(t *testing.T) {
	clock := fakes.NewClock(time.Unix(1700000000, 0))
	data := bytes.Repeat([]byte("progress"), 2048) // 16 KiB
	sha := contract.SHA256Hex(data)
	next := make(chan struct{})
	s, _ := newStubStorage(t, StorageOptions{Clock: clock}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		w.Header().Set("Content-Length", "16384")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		for i := 0; i < 4; i++ {
			<-next
			_, _ = w.Write(data[i*4096 : (i+1)*4096])
			w.(http.Flusher).Flush()
		}
	})
	rc, err := s.GetBlob(context.Background(), sha, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	done := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(rc)
		done <- b
	}()
	for i := 0; i < 4; i++ {
		// Each part comes just before the limit: never a stall.
		time.Sleep(20 * time.Millisecond)
		clock.Advance(stallLimit - time.Second)
		next <- struct{}{}
	}
	select {
	case b := <-done:
		if !bytes.Equal(b, data) {
			t.Fatalf("read %d bytes, want the whole %d", len(b), len(data))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the body was not read whole")
	}
}

// A device's default transport speaks HTTP/2 to the router's edge, and HTTP/2 keeps a connection
// whose request was cancelled (the reset stream only holds a slot until a PING ack). So an attempt
// abandoned on a silent connection must take that connection with it, or every retry goes back onto
// the same dead connection.
func TestStorageDropsTheConnectionOfAStalledRequest(t *testing.T) {
	clock := fakes.NewClock(time.Unix(1700000000, 0))
	var mu gosync.Mutex
	var protos []int
	srv := &httptest.Server{Listener: listenA1(t), EnableHTTP2: true, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		protos = append(protos, r.ProtoMajor)
		mu.Unlock()
		writeJSON(w, 200, contract.IndexPage{AsOfSeq: 7, Entries: []contract.Entry{}})
	})}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	proxy := startFreezableProxy(t, srv.Listener.Addr().String())
	s, err := newHTTPStorage(StorageOptions{BaseURL: "https://" + proxy.ln.Addr().String(), HTTPClient: srv.Client(), Clock: clock,
		Token:     func(context.Context) (string, error) { return "lfd_fake_test_token", nil },
		UserAgent: "lunafold/0.0.0-test (darwin; arm64; laptop)"})
	if err != nil {
		t.Fatal(err)
	}
	s.sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	if _, err := s.Index(context.Background(), "spc_A", contract.IndexOptions{}); err != nil {
		t.Fatalf("Index before the freeze: %v", err)
	}
	proxy.freeze() // the open connection goes silent both ways: no FIN, no RST
	done := make(chan error, 1)
	go func() {
		_, err := s.Index(context.Background(), "spc_A", contract.IndexOptions{})
		done <- err
	}()
	if err := advanceUntil(t, clock, time.Second, done); err != nil {
		t.Fatalf("Index after the freeze: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(protos) != 2 || protos[0] != 2 || protos[1] != 2 {
		t.Fatalf("request protocols %v, want the first and the retry over HTTP/2", protos)
	}
	if n := proxy.count(); n != 2 {
		t.Fatalf("%d connections, want the dead one and a new one", n)
	}
}

// freezableProxy forwards TCP to a target; freeze makes every open connection drop what it carries,
// both ways, without closing it (a half-open path), while new connections pass.
type freezableProxy struct {
	ln     net.Listener
	mu     gosync.Mutex
	conns  []net.Conn
	links  int
	frozen []chan struct{}
}

func startFreezableProxy(t *testing.T, target string) *freezableProxy {
	t.Helper()
	p := &freezableProxy{ln: listenA1(t)}
	go func() {
		for {
			c, err := p.ln.Accept()
			if err != nil {
				return
			}
			u, err := net.Dial("tcp", target)
			if err != nil {
				c.Close()
				continue
			}
			ice := make(chan struct{})
			p.mu.Lock()
			p.conns = append(p.conns, c, u)
			p.links++
			p.frozen = append(p.frozen, ice)
			p.mu.Unlock()
			go pipeUnlessFrozen(u, c, ice)
			go pipeUnlessFrozen(c, u, ice)
		}
	}()
	t.Cleanup(func() {
		p.ln.Close()
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, c := range p.conns {
			c.Close()
		}
	})
	return p
}

// pipeUnlessFrozen copies src to dst until ice is closed; from then on it drops the bytes and never
// passes a close on.
func pipeUnlessFrozen(dst, src net.Conn, ice chan struct{}) {
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		select {
		case <-ice:
			if err != nil {
				return
			}
			continue
		default:
		}
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			dst.Close()
			return
		}
	}
}

func (p *freezableProxy) freeze() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ice := range p.frozen {
		close(ice)
	}
	p.frozen = nil
}

func (p *freezableProxy) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.links
}

// On a slow line the last bytes of a request leave long after the system took them, and nothing tells how many still wait. The
// answer to a big body then comes later than offlineAfterMs, and the body is not sent a second time (D-1514). A small body gets
// hardly more time, and so does a big one once the device's socket found the line dead (D-1491).
func TestStorageWaitsLongerForTheAnswerToABigBody(t *testing.T) {
	for _, tc := range []struct {
		name     string
		size     int
		dead     string // when the device's socket finds the line dead
		requests int32
	}{
		{"a big body", 2 << 20, "", 1},
		{"a small body", 8 << 10, "", 2},
		{"a big body on a line that died", 2 << 20, "meanwhile", 2},
		{"a big body after the line was dead", 2 << 20, "before", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var n atomic.Int32
			var s *HTTPStorage
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if n.Add(1) > 1 {
					cancel() // a second request is all that the case wants to see
				}
				_, _ = io.Copy(io.Discard, r.Body)
				if tc.dead == "meanwhile" && n.Load() == 1 {
					time.Sleep(50 * time.Millisecond)
					s.LineDied()
					<-r.Context().Done() // no answer ever comes; with the extra time that is half a minute
				}
				time.Sleep(1200 * time.Millisecond) // the line still carries what the system took
				w.WriteHeader(http.StatusCreated)
			}))
			t.Cleanup(srv.Close)
			var err error
			if s, err = newHTTPStorage(StorageOptions{BaseURL: srv.URL, UserAgent: "lunafold/0.0.0-test", Token: func(context.Context) (string, error) { return "lfd_fake_test_token", nil }}); err != nil {
				t.Fatal(err)
			}
			s.stall = 500 * time.Millisecond
			if tc.dead == "before" {
				s.LineDied()
			}
			data, began := noise(5, tc.size), time.Now()
			err = s.PutBlobs(ctx, []contract.BlobSource{{SHA256: contract.SHA256Hex(data), Size: int64(len(data)),
				Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }}})
			if got := n.Load(); got != tc.requests || tc.requests == 1 && err != nil {
				t.Fatalf("%d requests, want %d (%v)", got, tc.requests, err)
			}
			if took := time.Since(began); tc.dead == "meanwhile" && took > 20*time.Second {
				t.Fatalf("the put on the dead line was given up after %s", took)
			}
		})
	}
}

// Two pieces share a slow line, and one is through long before the other. The other one keeps the time for two: it had half of the line until
// then (D-1514). Played with a hub that answers late and a clock that goes 50 times as fast.
func TestAPieceKeepsItsTimeWhenTheOtherIsThrough(t *testing.T) {
	const times = 50
	began := time.Now()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		after := 100 * time.Second * time.Duration(min(n.Add(1), 2)) // one piece alone has 150 s
		_, _ = io.Copy(io.Discard, r.Body)
		time.Sleep(time.Until(began.Add(after / times)))
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(srv.Close)
	s, err := newHTTPStorage(StorageOptions{BaseURL: srv.URL, UserAgent: "lunafold/0.0.0-test", Clock: fastClock{began, times},
		Token: func(context.Context) (string, error) { return "lfd_fake_test_token", nil }})
	if err != nil {
		t.Fatal(err)
	}
	var bs []contract.BlobSource
	for i := range 2 {
		data := noise(uint64(i), int(piece))
		bs = append(bs, contract.BlobSource{SHA256: contract.SHA256Hex(data), Size: piece, Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }})
	}
	if err := s.PutBlobs(t.Context(), bs); err != nil || n.Load() != 2 {
		t.Fatalf("%d requests for 2 pieces (%v)", n.Load(), err)
	}
}
