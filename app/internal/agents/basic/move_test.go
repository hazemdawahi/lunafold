//go:build !windows

package basic_test

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/adaptertest"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// side is a device whose records go to the router's storage through the real agent state sync.
type side struct {
	*adaptertest.Device
	id     string
	leases *fakes.Leases
	sync   *agentstate.Sync
}

type world struct {
	storage *fakes.Storage
	events  *fakes.Events
	epoch   int64
	flushed contract.FlushResult
}

func (w *world) side(t *testing.T, id string) *side {
	t.Helper()
	s := &side{Device: device(t, "opencode"), id: id, leases: fakes.NewLeases(nil)}
	var err error
	s.sync, err = agentstate.NewSync(contract.AgentDeps{Storage: w.storage.As(id, id), Router: fakes.NewRouter(), Leases: s.leases, Events: w.events,
		Tokenizer: s.Tokens, Adapter: s.Adapter, Role: contract.DeviceLaptop, StateDir: s.Home + "/.lunafold/state"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// give makes to the holder of the session, as a handoff does: from uploads what it has, unless it is gone.
func (w *world) give(t *testing.T, sid string, from, to *side) {
	t.Helper()
	if from != nil {
		w.flush(t, sid, from)
		from.leases.Release(sid)
	}
	w.epoch++
	w.storage.SetSessionLease(sid, w.epoch, to.id, "", "")
	to.leases.Grant(sid, w.epoch)
	if err := to.sync.PrepareSession(t.Context(), sid, w.epoch, contract.ResumeFrom{AgentSeq: w.flushed.AgentSeq, Transcript: w.flushed.Transcript}, false); err != nil {
		t.Fatalf("PrepareSession on %s: %v", to.id, err)
	}
}

func (w *world) flush(t *testing.T, sid string, s *side) {
	t.Helper()
	var err error
	if w.flushed, err = s.sync.FlushSession(t.Context(), sid, w.epoch); err != nil {
		t.Fatalf("FlushSession on %s: %v", s.id, err)
	}
}

func (w *world) stored(t *testing.T, sid string) string {
	t.Helper()
	e, ok := w.storage.Entry(contract.AgentNamespace("opencode"), "sessions/"+sid+"/transcript.jsonl")
	if !ok {
		t.Fatal("the record is not in the storage")
	}
	var out []byte
	for _, c := range e.Chunks {
		blob, _ := w.storage.Blob(c.SHA256)
		out = append(out, blob...)
	}
	return string(out)
}

// §6.2, §6.4 with the agent state sync of state.md §13, as it is for Claude: a session goes to another device and comes
// back, and a reply that one of them kept for itself is not in the conversation, nor in the agent that goes on.
func TestMoveThroughTheStorage(t *testing.T) {
	w := &world{storage: fakes.NewStorage("router", "router", nil), events: fakes.NewEvents("router")}
	a, b := w.side(t, "dev_a"), w.side(t, "dev_b")
	a.Write("app.txt", "some text")
	one := a.Start()
	sid, _ := one.New()
	w.give(t, sid, nil, a)
	one.Say(sid, "the first prompt", "fake:read app.txt", "fake:echo it is in "+a.Cwd)
	w.flush(t, sid, a)
	text, events := w.stored(t, sid), len(w.events.Stored(sid))
	if strings.Contains(text, a.Home) || !strings.Contains(text, "app.txt") || events == 0 {
		t.Fatalf("stored with %d events: %s", events, text)
	}

	w.give(t, sid, a, b)
	if n := len(w.events.Stored(sid)); n != events {
		t.Errorf("the same record made %d new events on the other device", n-events)
	}
	// the first device still has its agent, which nobody told
	one.Say(sid, "a prompt that never left")
	one.Stop()
	two := b.Start()
	two.Resume(sid)
	two.Say(sid, "the second prompt")
	if _, last := heard(t, b.Device); !strings.HasPrefix(last, "HANDOVER") || !strings.Contains(last, "it is in "+b.Cwd) || strings.Contains(last, a.Home) {
		t.Errorf("the other device's agent got %.900q", last)
	}
	two.Stop()

	w.give(t, sid, b, a)
	three := a.Start()
	three.Resume(sid)
	three.Say(sid, "the third prompt")
	if got, last := heard(t, a.Device); len(got) != 1 || !strings.Contains(last, "since false") || !strings.Contains(last, "the second prompt") || strings.Contains(last, "never left") {
		t.Errorf("the agent went on with a conversation that is not the session's: %.900q", got)
	}
	three.Stop()

	w.give(t, sid, a, b)
	four := b.Start()
	four.Resume(sid)
	four.Say(sid, "the fourth prompt")
	if got, last := heard(t, b.Device); len(got) != 2 || !strings.Contains(last, "since true") || !strings.Contains(last, "the third prompt") || strings.Contains(last, "the first prompt") {
		t.Errorf("back on a device whose agent has the conversation it got %.900q", got)
	}
	four.Stop()
	w.flush(t, sid, b)

	var prompts []string
	for _, ev := range w.events.Stored(sid) {
		if ev.Type == contract.EventRetract {
			t.Errorf("events were taken back: %s", ev.Data)
		}
		for _, p := range []string{"the first", "the second", "the third", "the fourth", "a prompt that never left"} {
			if strings.Contains(string(ev.Data), "user_message_chunk") && strings.Contains(string(ev.Data), p) {
				prompts = append(prompts, p)
			}
		}
	}
	if !slices.Equal(prompts, []string{"the first", "the second", "the third", "the fourth"}) {
		t.Errorf("the timeline has the prompts %q", prompts)
	}
	files, _ := b.Adapter.Locate(t.Context(), sid)
	if raw, _ := os.ReadFile(files.Transcript); string(b.Logical(sid)) != w.stored(t, sid) || strings.Contains(string(raw), "@@LF_") {
		t.Error("the record on the device is not the stored one with its paths")
	}
}

// asked counts the reads and the writes of a device's storage.
type asked struct {
	*fakes.Storage
	n int
}

func (a *asked) Index(ctx context.Context, ns string, o contract.IndexOptions) (contract.IndexPage, error) {
	a.n++
	return a.Storage.Index(ctx, ns, o)
}

func (a *asked) Changes(ctx context.Context, ns string, since int64, o contract.ChangesOptions) (contract.ChangesPage, error) {
	a.n++
	return a.Storage.Changes(ctx, ns, since, o)
}

func (a *asked) Commit(ctx context.Context, ns string, r contract.CommitRequest) (contract.CommitResult, error) {
	a.n++
	return a.Storage.Commit(ctx, ns, r)
}

// agents.md §3.12: an agent without files of its own syncs its records and nothing else, and one that nobody uses asks the
// router for nothing, however long the device is on.
func TestRecordsAndOnlyOnNews(t *testing.T) {
	w := &world{storage: fakes.NewStorage("router", "router", nil), events: fakes.NewEvents("router")}
	a, b := w.side(t, "dev_a"), w.side(t, "dev_b")
	clock := fakes.NewClock(time.Now())
	store := &asked{Storage: w.storage.As("dev_b", "dev_b")}
	var err error
	b.sync, err = agentstate.NewSync(contract.AgentDeps{Storage: store, Router: fakes.NewRouter(), Leases: b.leases, Events: w.events, Clock: clock,
		Tokenizer: b.Tokens, Adapter: b.Adapter, Role: contract.DeviceLaptop, StateDir: b.Home + "/.lunafold/state/agents/opencode"})
	if err != nil {
		t.Fatal(err)
	}
	pass := func() int {
		t.Helper()
		before := store.n
		for range 3 {
			if err := b.sync.RunOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
			clock.Advance((contract.FullRescanIntervalS + 1) * time.Second)
		}
		return store.n - before
	}
	if n := pass(); n != 0 {
		t.Errorf("an agent that nobody uses made %d requests", n)
	}

	ns := contract.AgentNamespace("opencode")
	agent := a.Start()
	sid, _ := agent.New()
	w.give(t, sid, nil, a)
	agent.Say(sid, "the first prompt")
	agent.Stop()
	w.flush(t, sid, a)
	if err := a.sync.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	page, err := w.storage.Index(t.Context(), ns, contract.IndexOptions{Limit: contract.PageMax})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Entries {
		if e.Path != "sessions" && !strings.HasPrefix(e.Path, "sessions/"+sid) {
			t.Errorf("%s went to the hub", e.Path)
		}
	}
	b.sync.OnHead(ns, w.storage.Head(ns))
	if n := pass(); n == 0 || len(b.Logical(sid)) == 0 {
		t.Errorf("after the news: %d requests, a record of %d bytes", n, len(b.Logical(sid)))
	}
	if n := pass(); n != 0 {
		t.Errorf("without news it made %d requests", n)
	}
}
