package leases

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// logBuf is a log destination a test can read while the manager writes to it.
type logBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// has reports whether a JSON log line has this msg and sessionId.
func (b *logBuf) has(msg, sid string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, line := range strings.Split(b.buf.String(), "\n") {
		var r struct {
			Msg       string `json:"msg"`
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal([]byte(line), &r) == nil && r.Msg == msg && r.SessionID == sid {
			return true
		}
	}
	return false
}

// TestLossIsLoggedBeforeItsChange: a lost lease, like a self-fenced one, is in the log before the change that stops
// the session, so a log read once the agent stopped shows how the lease ended (chaos P2). A release is no loss.
func TestLossIsLoggedBeforeItsChange(t *testing.T) {
	logs := &logBuf{}
	m := New(Config{Router: testrouter.New(), Clock: fakes.NewClock(t0), Logger: slog.New(slog.NewJSONHandler(logs, nil)),
		Mono: func() time.Duration { return 0 }})
	seen := map[contract.LeaseChangeKind]bool{}
	m.Watch(func(c contract.LeaseChange) {
		switch c.Kind {
		case contract.LeaseChangeLost:
			seen[c.Kind] = logs.has("lease lost", c.SessionID)
		case contract.LeaseChangeFenced:
			seen[c.Kind] = logs.has("lease self-fenced", c.SessionID)
		}
	})
	for _, sid := range []string{"lost", "fenced"} {
		if !m.Grant(lease(sid, 3)) {
			t.Fatalf("grant %s refused", sid)
		}
	}
	if !m.Lost("lost", 3) {
		t.Fatal("Lost refused a held lease")
	}
	if !m.Fence("fenced") {
		t.Fatal("Fence refused a held lease")
	}
	if !seen[contract.LeaseChangeLost] || !seen[contract.LeaseChangeFenced] {
		t.Fatalf("not in the log when its change fired: %v", seen)
	}
	m.Released("fenced", 3)
	if logs.has("lease lost", "fenced") {
		t.Fatal("a release was logged as a loss")
	}
}
