//go:build !windows

package serverpower

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/machinepower"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/machinepower/fakecloud"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wakelan"
)

const (
	machine = "dev_01m3f0e8y8fyaaajtar921sh8d"
	another = "dev_01m3f0e8y8fyaaajtar921sh8e"
	secret  = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
)

// The address of the stand-ins' server, and one of a server that the stand-ins do not have.
var (
	here      = netip.MustParseAddr("203.0.113.7")
	elsewhere = netip.MustParseAddr("198.51.100.9")
)

// The test program itself is the stand-in when it is called by the name of a provider's tool. One call at a time, since
// two computers can use the same account here.
func TestMain(m *testing.M) {
	if !fakecloud.Named(os.Args[0]) {
		os.Exit(m.Run())
	}
	args := os.Args[1:]
	if !slices.Equal(args, []string{"hang"}) {
		lock, err := os.OpenFile(filepath.Join(os.Getenv("HOME"), "lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil || syscall.Flock(int(lock.Fd()), syscall.LOCK_EX) != nil {
			os.Exit(97)
		}
	}
	if len(args) > 1 && (args[0] == "iam" || args[1] == "describe-volumes") {
		os.Exit(iam(args))
	}
	os.Exit(fakecloud.Main())
}

// rig is a computer with a home folder, the stand-ins of every tool and a router that keeps one key.
type rig struct {
	*Service
	t       *testing.T
	o       Options
	home    string // of the account at the provider: two computers can share one
	bin     string
	seen    int // bytes of the stand-ins' log
	reached []netip.Addr
	skew    atomic.Int64 // what this computer's wall clock is ahead of the router's
	knows   atomic.Bool  // whether there was a welcome
	log     lockedBuffer
	answers chan any
	told    chan []contract.PowerAdopted
	put     func(context.Context, contract.StartKeyRequest) error
	state   func(context.Context) (contract.StartKeyStatus, error)
	woken   chan time.Time
	where   wakelan.Where
}

type lockedBuffer struct {
	sync.Mutex
	bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.Lock()
	defer b.Unlock()
	return b.Buffer.Write(p)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newRig(t *testing.T, cloud fakecloud.Cloud) *rig { return rigAt(t, t.TempDir(), cloud) }

func rigAt(t *testing.T, home string, cloud fakecloud.Cloud) *rig {
	t.Helper()
	g := &rig{
		t: t, home: home, bin: t.TempDir(), reached: []netip.Addr{here}, answers: make(chan any, 100),
		told: make(chan []contract.PowerAdopted, 100), woken: make(chan time.Time, 10), where: wakelan.Yes,
	}
	self, err := os.Executable()
	must(t, err)
	for _, tool := range []string{"aws", "gcloud", "az", "hcloud", "doctl"} {
		must(t, os.Symlink(self, filepath.Join(g.bin, tool)))
	}
	g.set(cloud)
	g.knows.Store(true)
	g.o = Options{
		Dir: t.TempDir(), Environ: []string{"HOME=" + home, "PATH=" + g.bin}, Linked: func() []string { return nil },
		Redact:   func(s string) string { s, _ = agentstate.RedactText(s); return s },
		Reached:  func(context.Context) []netip.Addr { return g.reached },
		Offset:   func() (time.Duration, bool) { return -time.Duration(g.skew.Load()), g.knows.Load() },
		Send:     func(v any) error { g.answers <- v; return nil },
		Adopted:  func(l []contract.PowerAdopted) { g.told <- l },
		PutKey:   func(ctx context.Context, _ string, k contract.StartKeyRequest) error { return g.put(ctx, k) },
		KeyState: func(ctx context.Context, _ string) (contract.StartKeyStatus, error) { return g.state(ctx) },
		Log:      slog.New(slog.NewTextHandler(&g.log, nil)),
		Now:      func() time.Time { return time.Now().Add(time.Duration(g.skew.Load())) },
	}
	g.restart()
	t.Cleanup(func() {
		ctx, end := context.WithTimeout(context.Background(), 30*time.Second)
		defer end()
		g.BeforeSleep(ctx)
	})
	return g
}

// restart is a new daemon on the same computer.
func (g *rig) restart() {
	g.Service = New(g.o)
	g.askEvery, g.askFor = 10*time.Millisecond, 100*time.Millisecond
	g.atHome = func(contract.HostCard) wakelan.Where { return g.where }
	g.wake = func(_ context.Context, _ contract.HostCard, until time.Time) error { g.woken <- until; return nil }
}

func (g *rig) set(cloud fakecloud.Cloud) {
	g.t.Helper()
	raw, err := json.Marshal(cloud)
	must(g.t, err)
	must(g.t, os.WriteFile(filepath.Join(g.home, "fakecloud.json"), raw, 0o600))
}

func (g *rig) cloud() (c fakecloud.Cloud) {
	g.t.Helper()
	raw, err := os.ReadFile(filepath.Join(g.home, "fakecloud.json"))
	must(g.t, err)
	must(g.t, json.Unmarshal(raw, &c))
	return c
}

// commands are the runs of the stand-ins since the last time.
func (g *rig) commands() []string {
	raw, _ := os.ReadFile(filepath.Join(g.home, "fakecloud.log"))
	lines := string(raw[g.seen : bytes.LastIndexByte(raw, '\n')+1])
	g.seen += len(lines)
	var out []string
	for line := range strings.Lines(lines) {
		var c fakecloud.Call
		must(g.t, json.Unmarshal([]byte(line), &c))
		if !slices.Equal(c.Args, []string{"hang"}) { // what a tool that hangs started itself
			out = append(out, c.Tool+" "+strings.Join(c.Args, " "))
		}
	}
	return out
}

// look is what Run does with a list of servers, once.
func (g *rig) look(p ...contract.PowerPlan) {
	g.list(p...)
	g.lookForAll(context.Background())
}

func (g *rig) list(plans ...contract.PowerPlan) {
	list := []contract.PowerServer{}
	for _, p := range plans {
		list = append(list, contract.PowerServer{Name: "gpu-box", Plan: p})
	}
	g.Servers(list, nil)
}

// adopt makes this computer the one that runs p.
func (g *rig) adopt(p contract.PowerPlan) {
	g.t.Helper()
	g.look(p)
	if got := g.Adopted(); !slices.Contains(got, contract.PowerAdopted{MachineID: p.MachineID, PlanHash: p.Hash()}) {
		g.t.Fatalf("not adopted: %v\n%s", got, g.log.String())
	}
	g.commands()
}

func answer[T any](g *rig) T {
	g.t.Helper()
	select {
	case v := <-g.answers:
		if got, ok := v.(T); ok {
			return got
		}
		g.t.Fatalf("the answer is a %T", v)
	case <-time.After(time.Minute):
		g.t.Fatal("no answer")
	}
	panic("unreachable")
}

// order runs one order and gives its answer.
func (g *rig) order(p contract.PowerPlan, a contract.PowerAction) contract.PowerResult {
	g.t.Helper()
	o := newOrder(p, a)
	g.Order(o)
	got := answer[contract.PowerOrderResult](g)
	if got.OrderID != o.OrderID || got.Result.MachineID != p.MachineID || got.Result.Action != a {
		g.t.Errorf("the answer to another order: %+v", got)
	}
	return got.Result
}

// newOrder is by the router's clock, which is this Mac's own; it carries the owner's yes to an erase.
func newOrder(p contract.PowerPlan, a contract.PowerAction) contract.PowerOrder {
	now := time.Now()
	return contract.PowerOrder{
		OrderID: contract.NewID(contract.IDPrefixPowerOrder, now), MachineID: p.MachineID, Action: a, PlanHash: p.Hash(),
		EraseOK: a == contract.PowerStop, NotAfter: now.UnixMilli() + contract.PowerOrderTtlMs,
	}
}

func plan(t *testing.T, name string) (p contract.PowerPlan) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", "power", "PowerPlan."+name+".json"))
	must(t, err)
	must(t, json.Unmarshal(raw, &p))
	return p
}

// A server at each provider is found and adopted in the background, then read, started and stopped by orders.
func TestEveryProvider(t *testing.T) {
	for name, words := range map[string][2]string{
		"aws": {"running", "stopped"}, "gcp": {"RUNNING", "TERMINATED"}, "azure": {"VM running", "VM deallocated"},
		"hetzner": {"running", "off"}, "digitalocean": {"active", "off"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, p := newRig(t, fakecloud.Cloud{State: words[0]}), plan(t, name)
			ctx, stop := context.WithCancel(context.Background())
			ended := make(chan struct{})
			go func() { g.Run(ctx); close(ended) }()
			g.list(p)
			select {
			case got := <-g.told:
				if want := []contract.PowerAdopted{{MachineID: machine, PlanHash: p.Hash()}}; !reflect.DeepEqual(got, want) {
					t.Errorf("told %v, want %v", got, want)
				}
			case <-time.After(time.Minute):
				t.Fatalf("not adopted:\n%s", g.log.String())
			}
			if got := g.cloud(); got.Tag != machine {
				t.Errorf("the tag is %q", got.Tag)
			}
			if got := g.order(p, "read"); got.Class != "ok" || got.State != "running" {
				t.Errorf("read: %+v", got)
			}
			if got := g.order(p, "stop"); got.Class != "ok" || g.cloud().State != words[1] {
				t.Errorf("stop: %+v, the server is %s", got, g.cloud().State)
			}
			if got := g.order(p, "start"); got.Class != "ok" || g.cloud().State != words[0] {
				t.Errorf("start: %+v, the server is %s", got, g.cloud().State)
			}
			stop()
			<-ended
		})
	}
}

// At home a packet starts the server, and only a computer that is on its network for sure adopts it.
func TestHome(t *testing.T) {
	t.Parallel()
	g, p := newRig(t, fakecloud.Cloud{}), plan(t, "home")
	g.where = wakelan.Maybe
	g.look(p)
	if got := g.Adopted(); len(got) != 0 {
		t.Errorf("adopted from a network that only looks the same: %v", got)
	}
	if q, err := g.Say(context.Background(), contract.PowerServer{Plan: p}); q != (Question{}) || powerError(err).Class != "unreachable" {
		t.Errorf("Say: %+v %v", q, err)
	}
	g.where = wakelan.Yes
	g.skew.Add(int64(time.Hour))
	g.adopt(p)
	o := newOrder(p, "start")
	g.Order(o)
	if got := answer[contract.PowerOrderResult](g).Result; got.Class != "ok" {
		t.Errorf("start: %+v", got)
	}
	if until, want := <-g.woken, time.UnixMilli(o.NotAfter).Add(time.Hour); !until.Equal(want) {
		t.Errorf("a packet until %s, want %s by this computer's clock", until, want)
	}
	if got := g.order(p, "stop"); got.Class != "no_way" {
		t.Errorf("stop: %+v", got)
	}
	// A packet that the sleep stopped is no answer about the network.
	g.wake = func(ctx context.Context, _ contract.HostCard, _ time.Time) error {
		g.woken <- time.Time{}
		<-ctx.Done()
		return contract.PowerError{Class: "unreachable", Message: "context canceled"}
	}
	g.Order(newOrder(p, "start"))
	<-g.woken
	g.BeforeSleep(context.Background())
	if got := answer[contract.PowerOrderResult](g).Result; got.Class != "timeout" {
		t.Errorf("a packet and a sleep: %+v", got)
	}
	if ran := g.commands(); len(ran) != 0 {
		t.Errorf("ran %q", ran)
	}
}

// Without a tool or a sign-in nothing is adopted and the terminal can say why; an hour later it is tried again.
func TestNoSignIn(t *testing.T) {
	out := fakecloud.Reply{Exit: 253, Stderr: "aws: [ERROR]: An error occurred (NoCredentials): Unable to locate credentials. You can configure credentials by running \"aws login\"."}
	ctx := context.Background()
	t.Run("no tool", func(t *testing.T) {
		t.Parallel()
		g, p := newRig(t, fakecloud.Cloud{State: "running"}), plan(t, "aws")
		tool := filepath.Join(g.bin, "aws")
		must(t, os.Rename(tool, tool+".away"))
		g.look(p)
		if _, err := g.Say(ctx, contract.PowerServer{Plan: p}); !reflect.DeepEqual(err, contract.PowerError{Class: "no_tool", Message: "aws"}) {
			t.Errorf("Say: %v", err)
		}
		must(t, os.Rename(tool+".away", tool))
		g.skew.Add(int64(time.Hour - time.Minute))
		if wait := g.lookForAll(ctx); len(g.Adopted()) != 0 || wait <= 0 || wait > time.Minute {
			t.Errorf("looked again within the hour: %v, the next look in %s", g.Adopted(), wait)
		}
		g.skew.Add(int64(time.Minute))
		g.adopt(p)
	})
	t.Run("signed out", func(t *testing.T) {
		t.Parallel()
		g, p := newRig(t, fakecloud.Cloud{State: "running", Blind: map[string]fakecloud.Reply{"": out}}), plan(t, "aws")
		g.look(p)
		if _, err := g.Say(ctx, contract.PowerServer{Plan: p}); powerError(err).Class != "not_signed_in" || len(g.Adopted()) != 0 {
			t.Errorf("Say: %v, adopted %v", err, g.Adopted())
		}
		// The owner signs in and asks: nothing is left to ask him.
		g.set(fakecloud.Cloud{State: "running"})
		if q, err := g.Say(ctx, contract.PowerServer{Plan: p}); q != (Question{}) || err != nil || len(g.Adopted()) != 1 {
			t.Errorf("Say after the sign-in: %+v %v, adopted %v", q, err, g.Adopted())
		}
		// Signed out later: the order says so.
		g.set(fakecloud.Cloud{State: "running", Tag: machine, Blind: map[string]fakecloud.Reply{"": out}})
		if got := g.order(p, "stop"); got.Class != "not_signed_in" {
			t.Errorf("stop: %+v", got)
		}
	})
	t.Run("the second sign-in", func(t *testing.T) {
		t.Parallel()
		g, p := newRig(t, fakecloud.Cloud{State: "running", SignIns: []string{"home", "work"}, Blind: map[string]fakecloud.Reply{"": out, "home": out}}), plan(t, "aws")
		g.adopt(p)
		if got := g.order(p, "stop"); got.Class != "ok" {
			t.Errorf("stop: %+v", got)
		}
		if ran := g.commands(); len(ran) != 2 || !strings.Contains(ran[1], " stop-instances ") || !strings.Contains(ran[1], " --profile work ") {
			t.Errorf("ran %q", ran)
		}
	})
}

// A router in the wrong hands names another server of the owner's, one that exists and whose address it knows. Nothing at
// the provider changes, whatever it sends.
func TestAnotherServerOfTheAccount(t *testing.T) {
	for name, c := range map[string]struct {
		tag     string
		reached []netip.Addr
		class   contract.PowerClass // of the look
	}{
		"no tag":                                 {"", []netip.Addr{elsewhere}, "not_adopted"},
		"no address of its own":                  {"", nil, "not_adopted"},
		"the tag of another machine":             {another, []netip.Addr{elsewhere}, "not_tagged"},
		"the tag of another machine, seen there": {another, []netip.Addr{here}, "not_tagged"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, p := context.Background(), plan(t, "aws")
			owner := p
			owner.MachineID = another // whose server it is; the router knows that machine
			g := newRig(t, fakecloud.Cloud{State: "running", Tag: c.tag, Server: owner.ServerTag()})
			before := g.cloud()
			g.reached = c.reached
			g.list(p, owner)
			_, err := g.adoptOnce(ctx, p)
			if powerError(err).Class != c.class {
				t.Errorf("the look: %v, want %s", err, c.class)
			}
			for range 2 { // a later look finds nothing else
				g.lookForAll(ctx)
				g.skew.Add(int64(2 * time.Hour))
			}
			for _, a := range []contract.PowerAction{"read", "stop", "start"} {
				if got := g.order(p, a); got.Class != "not_adopted" {
					t.Errorf("%s: %+v", a, got)
				}
			}
			g.Key(newKey(p, "make"))
			if got := answer[contract.KeyOrderResult](g); got.Class != "not_adopted" {
				t.Errorf("a key: %+v", got)
			}
			if err := g.Confirm(ctx, contract.PowerServer{Plan: p}, Question{Name: "gpu-box", Place: place(p, "gpu-box")}); powerError(err).Class != c.class {
				t.Errorf("a yes to another name: %v", err)
			}
			if err := g.Confirm(ctx, contract.PowerServer{Plan: p}, Question{Place: place(p, "")}); powerError(err).Class != c.class {
				t.Errorf("a yes to no name: %v", err)
			}
			for _, ran := range g.commands() {
				if !strings.Contains(ran, " describe-instances ") && !strings.Contains(ran, " list-profiles") && !strings.Contains(ran, "Key=lunafold,Value="+another+" ") {
					t.Errorf("ran %q", ran)
				}
			}
			if after := g.cloud(); !reflect.DeepEqual(after, before) || g.runner.Known()[machine] != "" {
				t.Errorf("the server is %+v, was %+v; adopted %v", after, before, g.Adopted())
			}
		})
	}
}

func (g *rig) adoptOnce(ctx context.Context, p contract.PowerPlan) (machinepower.View, error) {
	return g.Service.adopt(ctx, p, machinepower.Proof{})
}

// What Lunafold cannot know itself the owner answers once, in the terminal.
func TestTheOwnersAnswer(t *testing.T) {
	ctx, question := context.Background(), Question{Name: "build-box", Place: "i-0123456789abcdef0, us-east-1", Provider: "aws"}
	t.Run("a server that only he knows", func(t *testing.T) {
		t.Parallel()
		g, p := newRig(t, fakecloud.Cloud{State: "running"}), plan(t, "aws")
		g.reached = nil
		if q, err := g.Say(ctx, contract.PowerServer{Plan: p}); q != question || err != nil || len(g.Adopted()) != 0 {
			t.Errorf("Say: %+v %v", q, err)
		}
		must(t, g.Confirm(ctx, contract.PowerServer{Plan: p}, question))
		if q, err := g.Say(ctx, contract.PowerServer{Plan: p}); q != (Question{}) || err != nil || g.cloud().Tag != machine {
			t.Errorf("Say after the yes: %+v %v", q, err)
		}
	})
	t.Run("a copy of the server", func(t *testing.T) {
		t.Parallel()
		g, older := newRig(t, fakecloud.Cloud{State: "running"}), plan(t, "aws")
		g.adopt(older)
		copied := older
		copied.ID = "i-0fedcba9876543210" // the stand-in answers to this id too, with the copied tag
		g.reached = []netip.Addr{elsewhere}
		g.look(copied)
		if got := g.order(copied, "stop"); got.Class != "not_adopted" {
			t.Errorf("a copy was stopped: %+v", got)
		}
		if q, err := g.Say(ctx, contract.PowerServer{Plan: copied}); q.Name != "build-box" || q.Place != "i-0fedcba9876543210, us-east-1" || err != nil {
			t.Errorf("Say: %+v %v", q, err)
		}
	})
	t.Run("a server that was added again", func(t *testing.T) {
		t.Parallel()
		g, p := newRig(t, fakecloud.Cloud{State: "running", Tag: another}), plan(t, "aws")
		g.reached = nil
		// Before the router said anything the other machine counts as there.
		if _, err := g.Say(ctx, contract.PowerServer{Plan: p}); powerError(err) != (contract.PowerError{Class: "not_tagged", Message: "the server belongs to the machine " + another}) {
			t.Errorf("Say: %v", err)
		}
		g.look(p)
		if q, err := g.Say(ctx, contract.PowerServer{Plan: p}); q != question || err != nil || g.cloud().Tag != another {
			t.Errorf("Say: %+v %v", q, err)
		}
		must(t, g.Confirm(ctx, contract.PowerServer{Plan: p}, question))
		if g.cloud().Tag != machine {
			t.Errorf("the tag is %q", g.cloud().Tag)
		}
	})
}

// Two computers of the owner's adopt a server at the same moment. A third that never saw the address finds the tag.
func TestTwoComputers(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	first, second := rigAt(t, home, fakecloud.Cloud{State: "running"}), rigAt(t, home, fakecloud.Cloud{State: "running"})
	p := plan(t, "aws")
	var both sync.WaitGroup
	for _, g := range []*rig{first, second} {
		both.Go(func() { g.look(p) })
	}
	both.Wait()
	third := rigAt(t, home, first.cloud())
	third.reached = nil
	third.look(p)
	for i, g := range []*rig{first, second, third} {
		if len(g.Adopted()) != 1 {
			t.Errorf("computer %d did not adopt:\n%s", i+1, g.log.String())
		}
	}
	if got := third.order(p, "stop"); got.Class != "ok" || first.cloud().Tag != machine {
		t.Errorf("stop: %+v, tag %q", got, first.cloud().Tag)
	}
	if got := second.order(p, "read"); got.State != "stopped" {
		t.Errorf("read: %+v", got)
	}
}

// A computer that never saw the address looks before another one of his wrote the tag, and again an hour later.
func TestASecondLook(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	first, second, p := rigAt(t, home, fakecloud.Cloud{State: "running"}), rigAt(t, home, fakecloud.Cloud{State: "running"}), plan(t, "aws")
	second.reached = nil
	second.look(p)
	first.adopt(p)
	for i, wait := range []time.Duration{0, time.Hour} {
		second.skew.Add(int64(wait))
		second.lookForAll(context.Background())
		if len(second.Adopted()) != i {
			t.Errorf("adopted %s after the first look: %v", wait, second.Adopted())
		}
	}
}

// Once the owner removed a server, nothing runs for it on this computer any more, and its tag comes off.
func TestRemoved(t *testing.T) {
	ctx := context.Background()
	t.Run("a server", func(t *testing.T) {
		t.Parallel()
		g, p := newRig(t, fakecloud.Cloud{State: "running"}), plan(t, "aws")
		g.adopt(p)
		<-g.told
		g.Servers(nil, []string{machine, another})
		if got := <-g.told; len(got) != 0 {
			t.Errorf("told %v", got)
		}
		for _, a := range []contract.PowerAction{"read", "stop", "start"} {
			if got := g.order(p, a); got.Class != "not_adopted" {
				t.Errorf("%s: %+v", a, got)
			}
		}
		if got := g.key(p, "make"); got.Class != "not_adopted" {
			t.Errorf("a key: %+v", got)
		}
		if ran := g.commands(); len(ran) != 0 {
			t.Errorf("ran %q", ran)
		}
		g.restart()
		g.lookForAll(ctx)
		if c := g.cloud(); c.Tag != "" || c.Server != "" || c.State != "running" {
			t.Errorf("the server is %+v", c)
		}
		// A router in the wrong hands names it again: nothing there shows any more that it is his.
		g.reached = nil
		g.look(p)
		if got := g.order(p, "stop"); got.Class != "not_adopted" {
			t.Errorf("stop: %+v", got)
		}
	})
	t.Run("a server that he adds again", func(t *testing.T) {
		t.Parallel()
		g, p := newRig(t, fakecloud.Cloud{State: "running"}), plan(t, "aws")
		g.adopt(p)
		again := p
		again.MachineID = another
		g.Servers([]contract.PowerServer{{Name: "gpu-box", Plan: again}}, []string{machine})
		g.lookForAll(ctx)
		if got := g.Adopted(); len(got) != 1 || got[0].MachineID != another || g.cloud().Tag != another {
			t.Errorf("adopted %v, the tag is %q", got, g.cloud().Tag)
		}
	})
	t.Run("signed out", func(t *testing.T) {
		t.Parallel()
		g, p := newRig(t, fakecloud.Cloud{State: "running"}), plan(t, "aws")
		g.adopt(p)
		signedIn := g.cloud()
		out := signedIn
		out.Blind = map[string]fakecloud.Reply{"": {Exit: 253, Stderr: "aws: [ERROR]: An error occurred (NoCredentials): Unable to locate credentials."}}
		g.set(out)
		g.Servers(nil, []string{machine})
		g.lookForAll(ctx)
		g.set(signedIn)
		g.look(p) // the tag is still there, and it shows nothing any more
		if got := g.Adopted(); len(got) != 0 || g.cloud().Tag != machine {
			t.Errorf("adopted %v, the tag is %q", got, g.cloud().Tag)
		}
		g.list()
		g.skew.Add(int64(time.Hour))
		g.lookForAll(ctx)
		if tag := g.cloud().Tag; tag != "" {
			t.Errorf("an hour later the tag is %q", tag)
		}
	})
}

// The place tells two servers with one name from each other.
func TestPlace(t *testing.T) {
	for name, want := range map[string]string{
		"aws": "i-0123456789abcdef0, us-east-1", "gcp": "us-central1-a, example.com:build-farm", "azure": "Build_Farm(eu)",
		"hetzner": "42000001", "digitalocean": "386734086",
	} {
		if got := place(plan(t, name), "build-box"); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// New facts about the same server count for the next order; a plan of another one changes nothing here.
func TestNewFacts(t *testing.T) {
	t.Parallel()
	g, p := newRig(t, fakecloud.Cloud{State: "running"}), plan(t, "aws")
	p.LocalDisks = "no"
	g.adopt(p)
	p.LocalDisks = "yes"
	broken := p
	broken.MachineID = "--profile"
	g.list(p, broken)
	o := newOrder(p, "stop")
	o.EraseOK = false
	g.Order(o)
	if got := answer[contract.PowerOrderResult](g).Result; got.Class != "would_erase" || g.cloud().State != "running" {
		t.Errorf("stop: %+v", got)
	}
	if len(g.Service.list()) != 1 {
		t.Errorf("a plan that is not valid was kept")
	}
	g.list() // a machine that the router does not name is not forgotten
	if got := g.order(p, "stop"); got.Class != "ok" {
		t.Errorf("stop: %+v", got)
	}
}

// Whenever the computer goes to sleep, an order gets one answer and nothing runs after BeforeSleep.
func TestSleep(t *testing.T) {
	hang := fakecloud.Reply{Hang: true}
	for name, c := range map[string]struct {
		fails map[string]fakecloud.Reply
		runs  int // commands that began
	}{
		"during the read":  {map[string]fakecloud.Reply{"read": hang}, 1},
		"during the start": {map[string]fakecloud.Reply{"start": hang}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, p := newRig(t, fakecloud.Cloud{State: "stopped"}), plan(t, "aws")
			g.adopt(p)
			g.set(fakecloud.Cloud{State: "stopped", Tag: machine, Fails: c.fails})
			g.Order(newOrder(p, "start"))
			waiting := newOrder(p, "stop")
			for n := 0; n < c.runs; time.Sleep(5 * time.Millisecond) {
				n += len(g.commands())
			}
			g.Order(waiting) // waits for its turn
			g.BeforeSleep(context.Background())
			for range 2 {
				if got := answer[contract.PowerOrderResult](g).Result; got.Class != "timeout" || got.State != "unknown" {
					t.Errorf("%+v", got)
				}
			}
			// The system still leaves some seconds: an order that comes now does not begin.
			if got := g.order(p, "start"); got.Class != "timeout" {
				t.Errorf("an order between the word and the sleep: %+v", got)
			}
			if _, err := g.Say(context.Background(), contract.PowerServer{Plan: plan(t, "hetzner")}); powerError(err).Class != "timeout" {
				t.Errorf("a look between the word and the sleep: %v", err)
			}
			if ran := g.commands(); len(ran) != 0 {
				t.Errorf("ran %q", ran)
			}
			// Awake again: the same id has its answer, a new order runs.
			g.skew.Add(int64(3 * time.Hour))
			g.set(fakecloud.Cloud{State: "running", Tag: machine})
			g.Order(waiting)
			if got := answer[contract.PowerOrderResult](g).Result; got.Class != "timeout" || len(g.commands()) != 0 {
				t.Errorf("the same order after the wake: %+v", got)
			}
			if got := g.order(p, "stop"); got.Class != "ok" {
				t.Errorf("a new order after the wake: %+v", got)
			}
		})
	}
	t.Run("at any moment", func(t *testing.T) {
		t.Parallel()
		g, p := newRig(t, fakecloud.Cloud{State: "running"}), plan(t, "aws")
		g.adopt(p)
		for range 12 {
			g.Order(newOrder(p, "stop"))
			time.Sleep(rand.N(200 * time.Millisecond))
			g.BeforeSleep(context.Background())
			select {
			case v := <-g.answers:
				if r := v.(contract.PowerOrderResult).Result; r.Class != "ok" && r.Class != "already" && r.Class != "timeout" {
					t.Errorf("%+v", r)
				}
			default:
				t.Error("no answer before the sleep")
			}
			g.commands()
			time.Sleep(50 * time.Millisecond)
			if ran := g.commands(); len(ran) != 0 || len(g.answers) != 0 {
				t.Errorf("ran in the sleep: %q", ran)
			}
			g.skew.Add(int64(time.Hour))
		}
	})
	t.Run("during a look", func(t *testing.T) {
		t.Parallel()
		g, p := newRig(t, fakecloud.Cloud{State: "running", Fails: map[string]fakecloud.Reply{"read": hang}}), plan(t, "aws")
		g.list(p)
		looked := make(chan time.Duration)
		go func() { looked <- g.lookForAll(context.Background()) }()
		for len(g.commands()) == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		g.BeforeSleep(context.Background())
		if wait := <-looked; wait > time.Minute {
			t.Errorf("the next look is in %s", wait)
		}
		g.set(fakecloud.Cloud{State: "running"})
		g.skew.Add(int64(time.Minute))
		g.adopt(p) // it does not wait an hour for this one
	})
}

// An order's end is by the router's clock, and this computer's own can be an hour wrong.
func TestClock(t *testing.T) {
	for name, skew := range map[string]time.Duration{"an hour ahead": time.Hour, "an hour behind": -time.Hour} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, p := newRig(t, fakecloud.Cloud{State: "running"}), plan(t, "aws")
			g.adopt(p)
			g.skew.Store(int64(skew))
			late := newOrder(p, "stop")
			late.NotAfter = time.Now().Add(-time.Second).UnixMilli()
			g.Order(late)
			if got := answer[contract.PowerOrderResult](g).Result; got.Class != "timeout" || len(g.commands()) != 0 {
				t.Errorf("a late order: %+v", got)
			}
			if got := g.order(p, "stop"); got.Class != "ok" {
				t.Errorf("an order in time: %+v", got)
			}
			g.commands()
			g.knows.Store(false)
			if got := g.order(p, "start"); got.Class != "timeout" || len(g.commands()) != 0 {
				t.Errorf("an order before the router said its time: %+v", got)
			}
		})
	}
}

// An order id runs once, also when it comes twice at the same moment and after a new start of the daemon.
func TestOnce(t *testing.T) {
	t.Parallel()
	g, p := newRig(t, fakecloud.Cloud{State: "running"}), plan(t, "aws")
	g.adopt(p)
	o := newOrder(p, "stop")
	for range 5 {
		g.Order(o)
	}
	first := answer[contract.PowerOrderResult](g)
	g.BeforeSleep(context.Background()) // all five are through
	for len(g.answers) > 0 {
		if again := answer[contract.PowerOrderResult](g); again != first {
			t.Errorf("%+v, then %+v", first, again)
		}
	}
	g.skew.Add(int64(time.Minute))
	if ran := g.commands(); len(ran) != 2 {
		t.Errorf("ran %q", ran)
	}
	g.restart()
	g.Order(o)
	if again := answer[contract.PowerOrderResult](g); again != first || first.Result.Class != "ok" {
		t.Errorf("%+v, then %+v", first, again)
	}
	// The daemon ended in the middle of this one: nobody knows what the provider did.
	torn := newOrder(p, "start")
	_, _, err := g.claim(torn.OrderID)
	must(t, err)
	g.restart()
	for range 2 {
		g.Order(torn)
		if got := answer[contract.PowerOrderResult](g).Result; got.Class != "timeout" {
			t.Errorf("a torn order: %+v", got)
		}
	}
	if st, err := os.Stat(g.orderFile()); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", st, err)
	}
	// A day later the file has only the new one.
	g.skew.Add(int64(25 * time.Hour))
	g.order(p, "read")
	if orders, err := g.orders(); err != nil || len(orders) != 1 {
		t.Errorf("kept %v %v", orders, err)
	}
	// An id that cannot be written down does not run.
	g.commands()
	must(t, os.Remove(g.orderFile()))
	must(t, os.Mkdir(g.orderFile(), 0o700))
	if got := g.order(p, "start"); got.Class != "failed" || len(g.commands()) != 0 {
		t.Errorf("an order that is not written down: %+v", got)
	}
}

// The provider's words are redacted before they leave, and the log has none of them.
func TestWords(t *testing.T) {
	t.Parallel()
	key := "sk-ant-api03-" + strings.Repeat("abcDEF123_", 10)
	g, p := newRig(t, fakecloud.Cloud{State: "running"}), plan(t, "aws")
	g.adopt(p)
	g.set(fakecloud.Cloud{State: "running", Tag: machine, Fails: map[string]fakecloud.Reply{"stop": {Exit: 254, Stderr: "aws: [ERROR]: broken with " + key}}})
	if got := g.order(p, "stop"); got.Class != "failed" || !strings.HasPrefix(got.Message, "broken with ") || strings.Contains(got.Message, key) {
		t.Errorf("%+v", got)
	}
	raw, err := os.ReadFile(g.orderFile())
	must(t, err)
	if strings.Contains(string(raw), key) || strings.Contains(g.log.String(), "broken with") {
		t.Errorf("a secret or the tool's words are in\n%s\n%s", raw, g.log.String())
	}
}

// The address comes from setup's own record, through the owner's ssh configuration, and never from the router.
func TestReached(t *testing.T) {
	dir := t.TempDir()
	old := sshProgram
	sshProgram = filepath.Join(dir, "ssh")
	defer func() { sshProgram = old }()
	must(t, os.WriteFile(sshProgram, []byte("#!/bin/sh\n[ \"$1 $2 $3\" = '-G -- me@gpu' ] && printf 'user me\\nhostname gpu.example.com\\nport 22\\n'\n"), 0o700))
	names := resolver{
		"gpu.example.com": {here, netip.MustParseAddr("10.0.0.2"), netip.MustParseAddr("2001:db8:1::5"), netip.MustParseAddr("127.0.0.1")},
		"203.0.113.7":     {here},
	}
	for state, want := range map[string][]netip.Addr{
		`{"own":{"mode":"ssh","host":"me@gpu"}}`:           {here, netip.MustParseAddr("2001:db8:1::5")},
		`{"own":{"mode":"ssh","host":"root@203.0.113.7"}}`: {here}, // ssh says nothing about it
		`{"own":{"mode":"ssh","host":"nowhere"}}`:          nil,
		`{"own":{"mode":"ssh","host":"-Fevil"}}`:           nil,
		`{"own":{"mode":"oneliner"}}`:                      nil,
		`{"done":{}}`:                                      nil,
		`{"broken`:                                         nil,
	} {
		file := filepath.Join(dir, "setup-state.json")
		must(t, os.WriteFile(file, []byte(state), 0o600))
		if got := Reached(context.Background(), file, names); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", state, got, want)
		}
	}
	if got := Reached(context.Background(), filepath.Join(dir, "none"), names); got != nil {
		t.Errorf("no file: %v", got)
	}
}

type resolver map[string][]netip.Addr

func (r resolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if found := r[host]; found != nil {
		return slices.Clone(found), nil
	}
	return nil, errors.New("no such host")
}
