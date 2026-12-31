package sync

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// slowLine is a line between a device and the router that counts every byte, has a speed that all connections share, and can be
// cut. The blobs of its device (overLine) go through the real HTTPStorage over real connections; the rest of the device's
// requests is small and stays in memory.
type slowLine struct {
	t  testing.TB
	to string // the router's address

	mu     gosync.Mutex
	rate   int64 // bytes a second down; 0: as fast as it goes
	free   time.Time
	down   int64
	cutAt  int64 // once so many bytes came down, every connection is cut; 0: never
	cuts   int
	stays  bool // a cut is for good
	closed bool // nothing passes
	conns  map[net.Conn]bool
	server net.Listener
	hub    *fakes.Storage
	clock  contract.Clock    // of the storage; nil: the system's
	silent map[net.Conn]bool // nothing passes them any more, and nobody says so
}

// newLine is a line to the router of c.
func newLine(t testing.TB, c *cluster, rate int64) *slowLine {
	t.Helper()
	l := &slowLine{t: t, rate: rate, conns: map[net.Conn]bool{}, hub: c.base}
	srv := httptest.NewServer(http.HandlerFunc(l.answer))
	l.to = srv.Listener.Addr().String()
	var err error
	if l.server, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.server.Accept()
			if err != nil {
				return
			}
			go l.pass(c)
		}
	}()
	t.Cleanup(func() { l.server.Close(); l.cut(); srv.Close() })
	return l
}

// overLine gives the device a storage whose blobs come over the line.
func overLine(l *slowLine) deviceOption { return func(c *deviceConfig) { c.line = l } }

// answer is the router's part for blobs (files-api.md §5).
func (l *slowLine) answer(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		data, ok := l.hub.Blob(path.Base(r.URL.Path))
		if !ok {
			writeErrBody(w, http.StatusNotFound, contract.CodeNotFound, false, 0, nil)
			return
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data)) // ranges too
		return
	}
	var req contract.BlobBatchGetRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	m, body, used := contract.BlobBatchManifest{}, [][]byte(nil), manifestFrameBytes
	for _, h := range req.SHA256s {
		data, ok := l.hub.Blob(h)
		if !ok {
			continue
		}
		if used += int64(len(data)) + manifestItemBytes(int64(len(data))); used > contract.BlobBatchMaxBytes && len(body) > 0 {
			break
		}
		m.Items, body = append(m.Items, contract.BlobBatchItem{SHA256: h, Size: int64(len(data))}), append(body, data)
	}
	head, _ := contract.Marshal(m)
	_ = binary.Write(w, binary.BigEndian, uint32(len(head)))
	_, _ = w.Write(head)
	for _, data := range body {
		_, _ = w.Write(data)
	}
}

// pass carries one connection. Its buffers are small, so that what counts as passed has arrived but for a little.
func (l *slowLine) pass(client net.Conn) {
	l.mu.Lock()
	closed := l.closed
	l.mu.Unlock()
	if closed {
		client.Close()
		return
	}
	hub, err := net.Dial("tcp", l.to)
	if err != nil {
		client.Close()
		return
	}
	_ = client.(*net.TCPConn).SetWriteBuffer(32 << 10)
	_ = hub.(*net.TCPConn).SetReadBuffer(32 << 10)
	l.mu.Lock()
	l.conns[client], l.conns[hub] = true, true
	l.mu.Unlock()
	defer func() {
		client.Close()
		hub.Close()
		l.mu.Lock()
		delete(l.conns, client)
		delete(l.conns, hub)
		l.mu.Unlock()
	}()
	go func() {
		_, _ = io.Copy(hub, client)
		hub.Close()
	}()
	buf := make([]byte, 16<<10)
	for {
		n, err := hub.Read(buf)
		if n > 0 {
			l.take(n)
			l.mu.Lock()
			silent := l.silent[client]
			if silent {
				l.down -= int64(n)
			}
			l.mu.Unlock()
			if silent {
				_, _ = io.Copy(io.Discard, client)
				return
			}
			if _, werr := client.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// take waits until the line has carried n more bytes, and cuts it when it is time.
func (l *slowLine) take(n int) {
	l.mu.Lock()
	l.down += int64(n)
	cut := l.cutAt > 0 && l.down >= l.cutAt
	if cut {
		l.cutAt = 0
	}
	var wait time.Duration
	if l.rate > 0 {
		if now := time.Now(); l.free.Before(now) {
			l.free = now
		}
		l.free = l.free.Add(time.Duration(int64(n) * int64(time.Second) / l.rate))
		wait = time.Until(l.free)
	}
	l.mu.Unlock()
	if cut {
		l.cut()
	}
	time.Sleep(wait)
}

// cut ends every connection at once.
func (l *slowLine) cut() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cuts++
	l.closed = l.stays
	for c := range l.conns {
		_ = c.(*net.TCPConn).SetLinger(0)
		c.Close()
	}
}

// silence stops every connection of now without a word.
func (l *slowLine) silence() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cuts++
	l.silent = map[net.Conn]bool{}
	for c := range l.conns {
		l.silent[c] = true
	}
}

// mend has the line pass everything again.
func (l *slowLine) mend() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stays, l.closed = false, false
}

// cutAfter cuts the line once n more bytes came down.
func (l *slowLine) cutAfter(n int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cutAt = l.down + n
}

// bytes is what came down so far, headers too.
func (l *slowLine) bytes() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.down
}

// of is st with its blobs over the line.
func (l *slowLine) of(st *testStorage) contract.Storage {
	h, err := newHTTPStorage(StorageOptions{BaseURL: "http://" + l.server.Addr().String(), UserAgent: "lunafold/0.0.0-test", Clock: l.clock,
		HTTPClient: &http.Client{Transport: &http.Transport{}}, Token: func(context.Context) (string, error) { return "lfd_fake_test_token", nil }})
	if err != nil {
		l.t.Fatal(err)
	}
	return &lineStorage{testStorage: st, http: h}
}

type lineStorage struct {
	*testStorage
	http *HTTPStorage
}

func (s *lineStorage) GetBlob(ctx context.Context, sha string, r *contract.ByteRange) (io.ReadCloser, error) {
	return s.http.GetBlob(ctx, sha, r)
}

func (s *lineStorage) BatchGet(ctx context.Context, hashes []string, fn func(string, []byte) error) ([]string, error) {
	return s.http.BatchGet(ctx, hashes, fn)
}
