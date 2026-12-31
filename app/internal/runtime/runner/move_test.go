package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/hubtest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

const moveSID = "0198c0de-0000-7000-8000-0000000000c1"

// D-337: a space's folder on the machine moves after set-up. In mirror mode the laptop's paths arriving after a first
// init do it (setup installs the machine before the laptop's daemon says hello); here, in rewrite mode, the space's
// davName changes, which moves its folder the same way. With the real Syncer: the session the machine runs in the
// space is released before file sync leaves the old folder, file sync starts again on the new folder (the space's
// files are there, a file written there reaches the router, a remote change lands there), the next grant starts its
// agent in the new folder, nothing more lands in the old one, and the runner stays ready.
func TestSpaceFolderMoveRestartsFileSync(t *testing.T) {
	m := newMoveRig(t, nil)
	m.move()
	eventually(t, "the space's file in the new folder", func() bool { return readFile(filepath.Join(m.newDir, "before.md")) == "made before the move" })
	rel := m.released(time.Second)
	m.moved()
	m.grant(2, &rel.ResumeFrom)
	eventually(t, "the next grant's agent in the new folder", func() bool { return slices.Contains(m.agents.dirs(), m.newDir) })
	// (The session's transcript on the machine names the old folder; A2 materializes the committed one for the new
	// folder at that grant: agentstate's TestPrepareAfterTheMachinesSpaceFolderMoved. A2 is a fake here.)

	// The release committed the session's transcript while the old profile was in effect: the transcript names the
	// old folder, which only the old profile turns into the space's token.
	flushed, newProfile := m.orderOf("flush "+moveSID+" 1"), m.orderOf("profile "+m.newDir)
	if flushed < 0 || newProfile < 0 || flushed > newProfile {
		t.Errorf("the session's transcript was committed at step %d, the new profile came at step %d: %v", flushed, newProfile, m.steps())
	}

	if err := os.WriteFile(filepath.Join(m.newDir, "after.md"), []byte("written after the move"), 0o644); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the file written in the new folder in the router", func() bool {
		_, ok := m.store.Entry("spc_1", "after.md")
		return ok
	})
	commitFile(t, m.store, "spc_1", "remote.md", "from the phone")
	// After every commit the router sends sync.head to the devices (state.md §6); the fake store sends nothing.
	if err := m.g.router.Push(&contract.SyncHeadMsg{Namespace: "spc_1", Seq: m.store.Head("spc_1")}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a remote change in the new folder", func() bool { return readFile(filepath.Join(m.newDir, "remote.md")) == "from the phone" })
	for _, name := range []string{"after.md", "remote.md"} {
		if _, err := os.Stat(filepath.Join(m.oldDir, name)); err == nil {
			t.Errorf("%s landed in the old folder %s", name, m.oldDir)
		}
	}
	if h := m.g.health(t); h.State != StateReady {
		t.Errorf("health after the move: %+v", h)
	}
}

// D-337: a grant that comes while file sync moves (here: while the old file sync stops, after the session was
// released) waits for the move. Its agent starts in the new folder only once the space's files are there, never in
// an empty folder that nothing syncs yet.
func TestGrantDuringTheMoveWaitsForTheNewFolder(t *testing.T) {
	hold := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(hold) }) }
	m := newMoveRig(t, func(s contract.Syncer) contract.Syncer { return &heldStop{Syncer: s, hold: hold} })
	t.Cleanup(release) // registered after the runner's: it runs first, so the runner can stop
	m.move()
	rel := m.released(20 * time.Second)
	m.grant(2, &rel.ResumeFrom)
	time.Sleep(500 * time.Millisecond) // time for an agent that does not wait to start
	release()
	eventually(t, "the next grant's agent in the new folder", func() bool { return slices.Contains(m.agents.dirs(), m.newDir) })
	for _, s := range m.agents.list() {
		if s.dir == m.newDir && !s.hadFiles {
			t.Errorf("an agent started in %s before the space's files were there", m.newDir)
		}
	}
}

// D-337: when file sync cannot start again on the new folders, the runner does not go on without it, looking healthy:
// it stops, releasing its sessions as at a shutdown, and ends with the error, so that the provider starts it again
// (with the paths of welcome.json from its first hello).
func TestRunnerStopsWhenFileSyncCannotMove(t *testing.T) {
	m := newMoveRig(t, func(s contract.Syncer) contract.Syncer { return &failedRestart{Syncer: s} })
	m.move()
	var err error
	select {
	case err = <-m.done:
	case <-time.After(30 * time.Second):
		t.Fatalf("the runner went on after file sync did not start again (health %+v)", m.g.health(t))
	}
	if err == nil || !strings.Contains(err.Error(), "file sync did not restart") {
		t.Fatalf("the runner ended with %v, want the file sync error", err)
	}
	if h := m.g.health(t); h.State != StateError {
		t.Errorf("health at the end: %+v, want error", h)
	}
}

// failedRestart is the Syncer whose second Start fails, as one whose database cannot be opened again.
type failedRestart struct {
	contract.Syncer
	mu     sync.Mutex
	starts int
}

func (f *failedRestart) Start(ctx context.Context, spaces []contract.LocalSpace, p contract.PathProfile) error {
	f.mu.Lock()
	f.starts++
	n := f.starts
	f.mu.Unlock()
	if n > 1 {
		return contract.NewError(contract.CodeInternal, "the test fails this start")
	}
	return f.Syncer.Start(ctx, spaces, p)
}

// moveRig is a runner with the real Syncer, one space and one session in it, ready to move its folder.
type moveRig struct {
	t              *testing.T
	g              *rig
	store          *fakes.Storage
	agents         *agentSpawns
	oldDir, newDir string
	done           chan error // Run's result
	transcript     string     // the session's transcript as the adapter locates it

	mu    sync.Mutex
	dav   string
	held  []contract.Lease // what the router lists in a welcome as this machine's leases
	order []string         // the tokenizer's profiles and A2's session flushes, in the order they came
}

func (m *moveRig) note(step string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.order = append(m.order, step)
}

func (m *moveRig) steps() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.order)
}

// orderOf is the index of the first step, -1 when it did not come.
func (m *moveRig) orderOf(step string) int { return slices.Index(m.steps(), step) }

// flushRecorder is A2 with its session flushes noted in the rig's order.
type flushRecorder struct {
	*fakes.AgentState
	m *moveRig
}

func (f flushRecorder) FlushSession(ctx context.Context, sid string, epoch int64) (contract.FlushResult, error) {
	f.m.note(fmt.Sprintf("flush %s %d", sid, epoch))
	return f.AgentState.FlushSession(ctx, sid, epoch)
}

func newMoveRig(t *testing.T, wrap func(contract.Syncer) contract.Syncer) *moveRig {
	t.Helper()
	return newMoveRigWith(t, wrap, func(*rig) {}, func(*contract.DeviceWelcomeMsg) {})
}

// newMoveRigWith changes the rig before it runs, and each welcome.
func newMoveRigWith(t *testing.T, wrap func(contract.Syncer) contract.Syncer, edit func(*rig), welcome func(*contract.DeviceWelcomeMsg)) *moveRig {
	t.Helper()
	m := &moveRig{t: t, g: newRig(t, nil), store: fakes.NewStorage("dev_01test", "m", nil), agents: &agentSpawns{}, dav: "proj"}
	g := m.g
	edit(g)
	// The real Syncer syncs the folders at their own paths (all in the test's directory): the runner makes them there.
	g.opts.PathRoot = string(filepath.Separator)
	g.opts.Components.Storage = func(node.StorageOptions) (contract.Storage, error) { return m.store, nil }
	g.opts.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) {
		s, err := lfsync.New(d)
		if err == nil && wrap != nil {
			s = wrap(s)
		}
		return s, err
	}
	g.opts.Components.AgentSync = func(contract.AgentDeps) (contract.AgentStateSync, error) { return flushRecorder{g.agent, m}, nil }
	g.opts.Components.Tokenizer = func(p contract.PathProfile, _ ...string) (contract.Tokenizer, error) {
		m.note("profile " + p.Spaces["spc_1"])
		return fakes.NewTokenizer(p), nil
	}
	m.transcript = filepath.Join(t.TempDir(), "projects", "-work-proj", moveSID+".jsonl")
	writeTestFile(t, m.transcript, `{"type":"user"}`+"\n")
	g.opts.Components.Adapter = func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) {
		a := fakes.NewAdapter()
		a.SpawnFunc = m.agents.spawn
		a.Files[moveSID] = contract.SessionFiles{Transcript: m.transcript}
		return a, nil
	}
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		m.mu.Lock()
		defer m.mu.Unlock()
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "proj", DavName: m.dav}}
		w.Leases = slices.Clone(m.held)
		welcome(w)
	})
	commitFile(t, m.store, "spc_1", "before.md", "made before the move")
	_, m.done = g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	m.oldDir, m.newDir = filepath.Join(g.data, "work", "proj"), filepath.Join(g.data, "work", "renamed")
	eventually(t, "the space's file in its first folder", func() bool { return readFile(filepath.Join(m.oldDir, "before.md")) == "made before the move" })
	m.grant(1, nil)
	eventually(t, "the session's agent in the first folder", func() bool { return slices.Contains(m.agents.dirs(), m.oldDir) })
	if !g.router.WaitFor(10*time.Second, func(ms []contract.Message) bool { return sessionState(ms, moveSID, 1) }) {
		t.Fatal("the machine did not report the session after its grant")
	}
	return m
}

// grant gives the session to the machine at epoch, as the router does after a prompt.
func (m *moveRig) grant(epoch int64, from *contract.ResumeFrom) {
	m.t.Helper()
	now := time.Now().UnixMilli()
	l := contract.Lease{SessionID: moveSID, HolderDeviceID: "dev_01test", Epoch: epoch, Kind: contract.RunnerACP, Status: contract.LeaseGranted,
		GrantedAt: now, ExpiresAt: now + 60_000}
	m.mu.Lock()
	active := l
	active.Status = contract.LeaseActive
	m.held = []contract.Lease{active}
	m.mu.Unlock()
	if err := m.g.router.Push(&contract.LeaseGrantedMsg{Lease: l, Reason: contract.GrantPrompt, ResumeFrom: from,
		Session: contract.SessionSummary{SessionID: moveSID, Agent: "claude", SpaceID: "spc_1", Cwd: ""}}); err != nil {
		m.t.Fatal(err)
	}
}

// move renames the space, so its folder moves, and drops the machine's connection: the next welcome brings it.
func (m *moveRig) move() {
	m.mu.Lock()
	m.dav = "renamed"
	m.mu.Unlock()
	m.g.router.Drop(websocket.StatusGoingAway)
}

// moved waits for the end of the move: the runner reconnected, and the router answered the hello that carries the new
// folder (stream.md §4.1, D-337). A grant pushed before that can go out on the socket the runner is closing. The router
// leaves a grant that was not acked out of the next welcome (onHello in router/src/control/sessions/device.ts) and
// sends it again after that welcome (stream.md §4.1 step 4); this fake router does neither.
func (m *moveRig) moved() {
	m.t.Helper()
	eventually(m.t, "the welcome to the hello with the new folder", func() bool {
		return slices.ContainsFunc(m.g.router.Welcomed(), func(h *contract.DeviceHelloMsg) bool { return h.Paths.Spaces["spc_1"] == m.newDir })
	})
}

// released waits for the release of the session's first epoch with reason agent_restarted.
func (m *moveRig) released(within time.Duration) *contract.LeaseReleaseMsg {
	m.t.Helper()
	var rel *contract.LeaseReleaseMsg
	ok := m.g.router.WaitFor(within, func(ms []contract.Message) bool {
		for _, msg := range ms {
			if r, ok := msg.(*contract.LeaseReleaseMsg); ok && r.SessionID == moveSID && r.Epoch == 1 && r.Continuation.Reason == contract.ContinuationAgentRestarted {
				rel = r
				return true
			}
		}
		return false
	})
	if !ok {
		var all []contract.LeaseReleaseMsg
		for _, msg := range m.g.router.Received() {
			if r, ok := msg.(*contract.LeaseReleaseMsg); ok {
				all = append(all, *r)
			}
		}
		m.t.Fatalf("the session in the moved space was not released with reason agent_restarted; releases: %+v", all)
	}
	m.mu.Lock()
	m.held = nil
	m.mu.Unlock()
	return rel
}

// heldStop is the Syncer with its first Stop held until hold is closed.
type heldStop struct {
	contract.Syncer
	once sync.Once
	hold chan struct{}
}

func (h *heldStop) Stop(ctx context.Context) error {
	h.once.Do(func() { <-h.hold })
	return h.Syncer.Stop(ctx)
}

// agentSpawns starts an in-process ACP agent for every spawn, which can resume the session, and records where it ran
// and whether the space's file was there then.
type agentSpawns struct {
	mu     sync.Mutex
	spawns []agentSpawn
	pid    int
}

type agentSpawn struct {
	dir      string
	hadFiles bool
	acp      *fakes.ACPAgent
}

func (a *agentSpawns) spawn(_ context.Context, opts contract.SpawnOptions) (contract.AgentProcess, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, err := os.Stat(filepath.Join(opts.Cwd, "before.md"))
	a.pid++
	p := fakes.NewProcess(5000 + a.pid)
	acp := fakes.NewACPAgent(p)
	acp.AddSession(moveSID, opts.Cwd)
	a.spawns = append(a.spawns, agentSpawn{dir: opts.Cwd, hadFiles: err == nil, acp: acp})
	return p, nil
}

func (a *agentSpawns) list() []agentSpawn {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.spawns)
}

func (a *agentSpawns) dirs() []string {
	var out []string
	for _, s := range a.list() {
		out = append(out, s.dir)
	}
	return out
}

func sessionState(ms []contract.Message, sid string, epoch int64) bool {
	for _, m := range ms {
		if s, ok := m.(*contract.SessionStateMsg); ok && s.SessionID == sid && s.Epoch == epoch {
			return true
		}
	}
	return false
}

func readFile(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(b)
}

// commitFile puts a file into ns as the web page would.
// commitFile puts a file into the hub, signed by a machine when one is given.
func commitFile(t *testing.T, store *fakes.Storage, ns, p, content string, by ...*signtest.Machine) {
	t.Helper()
	data := []byte(content)
	sum := sha256.Sum256(data)
	store.AddBlob(data)
	auto := true
	change := contract.PutFile(p, nil, []contract.Chunk{{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}},
		contract.CRC32Hex(crc32.ChecksumIEEE(data)), time.Now().UnixMilli(), false)
	for _, m := range by {
		s, err := m.SignChangeAt(ns, hubtest.EntryOf(change), 0, *change.MtimeMs)
		if err != nil {
			t.Fatal(err)
		}
		change.Signed = &s
	}
	if _, err := store.As("dev_web", "Web").Commit(context.Background(), ns, contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()),
		Changes: []contract.Change{change}, Options: &contract.CommitOptions{AutoParents: &auto}}); err != nil {
		t.Fatal(err)
	}
}
