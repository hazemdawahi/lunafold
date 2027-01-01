package runner

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

const (
	powerDevice = "dev_01m3f0e8y8fyaaajtar921sh9a"
	powerOrder  = "pwr_01m3f0e8y8fyaaajtar921sh9e"
	laterOrder  = "pwr_01m3f0e8y8fyaaajtar921sh9f"
)

// slowHub is the hub's storage, which takes perPut for each blob.
type slowHub struct {
	*fakes.BatchStorage
	perPut atomic.Int64
	puts   atomic.Int64
	hold   *pace.Hold
}

func (h *slowHub) Devices(context.Context) ([]contract.Device, error) { return nil, nil }

func (h *slowHub) ListSessions(context.Context) ([]contract.SessionSummary, error) { return nil, nil }
func (h *slowHub) Compare(context.Context, string, contract.CompareRequest) (contract.Signed, error) {
	return contract.Signed{}, nil
}
func (h *slowHub) Hold() *pace.Hold { return h.hold }

func (h *slowHub) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	for _, b := range blobs {
		h.puts.Add(1)
		select {
		case <-time.After(time.Duration(h.perPut.Load())):
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := h.BatchStorage.PutBlobs(ctx, []contract.BlobSource{b}); err != nil {
			return err
		}
	}
	return nil
}

// wholeAgent is an agent state that can be saved as a whole.
type wholeAgent struct {
	*fakes.AgentState
	flushed atomic.Int64
	refused atomic.Bool // the hub takes nothing of it
}

func (a *wholeAgent) FlushAll(context.Context) error {
	a.flushed.Add(1)
	if a.refused.Load() {
		return contract.NewError(contract.CodeForbidden, "refused")
	}
	return nil
}

// powerRig is a server at home with one space under the real file sync, an agent in it, and a helper on its host.
type powerRig struct {
	*rig
	t      *testing.T
	hub    *slowHub
	agent  *wholeAgent
	agents *agentSpawns
	dir    string // the space's folder

	mu    sync.Mutex
	asked []string // of the helper
}

func newPowerRig(t *testing.T) *powerRig {
	t.Helper()
	facts, err := contract.Marshal(contract.HostFacts{Provider: contract.HostHome, ComesBack: true, LocalDisks: contract.LocalDisksNo,
		Card: &contract.HostCard{Name: "eth0", Mac: "02:00:00:00:00:01", IP: "192.168.1.20/24", GatewayMac: "02:00:00:00:00:02", Wired: true, Wake: contract.WakeOn}})
	if err != nil {
		t.Fatal(err)
	}
	p := &powerRig{t: t, hub: &slowHub{BatchStorage: fakes.NewBatchStorage(fakes.NewStorage(powerDevice, "m", nil)),
		hold: pace.NewHold(contract.UploadHoldRetryMs*time.Millisecond, 0)}, agents: &agentSpawns{}}
	p.rig = newRig(t, func(e *Env) {
		e.Host = map[string]string{EnvHostFacts: base64.RawURLEncoding.EncodeToString(facts), EnvHostPowerOff: "wakes:eth0", EnvHostRestart: "yes"}
	})
	p.agent = &wholeAgent{AgentState: p.rig.agent}
	p.opts.PathRoot = string(filepath.Separator)
	c := &p.opts.Components
	c.Storage = func(node.StorageOptions) (contract.Storage, error) { return p.hub, nil }
	c.Syncer = lfsync.New
	c.AgentSync = func(contract.AgentDeps) (contract.AgentStateSync, error) { return p.agent, nil }
	transcript := filepath.Join(t.TempDir(), moveSID+".jsonl")
	writeTestFile(t, transcript, `{"type":"user"}`+"\n")
	c.Adapter = func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) {
		a := fakes.NewAdapter()
		a.SpawnFunc = p.agents.spawn
		a.Files[moveSID] = contract.SessionFiles{Transcript: transcript}
		return a, nil
	}
	p.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.DeviceID = powerDevice
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "demo", DavName: "demo"}}
	})
	p.dir = filepath.Join(p.data, "work", "demo")
	control := filepath.Join(p.data, "host")
	if err := os.MkdirAll(control, 0o700); err != nil {
		t.Fatal(err)
	}
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		p.help(control, quit)
	}()
	t.Cleanup(func() { close(quit); <-done })
	return p
}

// help is the helper: it takes each request and says yes to it.
func (p *powerRig) help(control string, quit <-chan struct{}) {
	taken := filepath.Join(p.data, "taken")
	for {
		if os.Rename(filepath.Join(control, "request"), taken) == nil {
			raw, _ := os.ReadFile(taken)
			f := strings.Fields(string(raw))
			p.mu.Lock()
			p.asked = append(p.asked, f[0]+" "+f[3])
			p.mu.Unlock()
			word := map[string]string{"poweroff": "off", "restart": "restarting"}[f[0]]
			if err := os.WriteFile(taken, []byte(word+" "+f[2]+"\n"), 0o600); err != nil {
				p.t.Error(err)
			}
			if err := os.Rename(taken, filepath.Join(control, "result")); err != nil {
				p.t.Error(err)
			}
		}
		select {
		case <-quit:
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (p *powerRig) helper() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asked)
}

// start runs a runner until it is ready.
func (p *powerRig) start() (stop func()) {
	p.t.Helper()
	before := len(p.router.Welcomed())
	cancel, done := p.run(p.t)
	eventually(p.t, "ready", func() bool { return len(p.router.Welcomed()) > before && p.health(p.t).State == StateReady })
	return func() {
		p.t.Helper()
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			p.t.Fatal("the runner did not stop")
		}
	}
}

func (p *powerRig) grant(epoch int64) {
	p.t.Helper()
	now := time.Now().UnixMilli()
	if err := p.router.Push(&contract.LeaseGrantedMsg{Reason: contract.GrantPrompt,
		Lease: contract.Lease{SessionID: moveSID, HolderDeviceID: powerDevice, Epoch: epoch, Kind: contract.RunnerACP, Status: contract.LeaseGranted,
			GrantedAt: now, ExpiresAt: now + 60_000},
		Session: contract.SessionSummary{SessionID: moveSID, Agent: "claude", SpaceID: "spc_1"}}); err != nil {
		p.t.Fatal(err)
	}
}

// released waits until the session's lease went back.
func (p *powerRig) released(epoch int64) {
	p.t.Helper()
	if !p.router.WaitFor(slowMachine, func([]contract.Message) bool {
		return slices.ContainsFunc(fakews.OfType[*contract.LeaseReleaseMsg](p.router), func(m *contract.LeaseReleaseMsg) bool { return m.Epoch == epoch })
	}) {
		p.t.Fatalf("the lease %d did not come back", epoch)
	}
}

// slowMachine is what the end or the start of a session may take on a machine of GitHub's that has no time.
const slowMachine = 40 * time.Second

func (p *powerRig) works(epoch int64) {
	p.t.Helper()
	p.grant(epoch)
	if !p.router.WaitFor(slowMachine, func(ms []contract.Message) bool { return sessionState(ms, moveSID, epoch) }) {
		p.t.Fatalf("no session runs under epoch %d", epoch)
	}
}

func (p *powerRig) order(o contract.OffOrder) {
	p.t.Helper()
	o.OrderID = powerOrder
	if o.Step == contract.OffOff || o.Step == contract.OffRestart {
		at := time.Now().Add(contract.PowerOffWaitMs * time.Millisecond).UnixMilli()
		o.NotAfter = &at
	}
	if err := p.router.Push(&contract.DevicePoweroffMsg{Order: o}); err != nil {
		p.t.Fatal(err)
	}
}

// states are what the server said, from the n-th on.
func (p *powerRig) states(n int) (out []contract.OffState) {
	for _, m := range fakews.OfType[*contract.DevicePoweroffStateMsg](p.router)[n:] {
		out = append(out, m.State)
	}
	return out
}

// want waits for the first state of a step, from the n-th on, that is not saving.
func (p *powerRig) want(n int, step contract.OffStep, word contract.OffWord) contract.OffState {
	p.t.Helper()
	var end contract.OffState
	eventually(p.t, string(step)+" "+string(word), func() bool {
		for _, st := range p.states(n) {
			if st.State != contract.OffSaving && st.Step == step {
				end = st
				return true
			}
		}
		return false
	})
	if end.State != word || end.OrderID != powerOrder {
		p.t.Fatalf("the step %s ended with %+v, want %s", step, end, word)
	}
	return end
}

func (p *powerRig) write(n int) {
	p.t.Helper()
	for i := range n {
		writeTestFile(p.t, filepath.Join(p.dir, "out", fmt.Sprintf("%03d.txt", i)), fmt.Sprintf("result %d", i))
	}
}

// missing are the files of write that the hub does not have.
func (p *powerRig) missing(n int) (out []string) {
	for i := range n {
		name := fmt.Sprintf("out/%03d.txt", i)
		if _, ok := p.hub.Entry("spc_1", name); !ok {
			out = append(out, name)
		}
	}
	return out
}

// The whole stop of a server: its session ends first, everything it wrote is with the hub, and only then the helper is
// asked. Nothing starts on it after that.
func TestAStopSavesAndGoesOff(t *testing.T) {
	p := newPowerRig(t)
	p.start()
	eventually(t, "the report of the host", func() bool {
		return slices.ContainsFunc(fakews.OfType[*contract.DeviceStatusMsg](p.router), func(m *contract.DeviceStatusMsg) bool {
			r := m.Status.Power
			return r != nil && r.Off && r.Restart && r.Plan != nil && r.Plan.MachineID == powerDevice && r.PlanHash == r.Plan.Hash()
		})
	})
	if !slices.Contains(p.router.Hellos()[0].Capabilities, contract.CapabilityPower) {
		t.Fatal("the hello does not say power")
	}
	p.works(1)
	p.hub.perPut.Store(int64(5 * time.Millisecond))
	const files = 300
	p.write(files)
	p.order(contract.OffOrder{Step: contract.OffSave, LeftOK: contract.LeftAny})
	if st := p.want(0, contract.OffSave, contract.OffSaved); st.Left != nil {
		t.Fatalf("left behind: %+v", st.Left)
	}
	if left := p.missing(files); len(left) > 0 {
		t.Fatalf("saved, and the hub misses %d files: %v", len(left), left[:1])
	}
	if p.agent.flushed.Load() == 0 {
		t.Error("the conversations were not saved")
	}
	var order []string
	for _, m := range p.router.Received() {
		switch m := m.(type) {
		case *contract.LeaseReleaseMsg:
			order = append(order, "released "+string(m.Continuation.Reason))
		case *contract.DevicePoweroffStateMsg:
			if m.State.State == contract.OffSaved {
				order = append(order, "saved")
			}
		}
	}
	if !slices.Equal(order, []string{"released shutdown", "saved"}) {
		t.Fatalf("in this order: %q", order)
	}
	if asked := p.helper(); len(asked) > 0 {
		t.Fatalf("the helper was asked before the order: %q", asked)
	}
	spawned := len(p.agents.list())
	p.grant(2) // it was on its way
	p.released(2)
	p.order(contract.OffOrder{Step: contract.OffOff})
	p.want(0, contract.OffOff, contract.OffGoing)
	if asked := p.helper(); !slices.Equal(asked, []string{"poweroff any"}) {
		t.Errorf("the helper was asked %q", asked)
	}
	if n := len(p.agents.list()); n != spawned {
		t.Errorf("%d agents began on a server that goes off", n-spawned)
	}
}

// Nobody can ask a server that is off. So it says before "saved" which sessions have a part that only its disk has, and
// what waits there for room, or that all went up after all.
func TestAStopTellsWhatStays(t *testing.T) {
	for name, stays := range map[string]bool{"no room for it": true, "room at last": false} {
		t.Run(name, func(t *testing.T) {
			p := newPowerRig(t)
			p.agent.Regs = []contract.SessionRegistration{{SessionID: moveSID, Agent: "claude", SpaceID: "spc_1", Cwd: "out", Kind: contract.RunnerACP, StateSync: contract.StateSyncFull}}
			none, plenty := int64(0), int64(1<<30)
			p.hub.SetRoom(&none, &none)
			p.start()
			p.router.WaitFor(10*time.Second, func(ms []contract.Message) bool { return last[*contract.SessionRegisterMsg](ms) != nil })
			if !stays {
				p.works(1)
			}
			writeTestFile(t, filepath.Join(p.dir, "out", ".git", "HEAD"), "ref: refs/heads/main\n")
			p.write(3)
			p.order(contract.OffOrder{Step: contract.OffSave, LeftOK: contract.LeftAny})
			if !stays {
				p.released(1)
				if r := last[*contract.SessionRegisterMsg](p.router.Received()); !r.Session.Behind {
					t.Fatalf("the session went back as %+v", r.Session)
				}
				p.hub.SetRoom(&plenty, &plenty)
			}
			if st := p.want(0, contract.OffSave, contract.OffSaved); (st.Left != nil) != stays {
				var said []string
				for _, m := range p.router.Received() {
					b, _ := json.Marshal(m)
					said = append(said, fmt.Sprintf("%T %.400s", m, b))
				}
				t.Fatalf("saved with %+v left, the hub misses %v; the server said\n%s", st.Left, p.missing(3), strings.Join(said, "\n"))
			}
			said := p.router.Received()
			said = said[:slices.IndexFunc(said, func(m contract.Message) bool {
				st, ok := m.(*contract.DevicePoweroffStateMsg)
				return ok && st.State.State == contract.OffSaved
			})]
			if r := last[*contract.SessionRegisterMsg](said); r.Session.Behind != stays {
				t.Errorf("before the word saved the server said of the session: %+v", r.Session)
			}
			if ns := last[*contract.DeviceStatusMsg](said).Status.Sync.Namespaces; stays && (len(ns) == 0 || ns[0].Waiting == nil || ns[0].Waiting.Files != 4) {
				t.Errorf("before the word saved the server did not say that the project waits: %+v", ns)
			}
		})
	}
}

// A space that was too large for this disk is left out of a save: nothing of it is here. While the disk is full the status
// of one that is here says the same.
func TestAStopLeavesOutNoFiles(t *testing.T) {
	sy := fakes.NewSyncer()
	sy.StatusValue = []contract.NamespaceSyncStatus{{Namespace: "spc_1", LastError: &contract.ErrorBody{
		Code: contract.CodeInsufficientStorage, Details: map[string]any{"limitName": "machineSpaceMaxPercent"}}}}
	dir := filepath.Join(t.TempDir(), "demo")
	s := &synced{n: &node.Node{Syncer: sy}, agents: func() []engine.Agent { return []engine.Agent{{Adapter: fakes.NewAdapter()}} },
		spaces: func() []contract.LocalSpace {
			return []contract.LocalSpace{{SpaceID: "spc_1", Path: dir, Name: "demo"}}
		}}
	want := func(when string, folders int) {
		t.Helper()
		if got := s.List(); len(got) != folders+1 { // the agent state is always one
			t.Errorf("%s: %v", when, got)
		}
	}
	want("nothing is here", 0)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	want("an empty folder", 0)
	writeTestFile(t, filepath.Join(dir, "result.csv"), "42")
	want("a file, and the disk is full", 1)
}

// A server without sessions of its own never started the state of its agents. A stop saves the files and asks no agent.
func TestAStopWithoutSessionsAsksNoAgent(t *testing.T) {
	p := newPowerRig(t)
	p.opts.BackgroundOnly = true
	p.onList(t)
	p.agent.refused.Store(true) // one that is asked would hold the stop up
	stop := p.start()
	p.write(3)
	p.order(contract.OffOrder{Step: contract.OffSave, LeftOK: contract.LeftAny})
	if st := p.want(0, contract.OffSave, contract.OffSaved); st.Left != nil || len(p.missing(3)) > 0 {
		t.Errorf("saved with %+v left, the hub misses %v", st.Left, p.missing(3))
	}
	stop() // a signal in the middle of a stop saves what is left
	if n := p.agent.flushed.Load(); n != 0 {
		t.Errorf("the state of an agent was asked %d times", n)
	}
}

// The conversations of every agent go up with a stop, not only those of the one that is always here, and an agent whose
// conversations the hub refuses is named.
func TestAStopSavesEveryAgent(t *testing.T) {
	for _, refused := range []string{"", "claude", "opencode"} {
		t.Run("refused="+refused, func(t *testing.T) {
			p := newPowerRig(t)
			states := map[string]*wholeAgent{"claude": p.agent, "opencode": {AgentState: fakes.NewAgentState()}}
			p.opts.Components.Agents = func(node.AdapterOptions) ([]contract.AgentAdapter, error) {
				ad := fakes.NewAdapter()
				ad.KindValue = "opencode"
				return []contract.AgentAdapter{ad}, nil
			}
			p.opts.Components.AgentSync = func(d contract.AgentDeps) (contract.AgentStateSync, error) { return states[d.Adapter.Kind()], nil }
			word, left := contract.OffSaved, ""
			if refused != "" {
				states[refused].refused.Store(true)
				word, left = contract.OffStalled, map[string]string{"claude": "conversations and settings of Claude Code/", "opencode": "conversations of OpenCode/"}[refused]
			}
			p.start()
			p.order(contract.OffOrder{Step: contract.OffSave})
			st := p.want(0, contract.OffSave, word)
			if st.Left == nil != (left == "") || st.Left != nil && !slices.Equal(st.Left.Names, []string{left}) {
				t.Errorf("left %+v, want %q", st.Left, left)
			}
			for kind, a := range states {
				if a.flushed.Load() == 0 {
					t.Errorf("the state of %s was not saved", kind)
				}
			}
		})
	}
}

// last is the last message of type T in ms; nil without one.
func last[T contract.Message](ms []contract.Message) (m T) {
	for _, x := range ms {
		if x, ok := x.(T); ok {
			m = x
		}
	}
	return m
}

// A stop while a message waits for its project: the install ends, and the session leaves before its agent had the message, so
// nothing of it goes on elsewhere. When the stop is taken back the project is made ready anew.
func TestAStopWhileAProjectIsMadeReady(t *testing.T) {
	p := newPowerRig(t)
	adapter := p.opts.Components.Adapter
	p.opts.Components.Adapter = func(k contract.DeviceKind, home, dir string) (contract.AgentAdapter, error) {
		a, err := adapter(k, home, dir)
		a.(*fakes.Adapter).SetFolderTrust(contract.FolderTrust{AgentTrusted: true})
		return a, err
	}
	var began, ended atomic.Int64
	p.opts.Project = &ProjectOptions{Memory: 8 << 30, Run: t.TempDir(),
		Make: func(ctx context.Context, _ projectenv.Machine, _ projectenv.Needs, _ func(projectenv.Step)) (projectenv.Result, error) {
			began.Add(1)
			<-ctx.Done()
			time.Sleep(100 * time.Millisecond) // its programs end
			ended.Add(1)
			return projectenv.Result{}, context.Cause(ctx)
		}}
	stop := p.start()
	writeTestFile(t, filepath.Join(p.dir, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeTestFile(t, filepath.Join(p.dir, "package.json"), `{"name":"demo"}`)
	writeTestFile(t, filepath.Join(p.dir, "package-lock.json"), "{}")
	waits := func(epoch int64) {
		t.Helper()
		p.works(epoch)
		if err := p.router.Push(&contract.SessionPromptMsg{SessionID: moveSID, Epoch: epoch, Prompt: contract.QueuedPrompt{PromptID: "prm_1",
			Content: []contract.PromptContentBlock{contract.TextBlock("go on")}, From: contract.PromptSource{Kind: "web_session", ID: "ws_1"}, State: "delivering"}}); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the install", func() bool { return began.Load() == epoch })
	}
	waits(1)
	p.order(contract.OffOrder{Step: contract.OffSave, LeftOK: contract.LeftAny})
	p.want(0, contract.OffSave, contract.OffSaved)
	if ended.Load() != 1 {
		t.Error("saved while an install runs")
	}
	p.released(1)
	p.order(contract.OffOrder{Step: contract.OffBack})
	waits(2)
	stop()
	if ended.Load() != 2 {
		t.Error("the runner ended while an install runs")
	}
	for _, m := range fakews.OfType[*contract.LeaseReleaseMsg](p.router) {
		if m.Continuation.Needed {
			t.Errorf("the message went back as a cut reply: %+v", m.Continuation)
		}
	}
	for _, a := range p.agents.list() {
		if slices.Contains(a.acp.Received(), "session/prompt") {
			t.Error("the agent got the message in a stop")
		}
	}
}

// What held a stop up is in the server's next report, which the router shows from then on.
func TestProgramsThatHoldAStopUp(t *testing.T) {
	host := t.TempDir()
	t.Setenv("LUNAFOLD_TEST_HOOKS", "1")
	t.Setenv("LUNAFOLD_TEST_HOST", host)
	if err := os.MkdirAll(filepath.Join(host, "proc"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := newPowerRig(t)
	p.start()
	reports := func() (out []contract.PowerReport) {
		for _, m := range fakews.OfType[*contract.DeviceStatusMsg](p.router) {
			if m.Status.Power != nil {
				out = append(out, *m.Status.Power)
			}
		}
		return out
	}
	eventually(t, "the first report", func() bool { return len(reports()) > 0 })
	if got := reports()[0].Programs; len(got) != 0 {
		t.Fatalf("it reports %+v before anything ran", got)
	}
	writeTestFile(t, filepath.Join(host, "proc", "stat"), "btime 1700000000\n")
	writeTestFile(t, filepath.Join(host, "proc", "30", "stat"), "30 (train.py) S 1 9 30 0 -1 4194560 1 2 3 4 5 6 7 8 20 0 1 0 90000 1000 200 1844 1\n")
	writeTestFile(t, filepath.Join(host, "proc", "30", "status"), "Name:\ttrain.py\nPPid:\t1\nUid:\t1000\t1000\t1000\t1000\n")
	p.order(contract.OffOrder{Step: contract.OffSave, LeftOK: contract.LeftAny})
	busy := p.want(0, contract.OffSave, contract.OffBusy)
	if len(busy.Programs) != 1 || busy.Programs[0].Name != "train.py" {
		t.Fatalf("held up by %+v", busy.Programs)
	}
	eventually(t, "the report that names it", func() bool {
		all := reports()
		return slices.Equal(all[len(all)-1].Programs, busy.Programs)
	})
}

// A stop that is taken back in the middle: the server works on without a restart, and an order to go off that comes all
// the same does nothing. The router can say so with the id of a Start that came after the stop.
func TestAStopIsTakenBack(t *testing.T) {
	for _, during := range []string{"the end of its session", "the save", "the save, by the Start after it"} {
		t.Run(during, func(t *testing.T) {
			p := newPowerRig(t)
			p.start()
			if during == "the end of its session" {
				p.works(1)
			}
			hellos := len(p.router.Hellos())
			p.hub.perPut.Store(int64(40 * time.Millisecond))
			const files = 200
			p.write(files)
			p.order(contract.OffOrder{Step: contract.OffSave, LeftOK: contract.LeftAny})
			eventually(t, "the save on its way", func() bool { return p.hub.puts.Load() > 3 && len(p.missing(files)) > 0 })
			if during == "the save, by the Start after it" {
				if err := p.router.Push(&contract.DevicePoweroffMsg{Order: contract.OffOrder{OrderID: laterOrder, Step: contract.OffBack}}); err != nil {
					t.Fatal(err)
				}
			} else {
				p.order(contract.OffOrder{Step: contract.OffBack})
			}
			p.hub.perPut.Store(0)
			if during == "the end of its session" {
				p.released(1) // the router gives nobody a session that somebody has
			}
			p.works(2)
			p.order(contract.OffOrder{Step: contract.OffOff})
			p.want(0, contract.OffOff, contract.OffNotSaved)
			if asked := p.helper(); len(asked) > 0 {
				t.Errorf("the helper was asked %q", asked)
			}
			eventually(t, "the files at the hub", func() bool { return len(p.missing(files)) == 0 })
			if n := len(p.router.Hellos()); n != hellos {
				t.Errorf("%d hellos after %d: it did not work on", n, hellos)
			}
		})
	}
}

// A runner that ended in the middle of a stop has saved nothing for the next one: whatever step comes then, nothing goes
// off before this process saved everything itself.
func TestARunnerThatStartsAnewInAStop(t *testing.T) {
	for _, step := range []string{"saving", "saved"} {
		t.Run(step, func(t *testing.T) {
			p := newPowerRig(t)
			stop := p.start()
			const files = 60
			p.write(files)
			if step == "saving" {
				p.hub.perPut.Store(int64(time.Second))
			}
			p.order(contract.OffOrder{Step: contract.OffSave, LeftOK: contract.LeftAny})
			if step == "saving" {
				eventually(t, "the save on its way", func() bool { return p.hub.puts.Load() > 0 })
			} else {
				p.want(0, contract.OffSave, contract.OffSaved)
			}
			stop()
			p.hub.perPut.Store(0)
			said := len(p.states(0))
			p.start()
			p.order(contract.OffOrder{Step: contract.OffOff})
			p.want(said, contract.OffOff, contract.OffNotSaved)
			if asked := p.helper(); len(asked) > 0 {
				t.Fatalf("the helper was asked %q", asked)
			}
			p.order(contract.OffOrder{Step: contract.OffSave, LeftOK: contract.LeftAny})
			p.want(said, contract.OffSave, contract.OffSaved)
			if left := p.missing(files); len(left) > 0 {
				t.Fatalf("saved, and the hub misses %v", left)
			}
			said = len(p.states(0))
			p.order(contract.OffOrder{Step: contract.OffOff})
			p.want(said, contract.OffOff, contract.OffGoing)
		})
	}
}

// The provider switches the host off in the middle of the save: what is left goes up in the time that a container has.
func TestAStopSignalInTheMiddleOfASave(t *testing.T) {
	p := newPowerRig(t)
	p.opts.StopBudget = 15 * time.Second
	stop := p.start()
	p.hub.perPut.Store(int64(25 * time.Millisecond))
	const files = 150
	p.write(files)
	p.order(contract.OffOrder{Step: contract.OffSave, LeftOK: contract.LeftAny})
	// The sync sends files before the order is there too, and only a server that is being stopped saves the rest at a stop signal.
	eventually(t, "the save on its way", func() bool {
		return len(p.states(0)) > 0 && p.hub.puts.Load() > 0 && len(p.missing(files)) > 0
	})
	stop()
	if left := p.missing(files); len(left) > 0 {
		t.Fatalf("%d files were not saved", len(left))
	}
	if n := len(fakews.OfType[*contract.PresenceSleepingMsg](p.router)); n != 1 {
		t.Errorf("%d times presence.sleeping", n)
	}
}
