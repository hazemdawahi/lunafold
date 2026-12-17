package agentstate_test

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// rebuild replaces d's syncer with one over st built with the overrides.
func (d *device) rebuild(t *testing.T, role contract.DeviceKind, st contract.Storage, ov contract.Overrides) {
	t.Helper()
	router := fakes.NewRouter()
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: d.id, DeviceName: d.name, Kind: role})
	s, err := agentstate.NewSync(contract.AgentDeps{Storage: st, Router: router, Clock: d.w.clock, Leases: d.leases,
		Events: d.w.events, Tokenizer: d.tok, Adapter: d.a, Role: role, StateDir: d.state, Overrides: ov})
	if err != nil {
		t.Fatal(err)
	}
	d.s = s
}

// pullCounter counts the change feed reads.
type pullCounter struct {
	contract.Storage
	mu    sync.Mutex
	pulls int
}

func (p *pullCounter) Changes(ctx context.Context, ns string, since int64, o contract.ChangesOptions) (contract.ChangesPage, error) {
	page, err := p.Storage.Changes(ctx, ns, since, o)
	p.mu.Lock()
	p.pulls++
	p.mu.Unlock()
	return page, err
}

func (p *pullCounter) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pulls
}

// blobGate holds each blob read until want reads are in flight at once (or 200 ms passed) and
// records the most reads in flight.
type blobGate struct {
	contract.Storage
	want     int
	all      chan struct{}
	mu       sync.Mutex
	inFlight int
	peak     int
}

func (g *blobGate) GetBlob(ctx context.Context, sha256 string, r *contract.ByteRange) (io.ReadCloser, error) {
	g.mu.Lock()
	g.inFlight++
	if g.inFlight > g.peak {
		g.peak = g.inFlight
		if g.peak == g.want {
			close(g.all)
		}
	}
	g.mu.Unlock()
	select {
	case <-g.all:
	case <-time.After(200 * time.Millisecond):
	}
	g.mu.Lock()
	g.inFlight--
	g.mu.Unlock()
	return g.Storage.GetBlob(ctx, sha256, r)
}

// TestAgentStateUsesOverrides: AgentDeps.Overrides set the transcript debounce (background loop
// and the handoff wait) and the number of parallel blob downloads (config.md §1).
func TestAgentStateUsesOverrides(t *testing.T) {
	fifty := int64(50)
	debounce := contract.Overrides{TranscriptSyncDebounceMs: &fifty}
	const step, steps = 50 * time.Millisecond, 19 // 950 ms in all: short of the default 1000 ms

	t.Run("the loop uploads after 50 ms", func(t *testing.T) {
		w := newWorld()
		lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
		lap.rebuild(t, contract.DeviceLaptop, lap.blobs, debounce)
		w.storage.SetSessionLease(sid, 1, laptopID, "", "")
		lap.leases.Grant(sid, 1)
		lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "hi"))
		ctx, cancel := context.WithCancel(context.Background())
		if err := lap.s.Start(ctx, lap.a, lap.tok, lap.leases, w.events); err != nil {
			t.Fatal(err)
		}
		defer func() { cancel(); <-lap.s.Stopped() }()
		uploaded := func(wait time.Duration) bool {
			for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
				if _, ok := w.stored(t, transcriptLP); ok {
					return true
				}
			}
			return false
		}
		for i := 0; i < steps && !uploaded(200*time.Millisecond); i++ {
			w.clock.Advance(step)
		}
		if !uploaded(5 * time.Second) {
			t.Fatalf("transcript not uploaded after %v", w.clock.Now().Sub(t0))
		}
	})

	t.Run("a handoff wait pulls again after 50 ms", func(t *testing.T) {
		w := newWorld()
		mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
		pulls := &pullCounter{Storage: mac.blobs}
		mac.rebuild(t, contract.DeviceMachine, pulls, debounce)
		w.storage.SetSessionLease(sid, 1, laptopID, "", "")
		mac.leases.Grant(sid, 2)
		target := w.storage.Head(ns) + 1
		done := make(chan error, 1)
		go func() {
			done <- mac.s.PrepareSession(context.Background(), sid, 2, contract.ResumeFrom{AgentSeq: target}, false)
		}()
		// what it waits for lands after its first pull, with no sync.head hint to wake it
		for end := time.Now().Add(10 * time.Second); pulls.count() == 0; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("PrepareSession did not pull")
			}
		}
		line := prompt(t, "u1", mac.space, 1, "hi")
		w.commitAs(t, laptopID, "MacBook", 1, mac.logical(t, line))
		w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
		var err error
		returned := false
		for i := 0; i < steps && !returned; i++ {
			w.clock.Advance(step)
			select {
			case err = <-done:
				returned = true
			case <-time.After(200 * time.Millisecond):
			}
		}
		if !returned {
			select {
			case err = <-done:
			case <-time.After(5 * time.Second):
				t.Fatalf("PrepareSession still waiting after %v", w.clock.Now().Sub(t0))
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := mac.readTranscript(t); got != line {
			t.Fatalf("machine transcript = %q", got)
		}
	})

	t.Run("downloads run uploadConcurrency at a time", func(t *testing.T) {
		three := int64(3)
		w := newWorld()
		mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
		gate := &blobGate{Storage: mac.blobs, want: 3, all: make(chan struct{})}
		mac.rebuild(t, contract.DeviceMachine, gate, contract.Overrides{UploadConcurrency: &three})
		w.storage.SetSessionLease(sid, 1, laptopID, "", "")
		var device string
		for i := range 5 {
			device += prompt(t, "u"+string(rune('1'+i)), mac.space, i, strings.Repeat("y", 1000))
		}
		var chunks []contract.Chunk
		for _, part := range strings.SplitAfter(mac.logical(t, device), "\n") {
			if part != "" {
				chunks = append(chunks, contract.Chunk{SHA256: w.storage.AddBlob([]byte(part)), Size: int64(len(part))})
			}
		}
		logical := mac.logical(t, device)
		auto := true
		if _, err := w.storage.As(laptopID, "MacBook").Commit(context.Background(), ns, contract.CommitRequest{
			IdempotencyKey: contract.NewULID(w.clock.Now()), Epochs: map[string]int64{sid: 1},
			Options: &contract.CommitOptions{AutoParents: &auto},
			Changes: []contract.Change{contract.PutFile(transcriptLP, contract.BaseAbsent(), chunks,
				contract.CRC32Hex(crc(logical)), w.clock.Now().UnixMilli(), false)}}); err != nil {
			t.Fatal(err)
		}
		mac.run(t)
		if gate.peak != 3 {
			t.Fatalf("%d of %d chunk reads in flight at most, want 3", gate.peak, len(chunks))
		}
		if got := mac.readTranscript(t); got != device {
			t.Fatalf("machine transcript = %q", got)
		}
	})
}
