package manager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// aNode is the node of a device, without a router.
type aNode struct {
	mu   sync.Mutex
	has  []string
	busy map[string]bool // a session of it runs
	gone []string        // retired
}

func (n *aNode) AddAgent(ad contract.AgentAdapter) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if slices.Contains(n.has, ad.Kind()) {
		return contract.NewError(contract.CodeInvalidState, "twice")
	}
	n.has = append(n.has, ad.Kind())
	return nil
}

func (n *aNode) RemoveAgent(kind string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.busy[kind] {
		return contract.NewError(contract.CodeInvalidState, "a session runs")
	}
	n.has = slices.DeleteFunc(n.has, func(k string) bool { return k == kind })
	return nil
}

func (n *aNode) RetireAgent(kind string) error {
	n.mu.Lock()
	n.gone, n.busy = append(n.gone, kind), nil
	n.mu.Unlock()
	return n.RemoveAgent(kind)
}

// runs says whether a session of kind runs.
func (n *aNode) runs(kind string, yes bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.busy = map[string]bool{kind: yes}
}

func (n *aNode) kinds() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.has)
}

// device is a computer with a stand-in for what installs and what answers.
type device struct {
	*Manager
	node *aNode
	o    Options

	mu        sync.Mutex
	more      []string // what else starts a copy: other pins
	installs  []string // each try, by kind
	atOnce    int      // that run now
	most      int
	hellos    []string
	install   func(ctx context.Context, kind string) error
	says      func(ctx context.Context, kind string) (profiles.HelloResult, error)
	signedIn  []string
	windows   [][]string
	noWindows error
}

func good(context.Context, string) (profiles.HelloResult, error) {
	return profiles.HelloResult{Protocol: 1, Opened: true, Modes: []contract.ListedMode{{ID: "ask", Name: "Ask"}}}, nil
}

func newDevice(t *testing.T) *device {
	t.Helper()
	root := t.TempDir()
	d := &device{node: &aNode{}, says: good, install: func(context.Context, string) error { return nil }}
	d.o = Options{Folders: OnComputer(root, filepath.Join(root, "state")), Role: contract.DeviceLaptop, First: "claude", System: "linux-x64", Home: root,
		Text: func(s string) string { return s }, Node: d.node, Clock: contract.SystemClock,
		Worked: func(kind string) { d.note(&d.signedIn, kind) },
		Window: func(_ context.Context, args []string) error {
			d.mu.Lock()
			defer d.mu.Unlock()
			d.windows = append(d.windows, args)
			return d.noWindows
		},
		ServerOf: func(id string) (string, bool) { return "user@gpu-box", id == "dev_SERVER" },
	}
	d.o.prepare = func(ctx context.Context, p contract.AgentProfile) (program, error) {
		d.mu.Lock()
		d.installs = append(d.installs, p.Kind)
		d.atOnce++
		d.most = max(d.most, d.atOnce)
		install := d.install
		d.mu.Unlock()
		defer func() { d.mu.Lock(); d.atOnce--; d.mu.Unlock() }()
		if err := install(ctx, p.Kind); err != nil {
			return program{}, err
		}
		if p.Own != nil {
			return program{[]string{p.Own.Command[0]}, false}, nil
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		return program{append([]string{filepath.Join(d.o.Copies, p.Kind, "agent")}, d.more...), true}, nil
	}
	d.o.ask = func(ctx context.Context, a *Adapter) (profiles.HelloResult, error) {
		d.mu.Lock()
		d.hellos = append(d.hellos, a.Kind())
		says := d.says
		d.mu.Unlock()
		return says(ctx, a.Kind())
	}
	return d
}

func (d *device) note(list *[]string, s string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	*list = append(*list, s)
}

// set changes a stand-in in one step.
func (d *device) set(change func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	change()
}

func (d *device) count(list *[]string, kind string) (n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, k := range *list {
		if k == kind {
			n++
		}
	}
	return n
}

// start is a start of the daemon; it ends with the test.
func (d *device) start(t *testing.T) {
	t.Helper()
	d.Manager = New(d.o)
	d.Start()
	t.Cleanup(d.Manager.Close)
}

func (d *device) status(t *testing.T, kind string) contract.AgentAuthStatus {
	t.Helper()
	for _, st := range d.Statuses(nil) {
		if st.Agent == kind {
			return st
		}
	}
	t.Fatalf("no status of %s", kind)
	return contract.AgentAuthStatus{}
}

func (d *device) stands(t *testing.T, kind string, state contract.AgentState, problem contract.AgentProblem) {
	t.Helper()
	if st := d.status(t, kind); st.State != state || st.Problem != problem || st.OK != (state == contract.AgentReady) {
		t.Errorf("%s is %q %q, ok %v; want %q %q", kind, st.State, st.Problem, st.OK, state, problem)
	}
}

// settle lets everything happen that is due, and stops between two looks of the worker.
func settle() {
	time.Sleep(10 * time.Millisecond)
	synctest.Wait()
}

// The owner's list is set up in the background, one agent at a time, and every one is reported from the first moment on.
func TestSetUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		d.install = func(ctx context.Context, _ string) error { time.Sleep(time.Minute); return ctx.Err() }
		d.start(t)
		d.Want([]string{"goose", "claude", "cline", "goose", "unknownagent"}, false)
		settle()
		var order []string
		for _, st := range d.Statuses([]contract.AgentAuthStatus{{Agent: "claude", OK: true}}) {
			order = append(order, st.Agent+" "+string(st.State))
		}
		if want := []string{"claude ready", "goose installing", "cline installing", "unknownagent installing"}; !slices.Equal(order, want) {
			t.Errorf("at the start: %v, want %v", order, want)
		}
		for minute := range 3 { // the two installs, and none
			if time.Sleep(time.Second); d.Busy() != (minute < 2) {
				t.Errorf("busy in minute %d: %v", minute, d.Busy())
			}
			time.Sleep(time.Minute)
		}
		d.stands(t, "goose", contract.AgentReady, "")
		d.stands(t, "cline", contract.AgentReady, "")
		d.stands(t, "unknownagent", contract.AgentUnsupported, contract.ProblemOutdated)
		if got := d.node.kinds(); !slices.Equal(got, []string{"goose", "cline"}) || d.most != 1 {
			t.Errorf("the node has %v, %d installs at once", got, d.most)
		}
		if st := d.status(t, "goose"); !slices.Equal(st.Modes, []contract.AgentModeName{{ID: "ask", Name: "Ask"}}) {
			t.Errorf("modes %+v", st.Modes)
		}
	})
}

// A failed download is tried again after growing waits, and at once after the owner's tap. A welcome alone tries nothing.
func TestTriesAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		d.install = func(context.Context, string) error { return failed(contract.ProblemDownloadFailed, "no network") }
		d.start(t)
		d.Want([]string{"goose"}, false)
		settle()
		d.stands(t, "goose", contract.AgentFailed, contract.ProblemDownloadFailed)
		waits := append(slices.Clone(contract.AgentInstallDelaysMs), contract.AgentInstallDelaysMs[len(contract.AgentInstallDelaysMs)-1])
		all := time.Minute
		for _, ms := range waits {
			all += time.Duration(ms+contract.RunnerHealthIntervalMs) * time.Millisecond
		}
		var at []time.Time
		d.set(func() {
			d.install = func(context.Context, string) error {
				at = append(at, time.Now())
				return failed(contract.ProblemDownloadFailed, "no network")
			}
		})
		last := time.Now()
		time.Sleep(all)
		synctest.Wait()
		if len(at) != len(waits) {
			t.Fatalf("%d tries, want %d", len(at), len(waits))
		}
		for i, ms := range waits {
			wait := time.Duration(ms) * time.Millisecond
			if got := at[i].Sub(last); got < wait-time.Second || got > wait+contract.RunnerHealthIntervalMs*time.Millisecond {
				t.Errorf("wait %d was %s, want %s", i, got, wait)
			}
			last = at[i]
		}
		tries := 1 + len(waits)
		d.Want([]string{"goose"}, false)
		settle()
		if got := d.count(&d.installs, "goose"); got != tries {
			t.Errorf("a welcome tried again: %d", got)
		}
		d.set(func() {
			d.install = func(context.Context, string) error { return failed(contract.ProblemDiskFull, "the disk is full") }
		})
		d.Want([]string{"goose"}, true)
		settle()
		d.stands(t, "goose", contract.AgentFailed, contract.ProblemDiskFull)
		d.set(func() { d.install = func(context.Context, string) error { return nil } })
		time.Sleep(time.Duration(contract.AgentInstallDelaysMs[0])*time.Millisecond + contract.RunnerHealthIntervalMs*time.Millisecond)
		d.stands(t, "goose", contract.AgentReady, "")
	})
}

// An agent that is removed while it is installed is gone, and comes back when it is added again.
func TestRemovedWhileInstalling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		d.install = func(ctx context.Context, kind string) error {
			if err := os.MkdirAll(filepath.Join(d.o.Copies, "."+kind+".partial"), 0o755); err != nil {
				return err
			}
			<-ctx.Done()
			return ctx.Err()
		}
		d.start(t)
		d.Want([]string{"goose"}, false)
		settle()
		d.Want(nil, false)
		settle()
		if got := d.Statuses(nil); len(got) != 0 {
			t.Errorf("it is still there: %+v", got)
		}
		if _, err := os.Stat(filepath.Join(d.o.Copies, ".goose.partial")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a half copy stays: %v", err)
		}
		if f := readFile(d.o.State); len(f.Agents)+len(f.Leaving) != 0 {
			t.Errorf("the record says %+v", f)
		}
		d.set(func() { d.install = func(context.Context, string) error { return nil } })
		d.Want([]string{"goose"}, false)
		settle()
		d.stands(t, "goose", contract.AgentReady, "")
	})
}

// A removal stops the sessions of the agent, takes the copy away and leaves the home folder alone. A copy that somebody
// still holds goes later, also by the next start.
func TestRemoval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		copied := filepath.Join(d.o.Copies, "goose")
		theirs := filepath.Join(d.o.Home, ".config", "goose", "secrets.yaml")
		for _, f := range []string{filepath.Join(copied, "agent"), filepath.Join(copied, ".lunafold-install"), theirs} {
			if err := errors.Join(os.MkdirAll(filepath.Dir(f), 0o755), os.WriteFile(f, []byte("x"), 0o755)); err != nil {
				t.Fatal(err)
			}
		}
		d.start(t)
		d.Want([]string{"goose"}, false)
		settle()
		release, err := profiles.HoldListed(t.Context(), d.o.Copies, "goose")
		if err != nil {
			t.Fatal(err)
		}
		d.node.runs("goose", true)
		d.Want(nil, false)
		time.Sleep(20 * time.Second)
		if len(d.Statuses(nil)) != 0 || !slices.Equal(d.node.gone, []string{"goose"}) || len(d.node.kinds()) != 0 {
			t.Errorf("statuses %v, retired %v, the node has %v", d.Statuses(nil), d.node.gone, d.node.kinds())
		}
		if _, err := os.Stat(copied); err != nil {
			t.Errorf("a copy that is held went: %v", err)
		}
		d.Manager.Close()
		release()
		d.start(t)
		settle()
		if _, err := os.Stat(copied); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the copy stays after the next start: %v", err)
		}
		if _, err := os.Stat(theirs); err != nil {
			t.Errorf("the agent's own file went: %v", err)
		}
	})
}

// A good agent is in the node before anything was asked, at the next start too, and a check that fails once changes nothing.
func TestGoodAgentDoesNotWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		d.start(t)
		d.Want([]string{"goose", "cline"}, false)
		settle()
		d.Manager.Close()

		d.node = &aNode{}
		d.o.Node = d.node
		d.set(func() {
			d.says = func(ctx context.Context, _ string) (profiles.HelloResult, error) {
				<-ctx.Done()
				return profiles.HelloResult{}, errors.New("no answer")
			}
		})
		d.Manager = New(d.o)
		if got := d.node.kinds(); !slices.Equal(got, []string{"goose", "cline"}) {
			t.Errorf("before the first check the node has %v", got)
		}
		d.stands(t, "goose", contract.AgentReady, "")
		d.Start()
		t.Cleanup(d.Manager.Close)
		time.Sleep(contract.AgentStartTimeoutMs*time.Millisecond + time.Second)
		d.stands(t, "goose", contract.AgentReady, "") // one failure is none
		time.Sleep(5 * time.Minute)
		d.stands(t, "goose", contract.AgentFailed, contract.ProblemNoAnswer)
		d.set(func() { d.says = good })
		d.Want([]string{"goose", "cline"}, true)
		settle()
		d.stands(t, "goose", contract.AgentReady, "")
	})
}

// A start that was cut in an install goes on with it.
func TestCutInstall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		d.install = func(ctx context.Context, _ string) error { <-ctx.Done(); return ctx.Err() }
		d.start(t)
		d.Want([]string{"goose"}, false)
		settle()
		d.Manager.Close() // in the middle
		d.set(func() { d.install = func(context.Context, string) error { time.Sleep(time.Second); return nil } })
		d.start(t)
		d.stands(t, "goose", contract.AgentInstalling, "")
		time.Sleep(time.Second)
		settle()
		d.stands(t, "goose", contract.AgentReady, "")
	})
}

// Forty agents, more than an owner can add: all are set up, one after another, and one that fails holds up no other.
func TestFortyAgents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		var kinds []string
		for _, l := range contract.AgentList() {
			if len(kinds) < 40 {
				kinds = append(kinds, l.Kind)
			}
		}
		for len(kinds) < 40 {
			kinds = append(kinds, "unknown"+strings.Repeat("x", len(kinds)-len(contract.AgentList())+1)) // this version does not know them
		}
		d.install = func(_ context.Context, kind string) error {
			time.Sleep(time.Second)
			if kind == kinds[0] {
				return failed(contract.ProblemDownloadFailed, "no")
			}
			return nil
		}
		d.start(t)
		d.Want(kinds, false)
		time.Sleep(50 * time.Second)
		if d.most != 1 {
			t.Errorf("%d installs at once", d.most)
		}
		for i, st := range d.Statuses(nil) {
			if st.Agent != kinds[i] {
				t.Fatalf("status %d is of %s, want %s", i, st.Agent, kinds[i])
			}
			if st.State == contract.AgentInstalling {
				t.Errorf("%s still waits", st.Agent)
			}
		}
		d.stands(t, kinds[0], contract.AgentFailed, contract.ProblemDownloadFailed)
		d.stands(t, kinds[1], contract.AgentReady, "")
	})
}

// jumping is a clock of the wall that somebody sets.
type jumping struct {
	contract.Clock
	mu sync.Mutex
	by time.Duration
}

func (c *jumping) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Clock.Now().Add(c.by)
}

func (c *jumping) jump(by time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.by += by
}

// A clock that jumps makes nobody wait for hours.
func TestClockJumps(t *testing.T) {
	for name, by := range map[string]time.Duration{"ahead": 40 * 24 * time.Hour, "back": -40 * 24 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newDevice(t)
				clock := &jumping{Clock: contract.SystemClock}
				d.o.Clock = clock
				d.install = func(context.Context, string) error { return failed(contract.ProblemDownloadFailed, "no") }
				d.start(t)
				d.Want([]string{"goose"}, false)
				time.Sleep(10 * time.Minute) // the third try comes in half an hour
				d.set(func() { d.install = func(context.Context, string) error { return nil } })
				clock.jump(by)
				time.Sleep(contract.RunnerHealthIntervalMs*time.Millisecond + time.Second)
				d.stands(t, "goose", contract.AgentReady, "")
			})
		})
	}
}

// What a hello says becomes one state and one code.
func TestHelloSays(t *testing.T) {
	version := func() string { l, _ := contract.ListedAgentOf("goose"); return l.Version }()
	for name, c := range map[string]struct {
		says    func(ctx context.Context, kind string) (profiles.HelloResult, error)
		state   contract.AgentState
		problem contract.AgentProblem
	}{
		"no answer in time": {func(ctx context.Context, _ string) (profiles.HelloResult, error) {
			<-ctx.Done()
			return profiles.HelloResult{}, errors.New("it took too long")
		}, contract.AgentFailed, contract.ProblemNoAnswer},
		"it ends at once": {func(context.Context, string) (profiles.HelloResult, error) {
			return profiles.HelloResult{}, errors.New("exit status 1")
		}, contract.AgentFailed, contract.ProblemNoAnswer},
		"another version": {func(context.Context, string) (profiles.HelloResult, error) {
			return profiles.HelloResult{Protocol: 1, Version: "0.0.1"}, errors.New("another")
		}, contract.AgentFailed, contract.ProblemWrongVersion},
		"no session": {func(context.Context, string) (profiles.HelloResult, error) {
			return profiles.HelloResult{Protocol: 1, Version: version}, errors.New("broken")
		}, contract.AgentFailed, contract.ProblemOther},
		"signed out": {func(context.Context, string) (profiles.HelloResult, error) {
			return profiles.HelloResult{Protocol: 1, NeedsSignIn: true}, nil
		}, contract.AgentNeedsSignIn, ""},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newDevice(t)
				d.says = c.says
				d.start(t)
				d.Want([]string{"goose"}, false)
				time.Sleep(contract.AgentStartTimeoutMs*time.Millisecond + time.Second)
				d.stands(t, "goose", c.state, c.problem)
			})
		})
	}
}

// He can sign in with the agent's own command, of which nothing tells: the agent is asked again, less often each time.
func TestSignsInWithoutLunafold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		d.says = func(context.Context, string) (profiles.HelloResult, error) {
			return profiles.HelloResult{Protocol: 1, NeedsSignIn: true}, nil
		}
		d.start(t)
		d.Want([]string{"goose"}, false)
		settle()
		time.Sleep(2 * time.Minute)
		if got := d.count(&d.hellos, "goose"); got != 2 {
			t.Errorf("%d hellos in two minutes, want 2", got)
		}
		time.Sleep(24 * time.Hour)
		d.stands(t, "goose", contract.AgentNeedsSignIn, "")
		if got := d.count(&d.hellos, "goose"); got < 10 || got > 16 {
			t.Errorf("%d hellos in a day, want one in about two hours", got)
		}
		d.set(func() { d.says = good })
		time.Sleep(pause(9) + contract.RunnerHealthIntervalMs*time.Millisecond)
		d.stands(t, "goose", contract.AgentReady, "")
		before := d.count(&d.hellos, "goose")
		time.Sleep(24 * time.Hour)
		if got := d.count(&d.hellos, "goose"); got != before {
			t.Errorf("a ready agent was asked %d times more", got-before)
		}
	})
}

// A device without a build of the agent says so and does not try again by itself.
func TestNoBuildHere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		d.install = func(context.Context, string) error { return failed(contract.ProblemNoBuild, "none") }
		d.start(t)
		d.Want([]string{"goose"}, false)
		time.Sleep(5 * time.Hour)
		d.stands(t, "goose", contract.AgentUnsupported, contract.ProblemNoBuild)
		if got := d.count(&d.installs, "goose"); got != 1 {
			t.Errorf("%d tries", got)
		}
	})
}

// While its server is being stopped nothing is set up or taken away, and all of it once the stop is taken back.
func TestAStopBeginsNoWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		var rests atomic.Bool
		d.o.Rests = rests.Load
		d.start(t)
		d.Want([]string{"goose"}, false)
		settle()
		rests.Store(true)
		d.Want([]string{"cline"}, false)
		time.Sleep(time.Hour)
		d.stands(t, "cline", contract.AgentInstalling, "")
		if got := d.node.kinds(); !slices.Equal(got, []string{"goose"}) || d.count(&d.installs, "cline") != 0 {
			t.Errorf("in a stop the node has %v, %d installs of cline", got, d.count(&d.installs, "cline"))
		}
		rests.Store(false)
		time.Sleep(contract.RunnerHealthIntervalMs*time.Millisecond + time.Second)
		d.stands(t, "cline", contract.AgentReady, "")
		if got := d.node.kinds(); !slices.Equal(got, []string{"cline"}) {
			t.Errorf("after it the node has %v", got)
		}
	})
}

// On Windows only Claude starts (DECISIONS.md D-434): nothing is downloaded for an agent that could not run.
func TestNoAgentButClaudeOnWindows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		d.o.System = "windows-x64"
		own := []byte(`{"name":"Mine","command":["C:\\mine\\mine.exe","acp"],"modesThatAsk":["ask"]}`)
		if err := errors.Join(os.MkdirAll(d.o.Own, 0o700), os.WriteFile(filepath.Join(d.o.Own, "mine.json"), own, 0o600)); err != nil {
			t.Fatal(err)
		}
		d.start(t)
		d.Want([]string{"goose", "opencode"}, false)
		time.Sleep(5 * time.Hour)
		for _, kind := range []string{"goose", "opencode", "mymine"} {
			d.stands(t, kind, contract.AgentUnsupported, contract.ProblemNoBuild)
		}
		if d.mu.Lock(); len(d.installs) != 0 || len(d.hellos) != 0 {
			t.Errorf("installs %v, first starts %v", d.installs, d.hellos)
		}
		d.mu.Unlock()
		if got := d.node.kinds(); len(got) != 0 {
			t.Errorf("the node has %v", got)
		}
	})
}

// The first session of a day has the agent checked beside it, the second does not.
func TestFirstSessionOfADay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		d.start(t)
		d.Want([]string{"goose"}, false)
		settle()
		before := d.count(&d.hellos, "goose")
		d.started("goose", false)
		settle()
		if got := d.count(&d.hellos, "goose"); got != before {
			t.Errorf("a check on the day of the last one: %d", got-before)
		}
		time.Sleep(25 * time.Hour)
		if got := d.count(&d.hellos, "goose"); got != before {
			t.Errorf("a check of an agent that nobody used: %d", got-before)
		}
		for range 2 {
			d.started("goose", false)
			settle()
		}
		if got := d.count(&d.hellos, "goose"); got != before+1 {
			t.Errorf("%d checks on a new day, want 1", got-before)
		}
		d.started("goose", true) // its copy is gone
		settle()
		if got := d.count(&d.installs, "goose"); got < 2 {
			t.Error("a missing copy was not installed again")
		}
	})
}

// A new version of Lunafold brings other pins: the agent is set up again, and not under a session that runs.
func TestNewPins(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		d.start(t)
		d.Want([]string{"goose"}, false)
		settle()
		d.set(func() { d.more = []string{"other.js"} })
		d.node.runs("goose", true)
		d.started("goose", true)
		settle()
		d.stands(t, "goose", contract.AgentReady, "")
		if got := readFile(d.o.State).Agents[0].Argv; len(got) != 1 {
			t.Errorf("it changed under a session: %v", got)
		}
		d.node.runs("goose", false)
		time.Sleep(2 * time.Minute)
		if got := readFile(d.o.State).Agents[0].Argv; len(got) != 2 || !slices.Equal(d.node.kinds(), []string{"goose"}) {
			t.Errorf("after the session: %v, the node has %v", got, d.node.kinds())
		}
	})
}

// The person's own file is his yes: the agent comes with the file and goes with it, and a wrong file says so.
func TestOwnFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		d.start(t)
		d.Want([]string{"goose"}, false)
		settle()
		file := filepath.Join(d.o.Own, "tester.json")
		write := func(text string) {
			t.Helper()
			if err := errors.Join(os.MkdirAll(d.o.Own, 0o700), os.WriteFile(file, []byte(text), 0o600)); err != nil {
				t.Fatal(err)
			}
			time.Sleep(contract.AgentScanMs*time.Millisecond + contract.RunnerHealthIntervalMs*time.Millisecond + time.Second)
		}
		write(`{"name":"Tester","command":["/opt/tester/run","acp"],"modesThatAsk":["ask"],"login":["/opt/tester/run","login"]}`)
		d.stands(t, "mytester", contract.AgentReady, "")
		if st := d.status(t, "mytester"); st.Name != "Tester" || !slices.Equal(st.PhoneModes, []string{"ask"}) || len(st.SignIn) != 1 || st.SignIn[0].ID != OwnLogin {
			t.Errorf("status %+v", st)
		}
		write(`{"name":"Tester"`)
		d.stands(t, "mytester", contract.AgentFailed, contract.ProblemOwnFileWrong)
		d.Want([]string{"goose"}, false)
		settle()
		d.stands(t, "mytester", contract.AgentFailed, contract.ProblemOwnFileWrong) // no list takes it away
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		time.Sleep(contract.AgentScanMs*time.Millisecond + contract.RunnerHealthIntervalMs*time.Millisecond + time.Second)
		if got := d.Statuses(nil); len(got) != 1 || slices.Contains(d.node.kinds(), "mytester") {
			t.Errorf("without its file: %+v, the node has %v", got, d.node.kinds())
		}
	})
}

// A sign-in in a window: the command says how far it is, and the agent is asked again once it worked.
func TestSignInInAWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDevice(t)
		d.says = func(context.Context, string) (profiles.HelloResult, error) {
			return profiles.HelloResult{Protocol: 1, NeedsSignIn: true}, nil
		}
		d.start(t)
		kind, way := terminalWay(t)
		d.Want([]string{kind}, false)
		settle()
		d.stands(t, kind, contract.AgentNeedsSignIn, "")
		if err := d.SignIn(t.Context(), kind, "no-such-way", ""); !contract.IsCode(err, contract.CodeInvalidRequest) {
			t.Errorf("a way that is not there: %v", err)
		}
		signing := func() bool { s := d.status(t, kind).SigningIn; return s != nil && *s }
		mark := MarkPath(d.o.State, kind, "")
		say := func(state string) {
			t.Helper()
			if err := WriteMark(mark, state, time.Now()); err != nil {
				t.Fatal(err)
			}
			time.Sleep(contract.RunnerHealthIntervalMs*time.Millisecond + time.Second)
		}
		for _, end := range []string{MarkFailed, MarkStopped, MarkDone} {
			if err := d.SignIn(t.Context(), kind, way, ""); err != nil {
				t.Fatal(err)
			}
			if err := d.SignIn(t.Context(), kind, way, ""); !contract.IsCode(err, contract.CodeInvalidState) {
				t.Errorf("a second one beside it: %v", err)
			}
			if say(MarkRunning); !signing() {
				t.Errorf("before %s: it does not say that it runs", end)
			}
			if end == MarkDone {
				d.set(func() { d.says = good })
			}
			if say(end); signing() {
				t.Errorf("after %s: it still runs", end)
			}
			switch end {
			case MarkFailed, MarkStopped: // what failed before still stands
				d.stands(t, kind, contract.AgentNeedsSignIn, contract.ProblemSignInFailed)
			case MarkDone:
				d.stands(t, kind, contract.AgentReady, "")
			}
		}
		if want := []string{"agent", "login", kind, "--with=" + way}; len(d.windows) != 3 || !slices.Equal(d.windows[0], want) {
			t.Errorf("windows %v, want three of %v", d.windows, want)
		}
		if !slices.Equal(d.signedIn, []string{kind}) {
			t.Errorf("worked: %v", d.signedIn)
		}

		// A window that nobody used ends by itself.
		if err := d.SignIn(t.Context(), kind, way, ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(contract.AgentSignInTimeoutMs*time.Millisecond + 2*contract.RunnerHealthIntervalMs*time.Millisecond)
		if signing() {
			t.Error("a window without a sign-in still counts")
		}
		// And one for a server that this computer added.
		if err := d.SignIn(t.Context(), kind, way, "dev_SERVER"); err != nil {
			t.Fatal(err)
		}
		if got := d.windows[len(d.windows)-1]; !slices.Equal(got[len(got)-2:], []string{"--on", "user@gpu-box"}) || signing() {
			t.Errorf("for a server: %v", got)
		}
		if err := d.SignIn(t.Context(), kind, way, "dev_OTHER"); !contract.IsCode(err, contract.CodeInvalidRequest) {
			t.Errorf("for a server of another computer: %v", err)
		}
		// Kind and way come from the router: only what this version knows gets into a command line.
		for _, bad := range [][2]string{{kind, "x; touch y"}, {"$(touch y)", way}, {"claude", way}} {
			if err := d.SignIn(t.Context(), bad[0], bad[1], "dev_SERVER"); !contract.IsCode(err, contract.CodeInvalidRequest) {
				t.Errorf("%q: %v", bad, err)
			}
		}
	})
}

// terminalWay is an agent of the list with a sign-in in a terminal.
func terminalWay(t *testing.T) (kind, way string) {
	t.Helper()
	for _, l := range contract.AgentList() {
		for _, w := range Ways(l.Profile(), contract.DeviceLaptop) {
			if w.Where == contract.OpensTerminal {
				return l.Kind, w.ID
			}
		}
	}
	t.Fatal("no agent of the list signs in in a terminal")
	return "", ""
}

// Every way to sign in fits into a status, and a server has none that needs a browser of its own.
func TestWays(t *testing.T) {
	ps := contract.AgentProfiles()
	for _, l := range contract.AgentList() {
		ps = append(ps, l.Profile())
	}
	for _, p := range ps {
		for _, on := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
			for _, w := range Ways(p, on) {
				if w.ID == "" || len([]rune(w.ID)) > contract.DisplayNameMaxChars || w.Name == "" || len([]rune(w.Name)) > contract.DisplayNameMaxChars || on == contract.DeviceMachine && w.Where != contract.OpensTerminal {
					t.Errorf("%s on a %s: %+v", p.Kind, on, w)
				}
			}
		}
	}
}

// A key goes to the agent that it was given for, and to no other: not even to one that knows a variable of that name.
func TestAKeyIsForItsAgent(t *testing.T) {
	store := fakes.NewSecrets()
	for account, key := range map[contract.KeychainAccount]string{
		contract.AgentKeyAccount("gemini", "GEMINI_API_KEY"):   "FAKE-gemini-key-0123456789",
		contract.AgentKeyAccount("opencode", "OPENAI_API_KEY"): "sk-FAKE-openai-key-0123456789",
	} {
		if err := store.Set(t.Context(), account, key); err != nil {
			t.Fatal(err)
		}
	}
	var kept []string
	keys := KeysFrom(store, func(v []string) { kept = append(kept, v...) })
	for kind, want := range map[string]string{"gemini": "GEMINI_API_KEY", "opencode": "OPENAI_API_KEY"} {
		p, _ := profileOf(kind)
		if got := keys(t.Context(), p); len(got) != 1 || got[want] == "" || !slices.Contains(kept, got[want]) {
			t.Errorf("%s gets %d keys", kind, len(got))
		}
	}
	for _, l := range contract.AgentList() {
		if got := keys(t.Context(), l.Profile()); len(got) != 0 {
			t.Errorf("%s gets a key of another agent", l.Kind)
		}
	}
	if got := keys(t.Context(), contract.AgentProfile{Kind: "mygemini", Own: &contract.OwnAgentProfile{}}); len(got) != 0 {
		t.Error("an agent of a file gets a key")
	}

	// At a start of the daemon they are kept out of what this device sends, before any agent runs.
	d := newDevice(t)
	d.o.Keys = keys
	d.Manager = New(d.o)
	d.Want([]string{"gemini"}, false)
	d.Close()
	kept = nil
	New(d.o).Close()
	if !slices.Equal(kept, []string{"FAKE-gemini-key-0123456789"}) {
		t.Errorf("%d keys are kept out from the start", len(kept))
	}
}
