package agentstate_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The last pass before a server powers off leaves nothing for the next one, which may never come.
func TestFlushAllSendsWhatTheLastPassSawAMomentAgo(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	box := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	w.storage.SetSessionLease(sid, 3, machineID, "", "")
	box.leases.Grant(sid, 3)
	box.writeTranscript(t, prompt(t, "u1", box.space, 1, "hello"))
	box.run(t)

	writeFile(t, filepath.Join(box.cfg, "projects", box.a.ProjectDirName(box.space), sid, "tool-results", "r1.txt"), "result")
	writeFile(t, filepath.Join(box.cfg, "agent-memory", "notes.md"), "remember this\n")
	paths := []string{"sessions/" + sid + "/dir/tool-results/r1.txt", "agent-memory/notes.md"}
	box.run(t)
	for _, p := range paths {
		if _, ok := w.stored(t, p); ok {
			t.Fatalf("%s is there after a pass that came a moment after the last one: this test shows nothing", p)
		}
	}
	if err := box.s.FlushAll(ctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if _, ok := w.stored(t, p); !ok {
			t.Errorf("%s was not sent", p)
		}
	}

	ended, cancel := context.WithCancel(ctx)
	cancel()
	if err := box.s.FlushAll(ended); err == nil {
		t.Error("no error at the end of its time")
	}
}

// stuckOnce is a storage whose first upload takes as long as whoever sends it lets it.
type stuckOnce struct {
	contract.Storage
	first sync.Once
	asked chan struct{}
}

func (s *stuckOnce) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	stuck := false
	s.first.Do(func() { stuck = true })
	if !stuck {
		return s.Storage.PutBlobs(ctx, blobs)
	}
	close(s.asked)
	<-ctx.Done()
	return ctx.Err()
}

// The last pass waits for no background pass that is stuck, and one that a session's flush cut says so: nobody may take it
// for everything.
func TestFlushAllAndTheOtherFlushes(t *testing.T) {
	ctx := context.Background()
	start := func(t *testing.T) (*world, *device, *stuckOnce) {
		w := newWorld()
		var hub *stuckOnce
		box := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app", func(d *contract.AgentDeps) {
			hub = &stuckOnce{Storage: d.Storage, asked: make(chan struct{})}
			d.Storage = hub
		})
		w.storage.SetSessionLease(sid, 3, machineID, "", "")
		box.leases.Grant(sid, 3)
		box.writeTranscript(t, prompt(t, "u1", box.space, 1, "hello"))
		return w, box, hub
	}
	stored := func(t *testing.T, w *world) {
		t.Helper()
		if _, ok := w.stored(t, "sessions/"+sid+"/transcript.jsonl"); !ok {
			t.Error("the conversation is not stored")
		}
	}
	t.Run("a background pass is stuck", func(t *testing.T) {
		w, box, hub := start(t)
		pass := make(chan error, 1)
		go func() { pass <- box.s.RunOnce(ctx) }()
		<-hub.asked
		soon(t, "FlushAll", func() error { return box.s.FlushAll(ctx) })
		must(t, <-pass)
		stored(t, w)
	})
	t.Run("a session's flush comes in between", func(t *testing.T) {
		w, box, hub := start(t)
		all := make(chan error, 1)
		go func() { all <- box.s.FlushAll(ctx) }()
		<-hub.asked
		soon(t, "FlushSession", func() error { _, err := box.s.FlushSession(ctx, sid, 3); return err })
		if err := <-all; err == nil {
			t.Error("a pass that was cut said that the router has everything")
		}
		must(t, box.s.FlushAll(ctx))
		stored(t, w)
	})
}
