//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/machinepower/fakecloud"
)

// The test program itself is a provider's tool when it is called by the name of one.
func init() {
	if fakecloud.Named(os.Args[0]) {
		os.Exit(fakecloud.Main())
	}
}

// wait gives a slow machine a minute: a second device.status takes 6 s everywhere.
func wait(t *testing.T, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(time.Minute); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("condition not reached")
		}
	}
}

// movedClock is the system's clock, which a sleep can put on.
type movedClock struct {
	contract.Clock
	by *atomic.Int64
}

func (c movedClock) Now() time.Time { return c.Clock.Now().Add(time.Duration(c.by.Load())) }

// cloudEnv is a computer with stand-ins for the providers' tools and a server at one of them.
type cloudEnv struct {
	*env
	t     *testing.T
	home  string // of the stand-ins
	plan  contract.PowerPlan
	slept atomic.Int64
	// knows: the hub shows this computer as a way to stop and start the server once it has said that it adopted it.
	knows atomic.Bool
}

func newCloudEnv(t *testing.T, cloud fakecloud.Cloud) *cloudEnv {
	t.Helper()
	e := &cloudEnv{env: newEnv(t), t: t, home: t.TempDir()}
	bin := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"aws", "hcloud"} {
		if err := os.Symlink(self, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	e.opts.Env = []string{"HOME=" + e.home, "PATH=" + bin}
	e.opts.Clock = movedClock{contract.SystemClock, &e.slept}
	e.plan = e.example("aws")
	e.set(cloud)
	e.knows.Store(true)
	e.router.Handle("GET /v1/status", func(w http.ResponseWriter, _ *http.Request) {
		var out contract.DeploymentStatus
		mine := contract.MachineStatus{DeviceID: &e.plan.MachineID, Power: &contract.MachinePower{State: "on", By: []contract.PowerWay{}}}
		if e.knows.Load() && e.told() {
			mine.Power.By = append(mine.Power.By, contract.PowerByComputer)
		}
		// Another server came in first, and this computer can stop it already: that says nothing about the one that is meant.
		out.Machine = contract.MachineStatus{DeviceID: new("dev_other"), Power: &contract.MachinePower{State: "on", By: []contract.PowerWay{contract.PowerByComputer}}}
		out.Machines = []contract.MachineStatus{out.Machine, mine}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	return e
}

func (e *cloudEnv) example(name string) (p contract.PowerPlan) {
	e.t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", "power", "PowerPlan."+name+".json"))
	if err == nil {
		err = json.Unmarshal(raw, &p)
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *cloudEnv) set(cloud fakecloud.Cloud) {
	e.t.Helper()
	raw, err := json.Marshal(cloud)
	if err == nil {
		err = os.WriteFile(filepath.Join(e.home, "fakecloud.json"), raw, 0o600)
	}
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *cloudEnv) state() string {
	e.t.Helper()
	var c fakecloud.Cloud
	raw, err := os.ReadFile(filepath.Join(e.home, "fakecloud.json"))
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return c.State
}

// calls are the runs of the stand-ins whose arguments hold word.
func (e *cloudEnv) calls(word string) (out []fakecloud.Call) {
	raw, _ := os.ReadFile(filepath.Join(e.home, "fakecloud.log"))
	for line := range strings.Lines(string(raw)) {
		var c fakecloud.Call
		if json.Unmarshal([]byte(line), &c) == nil && slices.Contains(c.Args, word) {
			out = append(out, c)
		}
	}
	return out
}

// tagged is a server that another computer of the owner's has adopted already.
func (e *cloudEnv) tagged(state string) fakecloud.Cloud {
	return fakecloud.Cloud{State: state, Tag: e.plan.MachineID, Server: e.plan.ServerTag()}
}

func (e *cloudEnv) servers(plans ...contract.PowerPlan) {
	e.t.Helper()
	m := &contract.MachinePlansMsg{Servers: []contract.PowerServer{}}
	for _, p := range plans {
		m.Servers = append(m.Servers, contract.PowerServer{Name: "gpu-box", Plan: p})
	}
	if err := e.router.Push(m); err != nil {
		e.t.Fatal(err)
	}
}

// told: a device.status said that this computer adopted the server.
func (e *cloudEnv) told() bool {
	all := fakews.OfType[*contract.DeviceStatusMsg](e.router)
	return len(all) > 0 && slices.Contains(all[len(all)-1].Status.Powers, contract.PowerAdopted{MachineID: e.plan.MachineID, PlanHash: e.plan.Hash()})
}

func (e *cloudEnv) order(a contract.PowerAction) contract.PowerOrder {
	now := time.Now()
	return contract.PowerOrder{OrderID: contract.NewID(contract.IDPrefixPowerOrder, now), MachineID: e.plan.MachineID, Action: a,
		PlanHash: e.plan.Hash(), EraseOK: a == contract.PowerStop, NotAfter: now.UnixMilli() + contract.PowerOrderTtlMs}
}

func (e *cloudEnv) push(o contract.PowerOrder) {
	e.t.Helper()
	if err := e.router.Push(&contract.MachinePowerMsg{Order: o}); err != nil {
		e.t.Fatal(err)
	}
}

// result waits for the n-th answer to an order.
func (e *cloudEnv) result(o contract.PowerOrder, n int) contract.PowerResult {
	e.t.Helper()
	var got []contract.PowerResult
	wait(e.t, func() bool {
		got = nil
		for _, m := range fakews.OfType[*contract.MachinePowerResultMsg](e.router) {
			if m.Result.OrderID == o.OrderID {
				got = append(got, m.Result.Result)
			}
		}
		return len(got) >= n
	})
	return got[n-1]
}

// A computer that can show that the server is the owner's adopts it by itself and says so. Then it runs the router's
// orders, each once, also after it started anew, and none that comes too late.
func TestDaemonStopsAndStartsAServer(t *testing.T) {
	t.Parallel()
	e := newCloudEnv(t, fakecloud.Cloud{State: "running"})
	e.set(e.tagged("running"))
	c, done := e.start(t)
	e.servers(e.plan)
	wait(t, e.told)

	stop := e.order(contract.PowerStop)
	e.push(stop)
	if got := e.result(stop, 1); got.Class != contract.PowerOK || e.state() != "stopped" {
		t.Fatalf("stop: %+v, the server is %s", got, e.state())
	}
	start := e.order(contract.PowerStart)
	e.push(start)
	if got := e.result(start, 1); got.Class != contract.PowerOK || e.state() != "running" {
		t.Fatalf("start: %+v, the server is %s", got, e.state())
	}
	late := e.order(contract.PowerStop)
	late.NotAfter = time.Now().UnixMilli() - 1
	e.push(late)
	if got := e.result(late, 1); got.Class != contract.PowerTimeout || e.state() != "running" {
		t.Fatalf("a late stop: %+v, the server is %s", got, e.state())
	}

	if err := c.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	e.start(t)
	e.push(stop)
	if got := e.result(stop, 2); got.Class != contract.PowerOK || e.state() != "running" || len(e.calls("stop-instances")) != 1 {
		t.Fatalf("the same stop again: %+v, the server is %s", got, e.state())
	}
	wait(t, e.told) // it knows the server still, and says so with its first word
}

// A sleep ends the tool that runs and waits for nothing else. The answer goes out after the wake, and then orders run again.
func TestASleepInTheMiddleOfAStart(t *testing.T) {
	t.Parallel()
	e := newCloudEnv(t, fakecloud.Cloud{})
	cloud := e.tagged("stopped")
	cloud.Fails = map[string]fakecloud.Reply{"start": {Hang: true}}
	e.set(cloud)
	c, _ := e.start(t)
	e.servers(e.plan)
	wait(t, e.told)
	start := e.order(contract.PowerStart)
	e.push(start)
	wait(t, func() bool { return len(e.calls("start-instances")) == 1 })
	pid := e.calls("start-instances")[0].Pid
	began := time.Now()
	if err := c.TestPower(context.Background(), contract.PowerWillSleep); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > contract.SleepFlushBudgetMs*time.Millisecond/2 {
		t.Errorf("the sleep had to wait %s", took)
	}
	if syscall.Kill(pid, 0) == nil {
		t.Error("the tool still runs in the sleep")
	}
	e.slept.Add(int64(time.Hour))
	e.set(e.tagged("stopped"))
	if err := c.TestPower(context.Background(), contract.PowerDidWake); err != nil {
		t.Fatal(err)
	}
	if got := e.result(start, 1); got.Class != contract.PowerTimeout || e.state() != "stopped" {
		t.Fatalf("the start: %+v, the server is %s", got, e.state())
	}
	again := e.order(contract.PowerStart)
	again.NotAfter += time.Hour.Milliseconds()
	wait(t, func() bool { st, err := c.Status(context.Background()); return err == nil && st.Router.Connected })
	e.push(again)
	if got := e.result(again, 1); got.Class != contract.PowerOK || e.state() != "running" {
		t.Fatalf("a start after the wake: %+v, the server is %s", got, e.state())
	}
}

// The end of the daemon ends the tool that runs as well, beside the last sync.
func TestTheDaemonEndsInTheMiddleOfAStop(t *testing.T) {
	t.Parallel()
	e := newCloudEnv(t, fakecloud.Cloud{})
	cloud := e.tagged("running")
	cloud.Fails = map[string]fakecloud.Reply{"stop": {Hang: true}}
	e.set(cloud)
	c, done := e.start(t)
	e.servers(e.plan)
	wait(t, e.told)
	stop := e.order(contract.PowerStop)
	e.push(stop)
	wait(t, func() bool { return len(e.calls("stop-instances")) == 1 })
	pid := e.calls("stop-instances")[0].Pid
	if err := c.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the daemon did not end")
	}
	if syscall.Kill(pid, 0) == nil {
		t.Error("the tool still runs")
	}
	e.start(t)
	before := len(fakews.OfType[*contract.MachinePowerResultMsg](e.router))
	e.push(stop)
	wait(t, func() bool { return len(fakews.OfType[*contract.MachinePowerResultMsg](e.router)) > before })
	all := fakews.OfType[*contract.MachinePowerResultMsg](e.router)
	if got := all[len(all)-1].Result; got.OrderID != stop.OrderID || got.Result.Class != contract.PowerTimeout || len(e.calls("stop-instances")) != 1 {
		t.Errorf("the same stop again: %+v", got)
	}
}

// Without anything that shows whose server it is, the owner says so on this computer, for the name that he saw. The
// answer comes once the hub knows of it.
func TestWhoseServerItIs(t *testing.T) {
	t.Parallel()
	e := newCloudEnv(t, fakecloud.Cloud{State: "running"})
	c, _ := e.start(t)
	ctx := context.Background()
	class := func(err error) any {
		var refused *contract.Error
		if !errors.As(err, &refused) || refused.Code != contract.CodeInvalidRequest {
			return err
		}
		return refused.Details["class"]
	}
	if _, err := c.Whose(ctx, e.plan.MachineID); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("before the hub said anything: %v", err)
	}
	e.servers(e.plan)
	var at control.Whose
	wait(t, func() bool { a, err := c.Whose(ctx, e.plan.MachineID); at = a; return err == nil })
	if at.Name != "build-box" || !strings.Contains(at.Place, e.plan.ID) {
		t.Fatalf("whose: %+v", at)
	}
	if _, err := c.Whose(ctx, "dev_01none"); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("whose of no server: %v", err)
	}
	if err := c.SayMine(ctx, e.plan.MachineID, control.Whose{Name: "web", Place: at.Place}); class(err) != "not_adopted" || e.told() {
		t.Fatalf("a yes to another name: %v", err)
	}
	// Another server of the same name took its place between the question and the yes.
	mine := e.plan
	e.plan.ID = "i-0fedcba9876543210"
	e.servers(e.plan)
	wait(t, func() bool { a, err := c.Whose(ctx, mine.MachineID); return err == nil && a.Place != at.Place })
	if err := c.SayMine(ctx, mine.MachineID, at); class(err) != "not_adopted" || e.told() {
		t.Fatalf("a yes to the server before: %v", err)
	}
	e.plan = mine
	e.servers(e.plan)
	wait(t, func() bool { a, err := c.Whose(ctx, mine.MachineID); return err == nil && a == at })
	said := time.Now()
	err := c.SayMine(ctx, e.plan.MachineID, at)
	if took := time.Since(said); err != nil || !e.told() && took < contract.PowerTellMs*time.Millisecond { // it holds nobody up for longer
		t.Fatalf("a yes: %v after %s, the hub knows: %v", err, took, e.told())
	}
	wait(t, e.told)
	if at, err := c.Whose(ctx, e.plan.MachineID); err != nil || at != (control.Whose{}) {
		t.Fatalf("whose after the yes: %+v %v", at, err)
	}
}

// A hub that shows this computer as no way, since the server is at home or its stop is another computer's, holds nobody up.
func TestAYesThatTheHubDoesNotShow(t *testing.T) {
	t.Parallel()
	e := newCloudEnv(t, fakecloud.Cloud{})
	e.set(e.tagged("running"))
	e.knows.Store(false)
	c, _ := e.start(t)
	e.servers(e.plan)
	began := time.Now()
	wait(t, func() bool {
		at, err := c.Whose(context.Background(), e.plan.MachineID)
		return err == nil && at == (control.Whose{})
	})
	if took := time.Since(began); !e.told() || took > contract.PowerReadTimeoutMs*time.Millisecond {
		t.Errorf("answered after %s, the hub knows: %v", took, e.told())
	}
}

// `lunafold doctor` has one line for each server and says what is missing on this computer; none is an error.
func TestDoctorAboutServers(t *testing.T) {
	t.Parallel()
	e := newCloudEnv(t, fakecloud.Cloud{})
	e.set(e.tagged("running"))
	c, _ := e.start(t)
	line := func() contract.DoctorCheck {
		t.Helper()
		checks, err := c.Doctor(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		checks = slices.DeleteFunc(checks, func(c contract.DoctorCheck) bool { return c.ID != "server" })
		if len(checks) != 1 {
			t.Fatalf("%d lines about servers: %+v", len(checks), checks)
		}
		return checks[0]
	}
	e.servers(e.plan)
	wait(t, e.told)
	if got := line(); !got.OK || got.Message != "gpu-box: this computer can stop and start it" {
		t.Errorf("all is well: %+v", got)
	}
	says := func(when, words string) {
		t.Helper()
		if got := line(); got.OK || got.Severity != "warn" || got.Fix == nil || !strings.Contains(got.Message, words) {
			t.Errorf("%s: %+v", when, got)
		}
	}
	e.set(fakecloud.Cloud{State: "running"})
	says("the tag is gone", "its tag at AWS is gone")
	cloud := e.tagged("running")
	cloud.Fails = map[string]fakecloud.Reply{"read": {Exit: 253, Stderr: "Unable to locate credentials. You can configure credentials by running \"aws login\"."}}
	e.set(cloud)
	says("signed out", "not signed in to AWS")
	gcp := e.example("gcp")
	e.servers(gcp)
	wait(t, func() bool {
		checks, _ := c.Doctor(context.Background())
		return slices.ContainsFunc(checks, func(c contract.DoctorCheck) bool { return c.ID == "server" && strings.Contains(c.Message, "gcloud") })
	})
	says("the tool is missing", "does not have the gcloud tool")

	home := contract.PowerServer{Name: "pc\x1b[31m box", Plan: e.example("home")}
	home.Plan.Card.Wake = contract.WakeOff
	if got := serverCheck(home, nil); got.OK || !strings.Contains(got.Message, "network card is not set to wake it") || strings.Contains(got.Message, "\x1b") {
		t.Errorf("a card that is not set: %+v", got)
	}
	home.Plan.Card.Wake = contract.WakeOn
	if got := serverCheck(home, nil); !got.OK {
		t.Errorf("a card that is set: %+v", got)
	}
}
