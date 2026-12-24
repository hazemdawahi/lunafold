package contract

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func powerExample(t *testing.T, name string, v any) {
	t.Helper()
	readJSON(t, filepath.Join(contractsDir, "examples", "power", name+".json"), v)
}

// The normative examples, the Go tables, the classes and the patterns say the same (contracts/ts has the same test).
func TestPowerTables(t *testing.T) {
	var providers PowerProviders
	powerExample(t, "PowerProviders", &providers)
	if !reflect.DeepEqual(PowerTable, providers) {
		t.Errorf("PowerTable %+v, example %+v", PowerTable, providers)
	}
	var words PowerErrors
	powerExample(t, "PowerErrors", &words)
	if !reflect.DeepEqual(PowerErrorTable(), words) {
		t.Errorf("PowerErrorTable %+v, example %+v", PowerErrorTable(), words)
	}
	s := schemas(t)
	var classes []string
	for _, c := range PowerClasses {
		classes = append(classes, string(c))
	}
	if got := enumOf(t, s.def("power/PowerClass")); !slices.Equal(got, classes) {
		t.Errorf("PowerClasses %v, schema %v", classes, got)
	}
	for f, re := range powerPatterns() {
		if got := s.def("power/" + string(f)).v.(map[string]any)["pattern"]; got != re.String() {
			t.Errorf("%s: Go %s, schema %v", f, re, got)
		}
	}
}

// Every example of a plan passes Check and every invalid one fails, before anything could use it.
func TestPowerPlanCheck(t *testing.T) {
	seen := 0
	for _, ex := range examples(t) {
		if ex.key != "power/PowerPlan" {
			continue
		}
		seen++
		raw, err := os.ReadFile(ex.path)
		if err != nil {
			t.Fatal(err)
		}
		var p PowerPlan
		err = strictDecode(raw, &p)
		if err == nil {
			err = p.Check()
		}
		if (err != nil) != ex.invalid {
			t.Errorf("%s: %v", ex.path, err)
		}
	}
	if seen < 10 {
		t.Fatalf("%d plans", seen)
	}
	for f := range powerPatterns() {
		for _, v := range []string{"", "-", "--help", " ", "a b", "x\n", "$(id)", "`id`", "'", `"`, "a;b", "../x", "-q:build-farm", ".:build-farm"} {
			if f.Valid(v) {
				t.Errorf("%s takes %q", f, v)
			}
		}
	}
	for group, want := range map[string]bool{"build": true, "Größe.1": true, ".": false, "..": false} {
		vm := "/subscriptions/11111111-2222-4333-8444-555555555555/resourceGroups/" + group + "/providers/Microsoft.Compute/virtualMachines/x"
		if got := FieldAzureVM.Valid(vm); got != want {
			t.Errorf("the resource group %q: %v", group, got)
		}
	}
}

func TestPowerPlanOf(t *testing.T) {
	const machine = "dev_01m3f0e8y8fyaaajtar921sh8d"
	for facts, plan := range map[string]string{
		"aws": "aws", "gcp": "gcp", "azure": "azure", "hetzner": "hetzner", "digitalocean-gpu": "digitalocean", "home": "home",
	} {
		var f HostFacts
		var want PowerPlan
		powerExample(t, "HostFacts."+facts, &f)
		powerExample(t, "PowerPlan."+plan, &want)
		if got, no := PowerPlanOf(machine, f); no != "" || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v (%s), want %+v", facts, got, no, want)
		}
	}
	home := func(change func(*HostCard)) HostFacts {
		var f HostFacts
		powerExample(t, "HostFacts.home", &f)
		change(f.Card)
		return f
	}
	var group, disk, other HostFacts
	powerExample(t, "HostFacts.aws-group", &group)
	powerExample(t, "HostFacts.azure-local-system-disk", &disk)
	powerExample(t, "HostFacts.other", &other)
	for _, c := range []struct {
		facts HostFacts
		want  NoPlan
	}{
		{group, NoPlanGrouped},
		{disk, NoPlanSystemDisk},
		{other, NoPlanProvider},
		{HostFacts{Provider: "a-later-one", ID: "1", LocalDisks: LocalDisksNo}, NoPlanProvider},
		{HostFacts{Provider: HostAWS, ID: "i-0123456789abcdef0", LocalDisks: LocalDisksUnknown}, NoPlanIDs},
		{HostFacts{Provider: HostHome, LocalDisks: LocalDisksNo}, NoPlanIDs},
		{home(func(c *HostCard) { c.Wired = false }), NoPlanWiFi},
		{home(func(c *HostCard) { c.Wake = WakeNo }), NoPlanWake},
		{home(func(c *HostCard) { c.Wake = WakeOff }), ""},
		{home(func(c *HostCard) { c.Wake, c.GatewayMac = WakeUnknown, "" }), ""},
		{home(func(c *HostCard) { c.Name = "$(id)" }), NoPlanIDs},
	} {
		if _, no := PowerPlanOf(machine, c.facts); no != c.want {
			t.Errorf("%+v: %q, want %q", c.facts, no, c.want)
		}
	}
	// A server that would start again without Lunafold has no plan, whoever its provider is.
	for _, name := range []string{"aws", "gcp", "azure", "hetzner", "digitalocean-gpu", "home"} {
		var f HostFacts
		powerExample(t, "HostFacts."+name, &f)
		f.ComesBack = false
		if _, no := PowerPlanOf(machine, f); no != NoPlanNoReturn {
			t.Errorf("%s: %q", name, no)
		}
	}
}

// The hash names the server and nothing that can change about it, over sorted keys without spaces or absent fields, so
// another program finds the same one. The first value here is that of
// `jq -cS '{machineId,provider,mac:.card.mac}' PowerPlan.home.json | tr -d '\n' | shasum -a 256`.
func TestPowerPlanHash(t *testing.T) {
	for name, want := range map[string]string{
		"home": "5de44b8be08dcb5ccfecf2ca73c70148e3266a058525eb6022df4669e2a3d6b3",
		"aws":  "079e1b8b07dce0536102d3083cccfa6b83b5a4328e439a547185698a2f9e9745",
	} {
		var p PowerPlan
		powerExample(t, "PowerPlan."+name, &p)
		if got := p.Hash(); got != want {
			t.Errorf("%s: hash %s, want %s", name, got, want)
		}
		// Resized, with another disk, or behind another router it is still the same server.
		p.Size, p.LocalDisks = "another.size", LocalDisksUnknown
		if p.Card != nil {
			p.Card.IP, p.Card.GatewayMac, p.Card.Wake = "10.0.0.7/8", "", WakeOff
		}
		if got := p.Hash(); got != want {
			t.Errorf("%s: a change that leaves the server the same gives the hash %s", name, got)
		}
	}
	seen := map[string]bool{}
	for _, change := range []func(*PowerPlan){
		func(*PowerPlan) {}, func(p *PowerPlan) { p.MachineID = "dev_01m3f0e8y8fyaaajtar921sh8e" }, func(p *PowerPlan) { p.Provider = "x" },
		func(p *PowerPlan) { p.ID = "x" }, func(p *PowerPlan) { p.Region = "x" }, func(p *PowerPlan) { p.Zone = "x" },
		func(p *PowerPlan) { p.Project = "x" }, func(p *PowerPlan) { p.Account = "x" }, func(p *PowerPlan) { p.Card = &HostCard{Mac: "x"} },
	} {
		var p PowerPlan
		powerExample(t, "PowerPlan.aws", &p)
		change(&p)
		seen[p.Hash()] = true
	}
	if len(seen) != 9 {
		t.Errorf("9 servers have %d hashes", len(seen))
	}
}

// Only a host where a power-off from inside does what the provider's own stop does, and that Lunafold can start again
// (power.md §6.1).
func TestPowerOffInside(t *testing.T) {
	card := func(change func(*HostCard)) *HostCard {
		c := HostCard{Name: "enp5s0", Mac: "a8:a1:59:12:34:56", IP: "192.168.1.20/24", Wired: true, Wake: WakeOn}
		change(&c)
		return &c
	}
	google := func(change func(*HostFacts)) HostFacts {
		f := HostFacts{Provider: HostGCP, ID: "build-box", Zone: "us-central1-a", Project: "build-farm", LocalDisks: LocalDisksNo, ComesBack: true}
		change(&f)
		return f
	}
	same := func(*HostCard) {}
	for _, c := range []struct {
		facts HostFacts
		want  string // at home, once a laptop has seen the server there
	}{
		{HostFacts{Provider: HostHetzner, ID: "1", LocalDisks: LocalDisksNo, ComesBack: true}, "yes"},
		{HostFacts{Provider: HostHetzner, ID: "1", LocalDisks: LocalDisksNo}, "no"}, // it would start without Lunafold
		{HostFacts{Provider: HostHetzner, LocalDisks: LocalDisksNo, ComesBack: true}, "no"},
		{HostFacts{Provider: HostDigitalOcean, ID: "1", LocalDisks: LocalDisksNo, ComesBack: true}, "yes"},
		{HostFacts{Provider: HostDigitalOcean, ID: "1", LocalDisks: LocalDisksUnknown, ComesBack: true}, "no"}, // nobody said yes to the erase
		{HostFacts{Provider: HostDigitalOcean, LocalDisks: LocalDisksNo, ComesBack: true}, "no"},
		{HostFacts{Provider: HostHome, LocalDisks: LocalDisksNo, ComesBack: true}, "no"},
		{HostFacts{Provider: HostHome, LocalDisks: LocalDisksNo, ComesBack: true, Card: card(same)}, "wakes:enp5s0"},
		{HostFacts{Provider: HostHome, LocalDisks: LocalDisksNo, ComesBack: true, Card: card(func(c *HostCard) { c.Wake = WakeOff })}, "wakes:enp5s0"},
		{HostFacts{Provider: HostHome, LocalDisks: LocalDisksNo, ComesBack: true, Card: card(func(c *HostCard) { c.Wake = WakeNo })}, "no"},
		{HostFacts{Provider: HostHome, LocalDisks: LocalDisksNo, ComesBack: true, Card: card(func(c *HostCard) { c.Wired = false })}, "no"},
		{HostFacts{Provider: HostHome, LocalDisks: LocalDisksNo, ComesBack: true, Card: card(func(c *HostCard) { c.Name = "a;b" })}, "no"},
		{google(func(*HostFacts) {}), "yes"},
		{google(func(f *HostFacts) { f.LocalDisks = LocalDisksUnknown }), "no"},
		{google(func(f *HostFacts) { f.LocalDisks = LocalDisksYes }), "no"},
		{google(func(f *HostFacts) { f.Spot = true }), "no"},
		{google(func(f *HostFacts) { f.Grouped = true }), "no"},
		{google(func(f *HostFacts) { f.Zone = "" }), "no"},
		{HostFacts{Provider: HostAWS, ID: "i-0123456789abcdef0", Region: "us-east-1", Account: "111122223333", LocalDisks: LocalDisksNo, ComesBack: true}, "no"},
		{HostFacts{Provider: HostAzure, LocalDisks: LocalDisksNo, ComesBack: true}, "no"},
		{HostFacts{Provider: HostOther, LocalDisks: LocalDisksNo, ComesBack: true}, "no"},
		{HostFacts{}, "no"},
	} {
		if got := c.facts.PowerOffInside(true); got != c.want {
			t.Errorf("%+v: %v, want %s", c.facts, got, c.want)
		}
		want := c.want
		if c.facts.Provider == HostHome {
			want = "no" // a rented server can look like one at home
		}
		if got := c.facts.PowerOffInside(false); got != want {
			t.Errorf("%+v, seen by no laptop: %v, want %s", c.facts, got, want)
		}
	}
}

// What the tools print, as aws 2.34.21, gcloud 596.0.1, hcloud 1.72.1 and doctl 2.20.0 printed it for a made-up API on
// this machine; the az lines follow its published source and error lists.
func TestClassifyPower(t *testing.T) {
	const awsError = "\naws: [ERROR]: An error occurred (%) when calling the StartInstances operation (reached max retries: 0): "
	const doError = `{"errors":[{"detail":"POST https://api.digitalocean.com/v2/droplets/42/actions: % (request \"4d9d\") `
	for _, c := range []struct {
		provider HostProvider
		text     string
		want     PowerClass
	}{
		{HostAWS, strings.Replace(awsError, "%", "InsufficientInstanceCapacity", 1) + "Insufficient capacity.", PowerNoCapacity},
		{HostAWS, strings.Replace(awsError, "%", "VcpuLimitExceeded", 1), PowerNoCapacity},
		{HostAWS, strings.Replace(awsError, "%", "RequestLimitExceeded", 1), PowerUnreachable},
		{HostAWS, strings.Replace(awsError, "%", "IncorrectInstanceState", 1), PowerBusy},
		{HostAWS, strings.Replace(awsError, "%", "InvalidInstanceID.NotFound", 1), PowerNotFound},
		{HostAWS, strings.Replace(awsError, "%", "UnauthorizedOperation", 1) + "Encoded authorization failure message: xSSOx", PowerNotAllowed},
		{HostAWS, strings.Replace(awsError, "%", "OperationNotPermitted", 1), PowerProtected},
		{HostAWS, strings.Replace(awsError, "%", "UnsupportedOperation", 1), PowerNoWay},
		{HostAWS, strings.Replace(awsError, "%", "AuthFailure", 1), PowerNotSignedIn},
		{HostAWS, "aws: [ERROR]: Unable to locate credentials. You can configure credentials by running \"aws login\".", PowerNotSignedIn},
		{HostAWS, "aws: [ERROR]: Error loading SSO Token: Token for s does not exist", PowerNotSignedIn},
		{HostAWS, "aws: [ERROR]: The config profile (work) could not be found", PowerNotSignedIn},
		{HostAWS, "aws: [ERROR]: Could not connect to the endpoint URL: \"https://ec2.us-east-1.amazonaws.com/\"", PowerUnreachable},
		{HostGCP, "Starting instance(s) x...\n.....failed.\nERROR: (gcloud.compute.instances.start) The zone 'projects/p/zones/z' does not have enough\n  resources available to fulfill the request.", PowerNoCapacity},
		{HostGCP, "message: A n1-standard-8 VM instance with 1 nvidia-tesla-t4 accelerator(s) is currently\n  unavailable in the us-central1-a zone.", PowerNoCapacity},
		{HostGCP, "ERROR: (gcloud.compute.instances.start)  - Quota 'NVIDIA_T4_GPUS' exceeded.  Limit: 1.0 in region us-central1.", PowerNoCapacity},
		{HostGCP, "ERROR: (gcloud.compute.instances.stop) HTTPError 400: VM has a Local SSD attached but an undefined value for `discard-local-ssd`.", PowerWouldErase},
		{HostGCP, "ERROR: (gcloud.compute.instances.describe) Could not fetch resource:\n - The resource 'projects/p/zones/z/instances/x' was not found", PowerNotFound},
		{HostGCP, "ERROR: (gcloud.compute.instances.start) HTTPError 403: Required 'compute.instances.start' permission for 'projects/p'", PowerNotAllowed},
		{HostGCP, "ERROR: (gcloud.compute.instances.start) You do not currently have an active account selected.\nPlease run:\n\n  $ gcloud auth login", PowerNotSignedIn},
		{HostGCP, "ERROR: (gcloud.compute.instances.start) HTTPError 400: The resource 'projects/p/zones/z/instances/x' is not ready", PowerBusy},
		{HostGCP, "ERROR: (gcloud.compute.instances.describe) Could not fetch resource:\n - The service is currently unavailable.", PowerUnreachable},
		{HostGCP, "ERROR: gcloud crashed (ConnectionError): HTTPSConnectionPool(host='compute.googleapis.com', port=443): Max retries exceeded", PowerUnreachable},
		{HostAzure, "ERROR: (AuthorizationFailed) The client 'x' does not have authorization to perform action 'Microsoft.Compute/virtualMachines/start/action'", PowerNotAllowed},
		{HostAzure, "ERROR: (ResourceNotFound) The Resource 'Microsoft.Compute/virtualMachines/x' under resource group 'g' was not found.", PowerNotFound},
		{HostAzure, "ERROR: (ZonalAllocationFailed) Allocation failed.", PowerNoCapacity},
		{HostAzure, "ERROR: (OperationNotAllowed) Operation could not be completed as it results in exceeding approved Total Regional Cores quota.", PowerNoCapacity},
		{HostAzure, "ERROR: (OperationNotAllowed) Operation 'start' is not allowed on VM 'x' since another operation is in progress.", PowerBusy},
		{HostAzure, "ERROR: (OperationNotAllowed) Operation 'start' is not allowed on VM 'x' since the VM is marked for deletion.", PowerNoWay},
		{HostAzure, "ERROR: (ScopeLocked) The scope 'x' cannot perform write operation", PowerProtected},
		{HostAzure, "ERROR: Please run 'az login' to setup account.", PowerNotSignedIn},
		{HostAzure, "ERROR: AADSTS700082: The refresh token has expired due to inactivity.", PowerNotSignedIn},
		{HostAzure, "ERROR: Subscription 'x' not found. Check the spelling and casing and try again.", PowerNotSignedIn},
		{HostHetzner, "hcloud: server is locked (locked, corr-1)", PowerBusy},
		{HostHetzner, "hcloud: error during placement (resource_unavailable, corr-1)", PowerNoCapacity},
		{HostHetzner, "hcloud: insufficient permissions (forbidden, corr-1)", PowerNotAllowed},
		{HostHetzner, "hcloud: the token you are using is invalid (unauthorized, corr-1)", PowerNotSignedIn},
		{HostHetzner, "Warning: active context \"x\" not found\nhcloud: no active context or token (see `hcloud context --help`)", PowerNotSignedIn},
		{HostHetzner, "hcloud: Server not found: 42", PowerNotFound},
		{HostHetzner, "hcloud: limit of 3600 requests per hour reached (rate_limit_exceeded, corr-1)", PowerUnreachable},
		{HostDigitalOcean, strings.Replace(doError, "%", "401", 1), PowerNotSignedIn},
		{HostDigitalOcean, strings.Replace(doError, "%", "403", 1), PowerNotAllowed},
		{HostDigitalOcean, strings.Replace(doError, "%", "404", 1), PowerNotFound},
		{HostDigitalOcean, strings.Replace(doError, "%", "422", 1) + "Droplet already has a pending event.", PowerBusy},
		{HostDigitalOcean, `{"errors":[{"detail":"Unable to initialize DigitalOcean API client: access token is required."}]}`, PowerNotSignedIn},
		{HostDigitalOcean, `{"errors":[{"detail":"Post \"https://api.digitalocean.com/v2/x\": dial tcp: lookup api.digitalocean.com: no such host"}]}`, PowerUnreachable},
		{HostAWS, "something new", PowerFailed},
		{HostAWS, "", PowerFailed},
		{HostOther, "UnauthorizedOperation", PowerFailed},
	} {
		if got := ClassifyPower(c.provider, c.text); got != c.want {
			t.Errorf("%s %q: %s, want %s", c.provider, c.text, got, c.want)
		}
	}
}

// A report's hash is its plan's (power.md §10.1): whoever adopts and whoever orders compare it.
func TestPowerReportHash(t *testing.T) {
	for _, name := range []string{"PowerReport", "PowerReport.aws"} {
		var r PowerReport
		powerExample(t, name, &r)
		if got := r.Plan.Hash(); got != r.PlanHash {
			t.Errorf("%s: %s, the plan's hash is %s", name, r.PlanHash, got)
		}
	}
}
