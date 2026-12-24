//go:build !windows

package machinepower

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/machinepower/fakecloud"
)

const (
	machine = "dev_01m3f0e8y8fyaaajtar921sh8d"
	another = "dev_01m3f0e8y8fyaaajtar921sh8e"
)

// The test program itself is the stand-in when it is called by the name of a provider's tool.
func TestMain(m *testing.M) {
	if fakecloud.Named(os.Args[0]) {
		os.Exit(fakecloud.Main())
	}
	os.Exit(m.Run())
}

// rig is a computer with a home folder and the stand-ins of every tool first on its PATH.
type rig struct {
	*Runner
	t         *testing.T
	home, bin string
	seen      int // bytes of the stand-ins' log
	linked    []string
	log       lockedBuffer
	woken     []contract.HostCard
	wakeErr   error
	elsewhere bool // not on the network of a server at home
}

// Do asks for something right now, as the owner does.
func (g *rig) Do(ctx context.Context, id string, a contract.PowerAction, hash string, eraseOK bool) contract.PowerResult {
	return g.Runner.Do(ctx, Order{MachineID: id, Action: a, PlanHash: hash, EraseOK: eraseOK, NotAfter: g.o.Now().Add(time.Minute)})
}

// here is the proof that the stand-ins' server is the owner's.
var here = Proof{Seen: []netip.Addr{netip.MustParseAddr("203.0.113.7")}}

type lockedBuffer struct {
	sync.Mutex
	bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.Lock()
	defer b.Unlock()
	return b.Buffer.Write(p)
}

func newRig(t *testing.T, cloud fakecloud.Cloud) *rig {
	t.Helper()
	g := &rig{t: t, home: t.TempDir(), bin: filepath.Join(t.TempDir(), "Tools")}
	must(t, os.Mkdir(g.bin, 0o700))
	self, err := os.Executable()
	must(t, err)
	for _, tool := range []string{"aws", "gcloud", "az", "hcloud", "doctl"} {
		must(t, os.Symlink(self, filepath.Join(g.bin, tool)))
	}
	g.set(cloud)
	must(t, os.WriteFile(filepath.Join(g.home, "aws-config"), nil, 0o600))
	g.Runner = New(Options{
		File: filepath.Join(g.home, ".lunafold", "state", "power.json"),
		// A daemon can have any of these; the tool must not get the last four.
		Environ: []string{"HOME=" + g.home, "PATH=relative:" + g.bin + ":/usr/bin", "LANG=en_US.UTF-8", "HTTPS_PROXY=http://proxy.invalid:1",
			"AWS_CONFIG_FILE=" + g.home + "/aws-config", "AWS_PROFILE=other", "ANTHROPIC_API_KEY=canary", "LUNAFOLD_MACHINE_TOKEN=canary", "AWS_SECRET_ACCESS_KEY=canary"},
		Linked: func() []string { return g.linked },
		Wake: func(_ context.Context, card contract.HostCard, notAfter time.Time) error {
			if want := g.o.Now().Add(time.Minute); !notAfter.Equal(want) {
				t.Errorf("wake until %s, want %s", notAfter, want)
			}
			g.woken = append(g.woken, card)
			return g.wakeErr
		},
		SeenAtHome: func(contract.HostCard) bool { return !g.elsewhere },
		Redact:     func(s string) string { s, _ = agentstate.RedactText(s); return s },
		Log:        slog.New(slog.NewTextHandler(&g.log, nil)),
		Now:        func() time.Time { return time.UnixMilli(1797431405000) },
	})
	return g
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// set changes the stand-in's state.
func (g *rig) set(cloud fakecloud.Cloud) {
	g.t.Helper()
	raw, err := json.Marshal(cloud)
	must(g.t, err)
	must(g.t, os.WriteFile(filepath.Join(g.home, "fakecloud.json"), raw, 0o600))
}

// calls are the runs of the stand-ins since the last time.
func (g *rig) calls() []fakecloud.Call {
	raw, _ := os.ReadFile(filepath.Join(g.home, "fakecloud.log"))
	lines := string(raw[g.seen : bytes.LastIndexByte(raw, '\n')+1])
	g.seen += len(lines)
	var out []fakecloud.Call
	for line := range strings.Lines(lines) {
		var c fakecloud.Call
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			g.t.Error(err)
		}
		out = append(out, c)
	}
	return out
}

func (g *rig) commands() []string {
	var out []string
	for _, c := range g.calls() {
		out = append(out, c.Tool+" "+strings.Join(c.Args, " "))
	}
	return out
}

// adopt makes this computer the one that runs p, without running a tool.
func (g *rig) adopt(p contract.PowerPlan, signIn string) {
	g.t.Helper()
	row, _ := contract.PowerProviderOf(p.Provider)
	s := SignIn{Tool: filepath.Join(g.bin, row.Tool), Name: signIn}
	must(g.t, g.change(func(m map[string]entry) { m[p.MachineID] = entry{Plan: p, SignIn: s} }))
}

func plan(t *testing.T, name string) contract.PowerPlan {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", "power", "PowerPlan."+name+".json"))
	must(t, err)
	var p contract.PowerPlan
	must(t, json.Unmarshal(raw, &p))
	return p
}

func result(a contract.PowerAction, class contract.PowerClass, state contract.ServerState, message string) contract.PowerResult {
	return contract.PowerResult{MachineID: machine, Action: a, Class: class, State: state, Message: message, At: 1797431405000}
}

// A server with each provider: found, tagged, read, stopped and started, with exactly these commands.
func TestEveryProvider(t *testing.T) {
	const azure = "/subscriptions/11111111-2222-4333-8444-555555555555/resourceGroups/Build_Farm(eu)/providers/Microsoft.Compute/virtualMachines/build-box"
	const google = "--zone us-central1-a --project example.com:build-farm"
	for _, c := range []struct{ plan, running, read, tag, untag, start, stop string }{
		{"aws", "running",
			"aws ec2 describe-instances --instance-ids i-0123456789abcdef0 --region us-east-1 --output json --query " +
				"Reservations[0].Instances[0].{state:State.Name,size:InstanceType,tags:Tags,public:PublicIpAddress,private:PrivateIpAddress}",
			"aws ec2 create-tags --resources i-0123456789abcdef0 --tags Key=lunafold,Value=" + machine + " Key=lunafold-server,Value=SERVER --region us-east-1",
			"aws ec2 delete-tags --resources i-0123456789abcdef0 --tags Key=lunafold,Value=" + machine + " Key=lunafold-server,Value=SERVER --region us-east-1",
			"aws ec2 start-instances --instance-ids i-0123456789abcdef0 --region us-east-1 --output json",
			"aws ec2 stop-instances --instance-ids i-0123456789abcdef0 --region us-east-1 --output json"},
		{"gcp", "RUNNING",
			"gcloud compute instances describe build-box " + google + " --format=json(status,machineType,labels,networkInterfaces[].networkIP,networkInterfaces[].accessConfigs[].natIP)",
			"gcloud compute instances add-labels build-box --labels=lunafold=" + machine + ",lunafold-server=SERVER " + google + " --quiet",
			"gcloud compute instances remove-labels build-box --labels=lunafold,lunafold-server " + google + " --quiet",
			"gcloud compute instances start build-box " + google + " --quiet",
			"gcloud compute instances stop build-box " + google + " --quiet --async"},
		{"azure", "VM running",
			"az vm show --ids " + azure + " --show-details --output json --query " +
				"{state:powerState,size:hardwareProfile.vmSize,group:virtualMachineScaleSet.id,tags:tags,public:publicIps,private:privateIps}",
			"az tag update --resource-id " + azure + " --operation merge --tags lunafold=" + machine + " lunafold-server=SERVER --output none",
			"az tag update --resource-id " + azure + " --operation delete --tags lunafold=" + machine + " lunafold-server=SERVER --output none",
			"az vm start --ids " + azure + " --output none", "az vm deallocate --ids " + azure + " --no-wait --output none"},
		{"hetzner", "running", "hcloud server describe 42000001 --output json", "hcloud server add-label --overwrite 42000001 lunafold=" + machine,
			"hcloud server remove-label 42000001 lunafold",
			"hcloud server poweron 42000001", "hcloud server shutdown 42000001"},
		{"digitalocean", "active", "doctl compute droplet get 386734086 --output json", "doctl compute droplet tag 386734086 --tag-name lunafold:" + machine,
			"doctl compute droplet untag 386734086 --tag-name lunafold:" + machine,
			"doctl compute droplet-action power-on 386734086 --wait --output json", "doctl compute droplet-action shutdown 386734086 --output json"},
	} {
		t.Run(c.plan, func(t *testing.T) {
			t.Parallel()
			g, p, ctx := newRig(t, fakecloud.Cloud{State: c.running}), plan(t, c.plan), context.Background()
			ran := func(what string, want ...string) {
				t.Helper()
				if got := g.commands(); !slices.Equal(got, want) {
					t.Errorf("%s ran %q\nwant %q", what, got, want)
				}
			}
			s, v, err := g.Find(ctx, p)
			if err != nil || v.State != contract.ServerRunning || v.Tag != "" || v.Name != "build-box" || v.Size != p.Size || v.Grouped || !SameServer(v, here.Seen) {
				t.Fatalf("Find: %+v %v", v, err)
			}
			ran("Find", c.read)
			must(t, g.Adopt(ctx, p, s, here))
			ran("Adopt", c.read, strings.Replace(c.tag, "SERVER", p.ServerTag(), 1), c.read)
			s, v, err = g.Find(ctx, p)
			if err != nil || v.Tag != machine || slices.Contains(copiesTags, p.Provider) && v.Server != p.ServerTag() {
				t.Errorf("after Adopt: %+v %v", v, err)
			}
			g.calls()
			if got := g.Known(); !maps.Equal(got, map[string]string{machine: p.Hash()}) {
				t.Errorf("Known: %v", got)
			}
			if got, want := g.Do(ctx, machine, "stop", p.Hash(), p.LocalDisks != contract.LocalDisksNo), result("stop", "ok", "stopping", ""); got != want {
				t.Errorf("%+v, want %+v", got, want)
			}
			ran("a stop", c.read, c.stop)
			if got, want := g.Do(ctx, machine, "start", p.Hash(), false), result("start", "ok", "starting", ""); got != want {
				t.Errorf("%+v, want %+v", got, want)
			}
			ran("a start", c.read, c.start)
			if got, want := g.Do(ctx, machine, "read", p.Hash(), false), result("read", "ok", "running", ""); got != want {
				t.Errorf("%+v, want %+v", got, want)
			}
			// The owner removed the machine: nothing runs for it any more, and its tag goes.
			must(t, g.Forget(machine))
			if got, want := g.Do(ctx, machine, "stop", p.Hash(), true), result("stop", "not_adopted", "unknown", ""); got != want || len(g.Known()) != 0 {
				t.Errorf("after Forget: %+v, known %v", got, g.Known())
			}
			if err := g.Adopt(ctx, p, s, here); classOf(err) != "not_adopted" {
				t.Errorf("adopted again: %v", err)
			}
			g.calls()
			must(t, g.Untag(ctx, machine))
			ran("Untag", c.read, strings.Replace(c.untag, "SERVER", p.ServerTag(), 1))
			if _, v, err := g.Find(ctx, p); err != nil || v.Tag != "" || v.Server != "" || len(g.Forgotten()) != 0 {
				t.Errorf("after Untag: %+v %v, still %v", v, err, g.Forgotten())
			}
		})
	}
}

// The option of a named sign-in in every command, always followed by the name as one argument.
func TestArguments(t *testing.T) {
	const name = `my "work" $(touch x) ; *`
	for _, provider := range []string{"aws", "gcp", "azure", "hetzner", "digitalocean"} {
		p := plan(t, provider)
		for action := range commands[p.Provider] {
			plain, named := arguments(p, "", action), arguments(p, name, action)
			i := slices.Index(named, name)
			if option := signInOption[p.Provider]; option == "" || action == listSignIns {
				if !slices.Equal(plain, named) {
					t.Errorf("%s %s: %q", provider, action, named)
				}
			} else if i < 1 || named[i-1] != option || !slices.Equal(plain, slices.Delete(slices.Clone(named), i-1, i+1)) {
				t.Errorf("%s %s: %q, by name %q", provider, action, plain, named)
			}
			if slices.ContainsFunc(plain, func(a string) bool { return a == "" || strings.ContainsAny(a, " \n") || strings.Contains(a, "{ID}") }) {
				t.Errorf("%s %s: %q", provider, action, plain)
			}
		}
	}
}

// Google stops a server with local disks only with its own word that they may go. It comes with the owner's yes, also
// when the disks came after the plan, and never without it.
func TestGoogleLocalDisks(t *testing.T) {
	for _, c := range []struct {
		disks  contract.LocalDisks
		size   string
		action contract.PowerAction
		yes    bool
		class  contract.PowerClass
		last   string // the last word of the last command
	}{
		{"no", "", "stop", false, "ok", "--async"},
		{"no", "", "stop", true, "ok", "--discard-local-ssd=true"},
		{"yes", "", "stop", true, "ok", "--discard-local-ssd=true"},
		{"unknown", "", "stop", true, "ok", "--discard-local-ssd=true"},
		{"no", "c3-standard-4-lssd", "stop", true, "ok", "--discard-local-ssd=true"},
		{"yes", "", "start", true, "already", "--format=json(status,machineType,labels,networkInterfaces[].networkIP,networkInterfaces[].accessConfigs[].natIP)"},
	} {
		g, p := newRig(t, fakecloud.Cloud{State: "RUNNING", Tag: machine, Size: c.size}), plan(t, "gcp")
		p.LocalDisks = c.disks
		g.adopt(p, "")
		got := g.Do(context.Background(), machine, c.action, p.Hash(), c.yes)
		if ran := g.calls(); got.Class != c.class || len(ran) == 0 || ran[len(ran)-1].Args[len(ran[len(ran)-1].Args)-1] != c.last {
			t.Errorf("%+v: %+v, ran %+v", c, got, ran)
		}
	}
}

// Another size than the plan's can have brought local disks: its stop needs the owner's yes, and its start does not. The
// plan with the new size is taken over; that of another server is not.
func TestResizedServer(t *testing.T) {
	t.Parallel()
	ctx, g, p := context.Background(), newRig(t, fakecloud.Cloud{State: "running", Tag: machine, Size: "r7id.large"}), plan(t, "aws")
	p.Size, p.LocalDisks = "r7i.large", "no"
	g.adopt(p, "")
	for _, c := range []struct {
		action contract.PowerAction
		yes    bool
		want   contract.PowerResult
	}{
		{"stop", false, result("stop", "would_erase", "running", "")},
		{"read", false, result("read", "ok", "running", "")},
		{"stop", true, result("stop", "ok", "stopping", "")},
		{"start", false, result("start", "ok", "starting", "")},
	} {
		if got := g.Do(ctx, machine, c.action, p.Hash(), c.yes); got != c.want {
			t.Errorf("%+v, want %+v", got, c.want)
		}
	}
	other := p
	other.ID, other.Size = "i-0fedcba9876543210", "r7id.large"
	must(t, g.Update(other))
	other.MachineID = another
	must(t, g.Update(other))
	if got := g.Do(ctx, machine, "stop", p.Hash(), false); got.Class != "would_erase" || len(g.Known()) != 1 {
		t.Errorf("after the plan of another server: %+v, known %v", got, g.Known())
	}
	p.Size, p.LocalDisks = "r7id.large", "no" // say
	must(t, g.Update(p))
	if got := g.Do(ctx, machine, "stop", p.Hash(), false); got.Class != "ok" {
		t.Errorf("after the update: %+v", got)
	}
	if err := g.Update(contract.PowerPlan{MachineID: machine, Provider: "aws", ID: "--x"}); classOf(err) != "failed" {
		t.Errorf("a plan that is not one: %v", err)
	}
}

// A server that joined a group after its plan was made is not stopped: the group would replace it.
func TestGroupedServer(t *testing.T) {
	for provider, answer := range map[string]string{
		"aws":   `{"state":"running","size":"g4dn.xlarge","tags":[{"Key":"lunafold","Value":"` + machine + `"},{"Key":"aws:autoscaling:groupName","Value":"farm"}]}`,
		"azure": `{"state":"VM running","size":"Standard_NC4as_T4_v3","group":"/subscriptions/x/farm","tags":{"lunafold":"` + machine + `"}}`,
	} {
		g, p := newRig(t, fakecloud.Cloud{Fails: map[string]fakecloud.Reply{"read": {Stdout: answer}}}), plan(t, provider)
		g.adopt(p, "work")
		want := result("stop", "no_way", "running", "its group at the provider would replace it")
		if got := g.Do(context.Background(), machine, "stop", p.Hash(), true); got != want || len(g.calls()) != 1 {
			t.Errorf("%s: %+v, want %+v", provider, got, want)
		}
	}
}

// What a state means for a start and a stop (power.md §5.3, rule 8). A server that is off but still billed, or on its way
// there, is stopped, which ends the bill. One that a provider with a bill says is stopped gets the stop all the same: a
// start can be on its way.
func TestDoByState(t *testing.T) {
	for _, c := range []struct {
		plan, word  string
		action      contract.PowerAction
		class       contract.PowerClass
		state       contract.ServerState
		tag         string
		runsCommand bool
	}{
		{"aws", "running", "start", "already", "running", machine, false},
		{"aws", "pending", "start", "already", "starting", machine, false},
		{"aws", "stopping", "start", "busy", "stopping", machine, false},
		{"aws", "stopping", "stop", "already", "stopping", machine, false},
		{"aws", "stopped", "stop", "already", "stopped", machine, true},
		{"gcp", "TERMINATED", "stop", "already", "stopped", machine, true},
		{"azure", "VM deallocated", "stop", "already", "stopped", machine, true},
		{"hetzner", "off", "stop", "already", "stopped", machine, false},
		{"digitalocean", "off", "stop", "already", "stopped", machine, false},
		{"aws", "terminated", "stop", "not_found", "gone", "", false},
		{"aws", "terminated", "read", "ok", "gone", "", false},
		{"azure", "VM stopped", "stop", "ok", "stopping", machine, true},
		{"azure", "VM stopping", "stop", "ok", "stopping", machine, true},
		{"azure", "VM stopping", "start", "busy", "stopping_billed", machine, false},
		{"azure", "VM deallocating", "stop", "already", "stopping", machine, false},
		{"gcp", "SUSPENDED", "start", "ok", "starting", machine, true},
	} {
		t.Run(c.plan+" "+c.word+" "+string(c.action), func(t *testing.T) {
			t.Parallel()
			g, p := newRig(t, fakecloud.Cloud{State: c.word, Tag: c.tag}), plan(t, c.plan)
			g.adopt(p, "")
			if got, want := g.Do(context.Background(), machine, c.action, p.Hash(), true), result(c.action, c.class, c.state, ""); got != want {
				t.Errorf("%+v, want %+v", got, want)
			}
			if ran := g.commands(); len(ran) != map[bool]int{false: 1, true: 2}[c.runsCommand] {
				t.Errorf("ran %q", ran)
			}
		})
	}
}

// Whatever does not fit ends before the provider's stop or start, and nearly all of it before any program.
func TestDoRefuses(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		id, hash string // "" for the right ones
		tag      string
		action   contract.PowerAction
		eraseOK  bool
		kept     string // the id in the kept plan
		class    contract.PowerClass
		state    contract.ServerState
		reads    int
	}{
		"a machine it does not know":  {another, "", machine, "stop", true, "", "not_adopted", "unknown", 0},
		"another plan":                {"", strings.Repeat("0", 64), machine, "stop", true, "", "not_adopted", "unknown", 0},
		"a kept plan that is not one": {"", "", machine, "start", false, "--cli-input-json=file:///tmp/x", "not_adopted", "unknown", 0},
		"an erase without the yes":    {"", "", machine, "stop", false, "", "would_erase", "unknown", 0},
		"an action it does not know":  {"", "", machine, "tag", true, "", "no_way", "unknown", 0},
		"a server without the tag":    {"", "", "", "stop", true, "", "not_tagged", "running", 1},
		"a server of another machine": {"", "", another, "start", false, "", "not_tagged", "running", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, p := newRig(t, fakecloud.Cloud{State: "running", Tag: c.tag}), plan(t, "aws") // with local disks
			if c.kept != "" {
				p.ID = c.kept
			}
			g.adopt(p, "")
			id, hash := machine, p.Hash()
			if c.id != "" {
				id = c.id
			}
			if c.hash != "" {
				hash = c.hash
			}
			want := result(c.action, c.class, c.state, "")
			want.MachineID = id
			if got := g.Do(ctx, id, c.action, hash, c.eraseOK); got != want {
				t.Errorf("%+v, want %+v", got, want)
			}
			if ran := g.commands(); len(ran) != c.reads {
				t.Errorf("ran %q", ran)
			}
		})
	}
	g := newRig(t, fakecloud.Cloud{State: "running"})
	broken := contract.PowerPlan{MachineID: machine, Provider: "hetzner", ID: "--config=x", LocalDisks: "no"}
	_, _, err := g.Find(ctx, broken)
	if adopted := g.Adopt(ctx, broken, SignIn{}, here); classOf(err) != "failed" || classOf(adopted) != "failed" || len(g.calls()) != 0 || len(g.Known()) != 0 {
		t.Errorf("a broken plan: %v, %v", err, adopted)
	}
}

// A computer that slept in the middle of an order does not carry it out hours later: its other clocks stood still, and only
// the wall clock says how late it is. A read may come late.
func TestLateOrders(t *testing.T) {
	ctx, asked := context.Background(), time.UnixMilli(1797431405000)
	const words = "the order came too late"
	for _, c := range []struct {
		action contract.PowerAction
		state  string
		reads  int // how many reads run before the lid closes
	}{{"start", "stopped", 0}, {"start", "stopped", 1}, {"stop", "running", 0}, {"stop", "running", 1}} {
		g, p := newRig(t, fakecloud.Cloud{State: c.state, Tag: machine}), plan(t, "aws")
		g.adopt(p, "")
		slept := asked.Add(9 * time.Hour)
		g.o.Now = func() time.Time {
			if log, _ := os.ReadFile(filepath.Join(g.home, "fakecloud.log")); bytes.Count(log, []byte("\n")) >= c.reads {
				return slept
			}
			return asked
		}
		order := Order{MachineID: machine, Action: c.action, PlanHash: p.Hash(), EraseOK: true, NotAfter: asked.Add(time.Minute)}
		got, want := g.Runner.Do(ctx, order), result(c.action, "timeout", "unknown", words)
		if want.At = slept.UnixMilli(); got != want || len(g.calls()) != c.reads {
			t.Errorf("%+v: %+v, want %+v", c, got, want)
		}
		order.Action = contract.PowerRead
		if got := g.Runner.Do(ctx, order); got.Class != "ok" {
			t.Errorf("a late read: %+v", got)
		}
	}

	// At home no packet goes out, and an order without an end is always too late.
	g, p := newRig(t, fakecloud.Cloud{}), plan(t, "home")
	g.adopt(p, "")
	if got, want := g.Runner.Do(ctx, Order{MachineID: machine, Action: "start", PlanHash: p.Hash()}), result("start", "timeout", "unknown", words); got != want || len(g.woken) != 0 {
		t.Errorf("%+v, want %+v, woke %v", got, want, g.woken)
	}

	// One that waited behind another order of its machine for too long.
	g, p = newRig(t, fakecloud.Cloud{State: "running", Tag: machine}), plan(t, "aws")
	g.adopt(p, "")
	release, err := g.hold(ctx, machine)
	must(t, err)
	order := Order{MachineID: machine, Action: "stop", PlanHash: p.Hash(), EraseOK: true, NotAfter: time.Now().Add(20 * time.Millisecond)}
	g.o.Now = time.Now
	done := make(chan contract.PowerResult)
	go func() { done <- g.Runner.Do(ctx, order) }()
	time.Sleep(time.Until(order.NotAfter) + time.Millisecond)
	release()
	if got := <-done; got.Class != "timeout" || len(g.calls()) != 0 {
		t.Errorf("an order that waited too long: %+v", got)
	}
}

// When the answer to a start or a stop is lost, the order may have arrived: the state is not known then.
func TestLostAnswer(t *testing.T) {
	lost := fakecloud.Reply{Exit: 255, Stderr: "\naws: [ERROR]: Read timeout on endpoint URL: \"https://ec2.us-east-1.amazonaws.com/\"\n"}
	g, p := newRig(t, fakecloud.Cloud{State: "stopped", Tag: machine, Fails: map[string]fakecloud.Reply{"start": lost}}), plan(t, "aws")
	g.adopt(p, "")
	want := result("start", "unreachable", "unknown", `Read timeout on endpoint URL: "https://ec2.us-east-1.amazonaws.com/"`)
	if got := g.Do(context.Background(), machine, "start", p.Hash(), false); got != want {
		t.Errorf("%+v, want %+v", got, want)
	}
}

// The tool runs with its own few variables, without input and without a terminal, at the root of the disk, and what is
// text stays text.
func TestHowAToolRuns(t *testing.T) {
	t.Parallel()
	g, p := newRig(t, fakecloud.Cloud{State: "running", Tag: machine}), plan(t, "aws")
	const signIn = `my "work" $(touch x) ; *`
	g.adopt(p, signIn)
	if got := g.Do(context.Background(), machine, "read", p.Hash(), false); got.Class != "ok" {
		t.Fatalf("%+v", got)
	}
	c := g.calls()[0]
	if !slices.Equal(c.Args, arguments(p, signIn, "read")) {
		t.Errorf("arguments %q", c.Args)
	}
	if c.Dir != "/" || c.Input != "" || !c.Leader {
		t.Errorf("in %s, input %q, a session of its own %v", c.Dir, c.Input, c.Leader)
	}
	want := []string{
		"AWS_CLI_AUTO_PROMPT=off", "AWS_CLI_ERROR_FORMAT=legacy", "AWS_CONFIG_FILE=" + g.home + "/aws-config", "AWS_PAGER=",
		"AZURE_AUTO-UPGRADE_ENABLE=false", "AZURE_CORE_NO_COLOR=true", "AZURE_CORE_ONLY_SHOW_ERRORS=true", "AZURE_CORE_SURVEY_MESSAGE=false",
		"AZURE_LOGGING_ENABLE_LOG_FILE=false", "CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK=1", "CLOUDSDK_CORE_DISABLE_PROMPTS=1",
		"HOME=" + g.home, "HTTPS_PROXY=http://proxy.invalid:1", "LANG=en_US.UTF-8", "NO_COLOR=1", "PATH=" + g.bin + ":/usr/bin",
	}
	environment := func(c fakecloud.Call) []string { // macOS adds one of its own
		return slices.DeleteFunc(slices.Sorted(slices.Values(c.Env)), func(kv string) bool { return strings.HasPrefix(kv, "__CF") })
	}
	if got := environment(c); !slices.Equal(got, want) {
		t.Errorf("environment %q\nwant %q", got, want)
	}
	// What makes a key gets one more, so that the owner's aws keeps no copy of its answer.
	if _, err := g.Tool(p, SignIn{Tool: filepath.Join(g.bin, "aws")})(context.Background(), "iam", "create-tags"); err != nil {
		t.Fatal(err)
	}
	want = slices.Sorted(slices.Values(append(want, "AWS_CLI_HISTORY_FILE=/")))
	if got := environment(g.calls()[0]); !slices.Equal(got, want) {
		t.Errorf("for a key: environment %q\nwant %q", got, want)
	}
}

// Nothing that lies in a linked folder runs, however the path gets there and whenever the folder was linked.
func TestLinkedFoldersNeverRun(t *testing.T) {
	t.Parallel()
	ctx, p := context.Background(), plan(t, "aws")
	at := filepath.Join
	for name, put := range map[string]func(g *rig, linked string) string{ // puts the tool somewhere, returns the PATH
		"a tool in it": func(g *rig, linked string) string {
			must(t, os.Rename(at(g.bin, "aws"), at(linked, "aws")))
			return linked
		},
		"a link through it": func(g *rig, linked string) string {
			must(t, os.Rename(at(g.bin, "aws"), at(linked, "tool")))
			must(t, os.Symlink(at(linked, "tool"), at(g.bin, "aws")))
			return g.bin
		},
		"a folder that leads into it": func(g *rig, linked string) string {
			must(t, os.MkdirAll(at(linked, "a", "b"), 0o700))
			must(t, os.Rename(at(g.bin, "aws"), at(linked, "a", "b", "aws")))
			must(t, os.Symlink(at(linked, "a", "b"), at(g.home, "tools")))
			return at(g.home, "tools")
		},
		"a folder that it leads to": func(g *rig, linked string) string {
			must(t, os.Symlink(g.bin, at(linked, "bin")))
			return at(linked, "bin")
		},
		"no tool": func(*rig, string) string { return "relative:/nowhere" },
		"a folder of that name": func(g *rig, linked string) string {
			must(t, os.Remove(at(g.bin, "aws")))
			must(t, os.Mkdir(at(g.bin, "aws"), 0o700))
			return g.bin
		},
		"a file that is no program": func(g *rig, linked string) string {
			must(t, os.Remove(at(g.bin, "aws")))
			must(t, os.WriteFile(at(g.bin, "aws"), nil, 0o600))
			return g.bin
		},
		"a link that never ends": func(g *rig, linked string) string {
			must(t, os.Remove(at(g.bin, "aws")))
			must(t, os.Symlink("aws", at(g.bin, "aws")))
			return g.bin
		},
		"a script that a program in it runs": func(g *rig, linked string) string {
			must(t, os.Rename(at(g.bin, "aws"), at(linked, "aws")))
			must(t, os.WriteFile(at(g.bin, "aws"), []byte("#! "+at(linked, "aws")+" -I\n"), 0o700))
			return g.bin
		},
		"a script that names no whole path": func(g *rig, linked string) string {
			must(t, os.Remove(at(g.bin, "aws")))
			must(t, os.WriteFile(at(g.bin, "aws"), []byte("#!python3\n"), 0o700))
			return g.bin
		},
	} {
		g, linked := newRig(t, fakecloud.Cloud{State: "running"}), t.TempDir()
		g.linked = []string{at(linked, "gone"), linked}
		g.o.Environ = []string{"HOME=" + g.home, "PATH=" + put(g, linked)}
		if _, _, err := g.Find(ctx, p); !reflect.DeepEqual(err, contract.PowerError{Class: contract.PowerNoTool, Message: "aws"}) || len(g.calls()) != 0 {
			t.Errorf("%s: %v", name, err)
		}
	}

	// Linked only after the adoption; on a Mac's disk the folder has more than one spelling.
	g := newRig(t, fakecloud.Cloud{State: "running", Tag: machine})
	g.adopt(p, "")
	for _, spelling := range []string{g.bin, at(filepath.Dir(g.bin), strings.ToUpper(filepath.Base(g.bin))), strings.ToUpper(g.bin)} {
		if _, err := os.Stat(spelling); err != nil {
			continue
		}
		g.linked = []string{spelling}
		if got := g.Do(ctx, machine, "read", p.Hash(), false); got.Class != "no_tool" || len(g.calls()) != 0 {
			t.Errorf("linked as %s: %+v", spelling, got)
		}
	}
	// Another folder of that name is linked: the tool runs, and what it starts by name does not come from there either.
	g.linked = []string{at(t.TempDir(), "Tools")}
	must(t, os.Mkdir(g.linked[0], 0o700))
	g.o.Environ = []string{"HOME=" + g.home, "PATH=" + g.linked[0] + ":" + g.bin + ":./x"}
	if got := g.Do(ctx, machine, "read", p.Hash(), false); got.Class != "ok" {
		t.Fatalf("%+v", got)
	}
	if env := g.calls()[0].Env; !slices.Contains(env, "PATH="+g.bin) {
		t.Errorf("environment %q", env)
	}

	// A script that a program elsewhere runs is a tool like any other.
	must(t, os.Remove(at(g.bin, "aws")))
	must(t, os.WriteFile(at(g.bin, "aws"), []byte("#!/bin/sh\necho '{\"state\":\"running\"}'\n"), 0o700))
	if _, v, err := g.Find(ctx, p); err != nil || v.State != "running" {
		t.Errorf("a script: %+v %v", v, err)
	}
	// A variable that names a program or a file in a linked folder does not reach a tool; a name to look for in PATH does.
	outside := at(t.TempDir(), "python3")
	for _, file := range []string{outside, at(g.linked[0], "python3")} {
		must(t, os.WriteFile(file, nil, 0o700))
	}
	for value, want := range map[string]bool{outside: true, "python3.13": true, at(g.linked[0], "python3"): false, at(g.linked[0], "none"): false, "../python3": false} {
		g.o.Environ = []string{"HOME=" + g.home, "CLOUDSDK_PYTHON=" + value}
		if got := slices.Contains(g.environment("read"), "CLOUDSDK_PYTHON="+value); got != want {
			t.Errorf("CLOUDSDK_PYTHON=%s reaches a tool: %v", value, got)
		}
	}
}

// A tool that hangs goes at the limit, with all it started, also when they ignore the friendly signal.
func TestAToolThatHangs(t *testing.T) {
	t.Parallel()
	g, p := newRig(t, fakecloud.Cloud{State: "stopped", Tag: machine, Fails: map[string]fakecloud.Reply{"start": {Hang: true}}}), plan(t, "aws")
	g.adopt(p, "")
	g.grace = time.Second // the reads before the start need it too: a slow machine takes a moment for a tool's last words
	ctx, end := context.WithCancel(context.Background())
	done := make(chan contract.PowerResult)
	go func() { done <- g.Do(ctx, machine, "start", p.Hash(), false) }()
	var stay []fakecloud.Call // the tool and the program that it started
	for tries := 0; len(stay) < 2 && tries < 6000; tries++ {
		time.Sleep(10 * time.Millisecond)
		for _, c := range g.calls() {
			if slices.Contains(c.Args, "start-instances") || slices.Contains(c.Args, "hang") {
				stay = append(stay, c)
			}
		}
	}
	end()
	if got, want := <-done, result("start", "timeout", "unknown", ""); got != want || len(stay) != 2 {
		t.Errorf("%+v, want %+v; %d programs", got, want, len(stay))
	}
	for _, c := range stay {
		gone := false
		for tries := 0; !gone && tries < 6000; tries++ {
			// In a container nobody may take note of its end ("Z").
			stat, _ := os.ReadFile("/proc/" + strconv.Itoa(c.Pid) + "/stat")
			if gone = errors.Is(syscall.Kill(c.Pid, 0), syscall.ESRCH) || strings.Contains(string(stat), ") Z "); !gone {
				time.Sleep(10 * time.Millisecond)
			}
		}
		if !gone {
			t.Errorf("process %d (%q) is still there", c.Pid, c.Args)
		}
	}

	// By itself at the limit of what it was asked.
	g.commandLimit, g.readLimit = time.Hour, 50*time.Millisecond
	g.set(fakecloud.Cloud{Fails: map[string]fakecloud.Reply{"read": {Hang: true}}})
	if got := g.Do(context.Background(), machine, "start", p.Hash(), false); got.Class != "timeout" {
		t.Errorf("a read over its limit: %+v", got)
	}
}

// More output than the limit is a failure, wherever it goes and however the tool ends; at the limit it is read.
func TestTooMuchOutput(t *testing.T) {
	t.Parallel()
	full := strings.Repeat("x", contract.PowerOutputMaxBytes)
	for want, reply := range map[string]fakecloud.Reply{
		"its answer is not the JSON it was asked for": {Stdout: full},
		"it printed too much":                         {Stdout: full + "x"},
		"it printed too much ":                        {Stderr: full + full, Exit: 1},
	} {
		g, p := newRig(t, fakecloud.Cloud{Fails: map[string]fakecloud.Reply{"read": reply}}), plan(t, "aws")
		g.adopt(p, "work")
		if got, want := g.Do(context.Background(), machine, "read", p.Hash(), false), result("read", "failed", "unknown", strings.TrimSpace(want)); got != want {
			t.Errorf("%+v, want %+v", got, want)
		}
	}
}

// No secret that a tool prints leaves this computer or stays on it: not in the message, not in the log, not in the file.
func TestNoSecretLeaves(t *testing.T) {
	t.Parallel()
	const token = "dop_v1_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const quiet = "startup-script-with-a-password"
	g, p := newRig(t, fakecloud.Cloud{}), plan(t, "aws")
	g.adopt(p, "work")
	for name, c := range map[string]struct {
		reply fakecloud.Reply
		want  string
	}{
		"in the words": {fakecloud.Reply{Exit: 1, Stdout: quiet, Stderr: quiet + "\naws: [ERROR]: bad token " + token + "\n  for x\n"}, "bad token [redacted:digitalocean_token] for x"},
		"in an answer": {fakecloud.Reply{Stdout: quiet + token}, "its answer is not the JSON it was asked for"},
		"no words":     {fakecloud.Reply{Exit: 1, Stdout: quiet + token}, ""},
	} {
		g.set(fakecloud.Cloud{Fails: map[string]fakecloud.Reply{"read": c.reply}})
		if got, want := g.Do(context.Background(), machine, "read", p.Hash(), false), result("read", "failed", "unknown", c.want); got != want {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
	g.set(fakecloud.Cloud{Fails: map[string]fakecloud.Reply{"tag": {Stdout: quiet}, "read": {Exit: 1, Stdout: quiet}}})
	tool := g.Tool(p, SignIn{Tool: filepath.Join(g.bin, "aws"), Name: "work"})
	if made, err := tool(context.Background(), "iam", "create-tags"); err != nil || string(made) != quiet {
		t.Errorf("Tool: %q, %v", made, err)
	}
	if ran := g.commands(); ran[len(ran)-1] != "aws iam create-tags --profile work" {
		t.Errorf("Tool ran %q", ran[len(ran)-1])
	}
	if made, err := tool(context.Background(), "iam", "get"); err == nil || made != nil {
		t.Errorf("a failure gives %q, %v", made, err)
	}
	file, _ := os.ReadFile(g.o.File)
	for place, text := range map[string]string{"the log": g.log.String(), "the file": string(file)} {
		if strings.Contains(text, token) || strings.Contains(text, quiet) || strings.Contains(text, "canary") || text == "" {
			t.Errorf("%s: %s", place, text)
		}
	}
	if !strings.Contains(g.log.String(), "action=read class=failed exit=1 ms=") {
		t.Errorf("the log: %s", g.log.String())
	}
}

// One command at a time for a machine, whatever another machine does.
func TestOneCommandAtATime(t *testing.T) {
	t.Parallel()
	g, p, q := newRig(t, fakecloud.Cloud{State: "running", Tag: machine}), plan(t, "aws"), plan(t, "aws")
	q.MachineID = another
	g.adopt(p, "")
	g.adopt(q, "")
	release, err := g.hold(context.Background(), machine) // as a command that runs
	must(t, err)
	done := make(chan contract.PowerResult)
	go func() { done <- g.Do(context.Background(), machine, "read", p.Hash(), false) }()
	if got := g.Do(context.Background(), another, "read", q.Hash(), false); got.Class != "not_tagged" {
		t.Errorf("another machine: %+v", got)
	}
	ctx, end := context.WithCancel(context.Background())
	end()
	if got := g.Do(ctx, machine, "read", p.Hash(), false); got.Class != "timeout" {
		t.Errorf("a caller that stopped waiting: %+v", got)
	}
	if ran := g.commands(); len(ran) != 1 {
		t.Errorf("ran %q", ran)
	}
	release()
	if got := <-done; got.Class != "ok" {
		t.Errorf("after the other command: %+v", got)
	}
}

// Find tries the tool's default, then the names that the tool lists, at most powerSignInsMax in all. It gives the first
// that sees the server, else the error that helps most; without an answer from the provider it tries only once.
func TestFind(t *testing.T) {
	no := func(text string) fakecloud.Reply { return fakecloud.Reply{Exit: 1, Stderr: "[ERROR]: " + text} }
	missing, ended := no("InvalidInstanceID.NotFound"), no("Token has expired")
	many := strings.Split("abcdefghijklmnopqrst", "")
	blind := map[string]fakecloud.Reply{"": missing}
	for _, n := range many {
		blind[n] = missing
	}
	for name, c := range map[string]struct {
		cloud  fakecloud.Cloud
		class  contract.PowerClass
		signIn string
		runs   int
	}{
		"the second name":      {fakecloud.Cloud{SignIns: []string{"-x", "a", "", "b", "c"}, Blind: map[string]fakecloud.Reply{"": ended, "a": missing}}, "ok", "b", 4},
		"no name of very many": {fakecloud.Cloud{SignIns: many, Blind: blind}, "not_found", "", contract.PowerSignInsMax + 1},
		"a name that ended":    {fakecloud.Cloud{SignIns: []string{"a", "b"}, Blind: map[string]fakecloud.Reply{"": missing, "a": ended, "b": missing}}, "not_signed_in", "", 4},
		"no connection":        {fakecloud.Cloud{SignIns: many, Blind: map[string]fakecloud.Reply{"": no("Could not connect to the endpoint URL")}}, "unreachable", "", 1},
		"no list":              {fakecloud.Cloud{Blind: blind, Fails: map[string]fakecloud.Reply{"list": no("x")}}, "not_found", "", 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t, c.cloud)
			s, _, err := g.Find(context.Background(), plan(t, "aws"))
			if classOf(err) != c.class || s.Name != c.signIn {
				t.Errorf("%+v, %v; want %s", s, err, c.class)
			}
			if ran := g.commands(); len(ran) != c.runs {
				t.Errorf("%d runs: %q", len(ran), ran)
			}
		})
	}
}

// The owner switched the tool's default to another account: the one that sees the server is found again and kept.
func TestSwitchedDefault(t *testing.T) {
	t.Parallel()
	missing := fakecloud.Reply{Exit: 1, Stderr: "hcloud: Server not found: 42000001"}
	g, p := newRig(t, fakecloud.Cloud{State: "running", Tag: machine, SignIns: []string{"other", "main"},
		Blind: map[string]fakecloud.Reply{"": missing, "other": missing}}), plan(t, "hetzner")
	g.adopt(p, "")
	for _, c := range []struct {
		action contract.PowerAction
		runs   int
	}{{"stop", 5}, {"read", 1}} { // the default, the list, other, main, the stop; later only main
		if got := g.Do(context.Background(), machine, c.action, p.Hash(), false); got.Class != "ok" {
			t.Errorf("%s: %+v", c.action, got)
		}
		if ran := g.commands(); len(ran) != c.runs || !strings.Contains(ran[len(ran)-1], "--context main") {
			t.Errorf("ran %q", ran)
		}
	}
}

// The tool moved to another folder of PATH, as with a new installation: it is found again and kept.
func TestToolThatMoved(t *testing.T) {
	t.Parallel()
	g, p := newRig(t, fakecloud.Cloud{State: "running", Tag: machine}), plan(t, "aws")
	g.adopt(p, "work")
	other := t.TempDir()
	must(t, os.Rename(filepath.Join(g.bin, "aws"), filepath.Join(other, "aws")))
	if got := g.Do(context.Background(), machine, "read", p.Hash(), false); got.Class != "no_tool" {
		t.Errorf("nowhere in PATH: %+v", got)
	}
	g.o.Environ = []string{"HOME=" + g.home, "PATH=" + g.bin + ":" + other}
	for range 2 {
		if got := g.Do(context.Background(), machine, "read", p.Hash(), false); got.Class != "ok" {
			t.Errorf("in another folder: %+v", got)
		}
	}
	if raw, _ := os.ReadFile(g.o.File); !bytes.Contains(raw, []byte(`"tool": "`+filepath.Join(other, "aws")+`"`)) || !bytes.Contains(raw, []byte(`"signIn": "work"`)) {
		t.Errorf("kept %s", raw)
	}
}

// A server becomes a machine's only with a proof that it is the owner's: an address that is no private one, or its name and
// the owner's yes. One that belongs to another machine changes hands only when that one is gone.
func TestAdoptWantsAProof(t *testing.T) {
	seen := func(address string) Proof { return Proof{Seen: []netip.Addr{netip.MustParseAddr(address)}} }
	for name, c := range map[string]struct {
		tag   string
		proof Proof
		want  error
		copy  bool // of another server, whose tags it has
	}{
		"an address":                     {"", here, nil, false},
		"its name":                       {"", Proof{Name: "build-box"}, nil, false},
		"this machine's already":         {machine, here, nil, false},
		"only this machine's tag":        {machine, Proof{}, nil, false},
		"a copy with this machine's tag": {machine, Proof{}, contract.PowerError{Class: "not_adopted", Message: "nothing shows that build-box is this server"}, true},
		"a copy that he says yes to":     {machine, Proof{Name: "build-box"}, nil, true},
		"a machine's that is gone":       {another, Proof{Seen: here.Seen, Gone: another}, nil, false},
		"nothing":                        {"", Proof{}, contract.PowerError{Class: "not_adopted", Message: "nothing shows that build-box is this server"}, false},
		"a private address":              {"", seen("10.0.0.2"), contract.PowerError{Class: "not_adopted", Message: "nothing shows that build-box is this server"}, false},
		"another address":                {"", seen("203.0.113.8"), contract.PowerError{Class: "not_adopted", Message: "nothing shows that build-box is this server"}, false},
		"another name":                   {"", Proof{Name: "gpu-box"}, contract.PowerError{Class: "not_adopted", Message: "nothing shows that build-box is this server"}, false},
		"another machine's":              {another, here, contract.PowerError{Class: "not_tagged", Message: "the server belongs to the machine " + another}, false},
		"another's, and a third is gone": {another, Proof{Seen: here.Seen, Gone: "dev_x"}, contract.PowerError{Class: "not_tagged", Message: "the server belongs to the machine " + another}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := plan(t, "aws")
			first := p
			if c.copy {
				first.ID = "i-0fedcba9876543210"
			}
			g := newRig(t, fakecloud.Cloud{State: "running", Tag: c.tag, Server: first.ServerTag()})
			err := g.Adopt(context.Background(), p, SignIn{Tool: filepath.Join(g.bin, "aws")}, c.proof)
			runs := map[bool]int{true: 3, false: 1}[c.want == nil] // the read, the tag, the read
			if !reflect.DeepEqual(err, c.want) || len(g.calls()) != runs || (len(g.Known()) == 1) != (c.want == nil) {
				t.Errorf("%v, want %v; known %v", err, c.want, g.Known())
			}
		})
	}
	// The tag alone shows nothing while this computer keeps another plan for the machine: a copy of a server can carry it.
	p := plan(t, "aws")
	g := newRig(t, fakecloud.Cloud{State: "running", Tag: machine, Server: p.ServerTag()})
	older := p
	older.ID = "i-0fedcba9876543210"
	g.adopt(older, "")
	s := SignIn{Tool: filepath.Join(g.bin, "aws")}
	if err := g.Adopt(context.Background(), p, s, Proof{}); classOf(err) != "not_adopted" || len(g.calls()) != 1 || g.Known()[machine] != older.Hash() {
		t.Errorf("a copied tag: %v, known %v", err, g.Known())
	}
	must(t, g.Adopt(context.Background(), p, s, here))
	must(t, g.Adopt(context.Background(), p, s, Proof{})) // the plan that it keeps is no other one
	if g.Known()[machine] != p.Hash() {
		t.Errorf("known %v", g.Known())
	}
	// Hetzner and DigitalOcean give a copy no tags, so there the first one is enough.
	g, p = newRig(t, fakecloud.Cloud{State: "running", Tag: machine}), plan(t, "hetzner")
	must(t, g.Adopt(context.Background(), p, SignIn{Tool: filepath.Join(g.bin, "hcloud")}, Proof{}))
	// A server without a name is asked about by its id.
	g, p = newRig(t, fakecloud.Cloud{Fails: map[string]fakecloud.Reply{"read": {Stdout: `{"state":"running","tags":null}`}}}), plan(t, "aws")
	want := contract.PowerError{Class: "not_adopted", Message: "nothing shows that " + p.ID + " is this server"}
	if err := g.Adopt(context.Background(), p, SignIn{Tool: filepath.Join(g.bin, "aws")}, Proof{}); !reflect.DeepEqual(err, want) {
		t.Errorf("%v, want %v", err, want)
	}
}

// The sign-in that sees the server first may only look. Another one that may tag it is found and kept.
func TestAdoptWithAnotherSignIn(t *testing.T) {
	t.Parallel()
	no := fakecloud.Reply{Exit: 254, Stderr: "aws: [ERROR]: An error occurred (UnauthorizedOperation) when calling the CreateTags operation: No."}
	g, p := newRig(t, fakecloud.Cloud{State: "running", SignIns: []string{"readonly", "admin"}, Fails: map[string]fakecloud.Reply{"tag@": no, "tag@readonly": no}}), plan(t, "aws")
	s, _, err := g.Find(context.Background(), p)
	must(t, err)
	must(t, g.Adopt(context.Background(), p, s, here))
	if ran := g.commands(); len(ran) != 7 || !strings.Contains(ran[6], " describe-instances ") || !strings.Contains(ran[6], " --profile admin ") {
		t.Errorf("ran %q", ran) // Find; the read, the tag, the list, two tags, the read
	}
	if raw, _ := os.ReadFile(g.o.File); !bytes.Contains(raw, []byte(`"signIn": "admin"`)) {
		t.Errorf("kept %s", raw)
	}
	// Nobody may: the error is the one of the sign-in that saw the server.
	g.set(fakecloud.Cloud{State: "running", SignIns: []string{"readonly"}, Fails: map[string]fakecloud.Reply{"tag": no}})
	if err := g.Adopt(context.Background(), p, s, here); classOf(err) != "not_allowed" {
		t.Errorf("nobody may tag it: %v", err)
	}
}

// A plan is kept only once the provider shows the tag; the file is the owner's alone and outlives a broken one.
func TestAdopt(t *testing.T) {
	t.Parallel()
	ctx, p := context.Background(), plan(t, "digitalocean")
	g := newRig(t, fakecloud.Cloud{State: "active", Fails: map[string]fakecloud.Reply{"tag": {}}})
	s := SignIn{Tool: filepath.Join(g.bin, "doctl")}
	waiting, stop := context.WithCancel(ctx)
	go func() { // after a read, the tag and two more reads
		defer stop()
		for n, tries := 0, 0; n < 4 && tries < 6000; tries++ {
			time.Sleep(10 * time.Millisecond)
			n += len(g.calls())
		}
	}()
	if err := g.Adopt(waiting, p, s, here); classOf(err) != "not_tagged" || len(g.Known()) != 0 {
		t.Errorf("a tag that never shows: %v, known %v", err, g.Known())
	}
	<-waiting.Done()
	g.set(fakecloud.Cloud{Fails: map[string]fakecloud.Reply{"tag": {Exit: 1, Stdout: `{"errors":[{"detail":"POST https://x: 403 (request \"1\") no"}]}`}}})
	if err := g.Adopt(ctx, p, s, here); !reflect.DeepEqual(err, contract.PowerError{Class: "not_allowed", Message: `POST https://x: 403 (request "1") no`}) || len(g.Known()) != 0 {
		t.Errorf("a tag that is refused: %v, known %v", err, g.Known())
	}
	g.set(fakecloud.Cloud{State: "active"})
	must(t, os.MkdirAll(filepath.Dir(g.o.File), 0o700))
	must(t, os.WriteFile(g.o.File, []byte(`{"broken`), 0o644))
	if got := g.Known(); len(got) != 0 {
		t.Errorf("a broken file: %v", got)
	}
	must(t, g.Adopt(ctx, p, s, here))
	st, err := os.Stat(g.o.File)
	must(t, err)
	if st.Mode().Perm() != 0o600 || len(g.Known()) != 1 {
		t.Errorf("%v, known %v", st.Mode(), g.Known())
	}
	// A disk that takes no write leaves the file as it was.
	must(t, os.Chmod(filepath.Dir(g.o.File), 0o500))
	defer os.Chmod(filepath.Dir(g.o.File), 0o700)
	if err := g.Forget(machine); os.Getuid() != 0 && (classOf(err) != "failed" || len(g.Known()) != 1) {
		t.Errorf("Forget without a write: %v, known %v", err, g.Known())
	}
}

// At home no tool runs: a packet starts the server, and only its helper stops it.
func TestHome(t *testing.T) {
	t.Parallel()
	ctx, g, p := context.Background(), newRig(t, fakecloud.Cloud{}), plan(t, "home")
	s, v, err := g.Find(ctx, p)
	if err != nil || s != (SignIn{}) || v.State != contract.ServerUnknown {
		t.Errorf("Find: %+v %+v %v", s, v, err)
	}
	// A rented server can look like one at home, so a computer keeps it only when it sees it there itself.
	g.elsewhere = true
	if err := g.Adopt(ctx, p, s, here); classOf(err) != "unreachable" || len(g.Known()) != 0 {
		t.Errorf("a server that nobody has seen at home: %v, known %v", err, g.Known())
	}
	g.elsewhere = false
	must(t, g.Adopt(ctx, p, s, Proof{}))
	for action, class := range map[contract.PowerAction]contract.PowerClass{"read": "ok", "start": "ok", "stop": "no_way"} {
		if got, want := g.Do(ctx, machine, action, p.Hash(), true), result(action, class, "unknown", ""); got != want {
			t.Errorf("%+v, want %+v", got, want)
		}
	}
	if len(g.woken) != 1 || !reflect.DeepEqual(g.woken[0], *p.Card) {
		t.Errorf("woke %+v", g.woken)
	}
	g.wakeErr = contract.PowerError{Class: "unreachable", Message: "elsewhere"}
	if got, want := g.Do(ctx, machine, "start", p.Hash(), true), result("start", "unreachable", "unknown", "elsewhere"); got != want {
		t.Errorf("%+v, want %+v", got, want)
	}
	if ran := g.commands(); len(ran) != 0 {
		t.Errorf("ran %q", ran)
	}
}

func TestSameServer(t *testing.T) {
	v := View{Addresses: []netip.Prefix{netip.MustParsePrefix("203.0.113.7/32"), netip.MustParsePrefix("10.0.0.2/32"), netip.MustParsePrefix("2001:db8:1::/64")}}
	for seen, want := range map[string]bool{
		"203.0.113.7": true, "::ffff:203.0.113.7": true, "2001:db8:1::1": true,
		"203.0.113.8": false, "10.0.0.7": false, "2001:db8:2::1": false, "127.0.0.1": false,
		// The first server of every network of Azure's has the same one.
		"10.0.0.2": false, "::ffff:10.0.0.2": false,
	} {
		if got := SameServer(v, []netip.Addr{{}, netip.MustParseAddr(seen)}); got != want {
			t.Errorf("%s: %v", seen, got)
		}
	}
	if SameServer(View{}, []netip.Addr{netip.MustParseAddr("203.0.113.7")}) || SameServer(v, nil) {
		t.Error("nothing is the same server")
	}
}

// Untag tries again until the tag is gone, and touches no other machine's.
func TestUntag(t *testing.T) {
	t.Parallel()
	ctx, p := context.Background(), plan(t, "aws")
	for name, c := range map[string]struct {
		cloud fakecloud.Cloud
		want  contract.PowerClass
		runs  int
		tag   string
	}{
		"not signed in": {fakecloud.Cloud{State: "running", Tag: machine, Fails: map[string]fakecloud.Reply{
			"untag": {Exit: 253, Stderr: "aws: [ERROR]: Unable to locate credentials."}}}, "not_signed_in", 2, machine},
		"another machine's by now": {fakecloud.Cloud{State: "running", Tag: another}, "ok", 1, another},
		"a server that is gone":    {fakecloud.Cloud{Tag: machine, Fails: map[string]fakecloud.Reply{"read": {Stdout: "null\n"}}}, "ok", 2, machine},
	} {
		g := newRig(t, c.cloud)
		g.adopt(p, "")
		must(t, g.Untag(ctx, machine)) // nobody forgot it
		if len(g.calls()) != 0 || len(g.Known()) != 1 {
			t.Errorf("%s: a machine that is not forgotten lost its tag", name)
		}
		must(t, g.Forget(machine))
		err := g.Untag(ctx, machine)
		if ran := g.commands(); classOf(err) != c.want || len(ran) != c.runs || (len(g.Forgotten()) == 0) != (c.want == "ok") {
			t.Errorf("%s: %v after %q, still %v", name, err, ran, g.Forgotten())
		}
	}
	g, home := newRig(t, fakecloud.Cloud{}), plan(t, "home")
	g.adopt(home, "")
	must(t, g.Forget(machine))
	must(t, g.Untag(ctx, machine))
	if len(g.commands()) != 0 || len(g.Forgotten()) != 0 {
		t.Error("at home there is no tag")
	}
}
