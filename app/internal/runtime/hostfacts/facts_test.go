package hostfacts

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// at is the time of the contract's examples.
const at = 1797431405000

// secret stands where the real services hold user data, startup scripts and tokens.
const secret = "SECRET-that-nobody-may-read"

// Every test runs with a proxy in the environment that no request may go through.
func TestMain(m *testing.M) {
	for _, name := range []string{"HTTP_PROXY", "http_proxy", "ALL_PROXY"} {
		os.Setenv(name, "http://127.0.0.1:1")
	}
	os.Exit(m.Run())
}

// root writes a fake /sys or /proc; a value "-> x" is a link to x.
func root(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		var err error
		if target, ok := strings.CutPrefix(text, "-> "); ok {
			err = os.Symlink(target, path)
		} else {
			err = os.WriteFile(path, []byte(text+"\n"), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// service is a stand-in of a metadata service: it wants its provider's header, answers from a list and notes what it
// was asked. status changes the answer to one path; a negative one never answers.
type service struct {
	header, value string
	answers       map[string]string
	status        map[string]int

	mu    sync.Mutex
	asked []string
	stop  chan struct{}
}

func (s *service) start(t *testing.T) string {
	s.stop = make(chan struct{})
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(s.stop) })
	// 0.0.0.0 is this computer too, but Go would use a proxy for it.
	return strings.Replace(srv.URL, "127.0.0.1", "0.0.0.0", 1)
}

func (s *service) calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

func (s *service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.asked = append(s.asked, r.Method+" "+r.URL.RequestURI())
	first := len(s.asked) == 1
	s.mu.Unlock()
	path := r.URL.RequestURI()
	switch code := s.status[path]; {
	case code < 0:
		<-s.stop
		return
	case code == http.StatusTooManyRequests && !first:
	case code == http.StatusFound:
		http.Redirect(w, r, "/elsewhere", code)
		return
	case code != 0:
		http.Error(w, secret, code)
		return
	}
	if path == "/latest/api/token" {
		if r.Method != http.MethodPut || r.Header.Get("X-aws-ec2-metadata-token-ttl-seconds") != "60" {
			http.Error(w, secret, http.StatusBadRequest)
			return
		}
	} else if r.Method != http.MethodGet || r.Header.Get(s.header) != s.value || r.Header.Get("X-Forwarded-For") != "" {
		http.Error(w, secret, http.StatusUnauthorized)
		return
	}
	body, ok := s.answers[path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write([]byte(body))
}

const awsMapping = "/latest/meta-data/block-device-mapping/"

const awsDocument = `{"accountId":"111122223333","architecture":"x86_64","availabilityZone":"us-east-1a","imageId":"ami-1",
 "instanceId":"i-0123456789abcdef0","instanceType":"g4dn.xlarge","privateIp":"10.0.0.2","region":"us-east-1","version":"2017-09-30"}`

func awsService() *service {
	return &service{header: "X-aws-ec2-metadata-token", value: "a-token==", answers: map[string]string{
		"/latest/api/token":                                 "a-token==",
		"/latest/dynamic/instance-identity/document":        awsDocument,
		"/latest/meta-data/instance-life-cycle":             "on-demand",
		awsMapping:                                          "ami\nephemeral0\nroot",
		"/latest/user-data":                                 secret,
		"/latest/meta-data/iam/security-credentials/a-role": secret,
	}}
}

func gcpService() *service {
	return &service{header: "Metadata-Flavor", value: "Google", answers: map[string]string{
		"/computeMetadata/v1/instance/name":                           "build-box",
		"/computeMetadata/v1/instance/zone":                           "projects/123456789012/zones/us-central1-a",
		"/computeMetadata/v1/instance/machine-type":                   "projects/123456789012/machineTypes/n1-standard-8",
		"/computeMetadata/v1/project/project-id":                      "example.com:build-farm",
		"/computeMetadata/v1/instance/scheduling/preemptible":         "FALSE",
		"/computeMetadata/v1/instance/disks/?recursive=true":          `[{"deviceName":"boot","index":0,"mode":"READ_WRITE","type":"PERSISTENT"},{"deviceName":"data","index":1,"mode":"READ_WRITE","type":"HYPERDISK-BALANCED"}]`,
		"/computeMetadata/v1/instance/attributes/startup-script":      secret,
		"/computeMetadata/v1/instance/service-accounts/default/token": secret,
		"/computeMetadata/v1/instance/?recursive=true":                secret,
	}}
}

const azureCompute, azureQuery = "/metadata/instance/compute/", "?api-version=2021-12-13&format=text"

func azureService() *service {
	return &service{header: "Metadata", value: "true", answers: map[string]string{
		azureCompute + "resourceId" + azureQuery:                       "/subscriptions/11111111-2222-4333-8444-555555555555/resourcegroups/Build_Farm(eu)/providers/microsoft.compute/virtualMachines/build-box",
		azureCompute + "vmSize" + azureQuery:                           "Standard_NC4as_T4_v3",
		azureCompute + "vmScaleSetName" + azureQuery:                   "",
		azureCompute + "priority" + azureQuery:                         "Regular",
		azureCompute + "storageProfile/resourceDisk/size" + azureQuery: "76800000",
		azureCompute + "userData" + azureQuery:                         secret,
		azureCompute + "customData" + azureQuery:                       secret,
	}}
}

func hetznerService() *service {
	return &service{answers: map[string]string{
		"/hetzner/v1/metadata/instance-id": "42000001\n", "/hetzner/v1/metadata": secret, "/hetzner/v1/userdata": secret,
		"/elsewhere": "666",
	}}
}

func digitalOceanService() *service {
	return &service{answers: map[string]string{
		"/metadata/v1/id": "386734086", "/metadata/v1.json": secret, "/metadata/v1/user-data": secret,
	}}
}

const dmi = "class/dmi/id/"

const ebs, instanceStore = "Amazon Elastic Block Store", "Amazon EC2 NVMe Instance Storage        "

var (
	awsHost = map[string]string{
		dmi + "sys_vendor": "Amazon EC2", dmi + "product_name": "g4dn.xlarge", dmi + "board_asset_tag": "i-0123456789abcdef0",
		"class/nvme/nvme0/model": ebs, "class/nvme/nvme1/model": instanceStore,
	}
	gcpHost   = map[string]string{dmi + "sys_vendor": "Google", dmi + "product_name": "Google Compute Engine"}
	azureHost = map[string]string{dmi + "sys_vendor": "Microsoft Corporation", dmi + "chassis_asset_tag": "7783-7084-3265-9085-8269-3286-77"}
	// homeHost is a desktop PC on a cable.
	homeHost = map[string]string{
		dmi + "sys_vendor": "ASUS", dmi + "product_name": "System Product Name",
		"class/net/enp5s0/address": "a8:a1:59:12:34:56", "class/net/enp5s0/device/driver": "-> ../../../bus/pci/drivers/r8169",
		"class/net/docker0/address": "02:42:ac:11:00:02",
	}
	homeProc = map[string]string{
		"cpuinfo": "processor\t: 0\nmodel name\t: AMD Ryzen 9\nflags\t\t: fpu vme sse2 svm",
		"net/route": "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
			"wlan0\t00000000\t0101A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0\n" +
			"enp5s0\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n" +
			"enp5s0\t0001A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0",
		"net/arp": "IP address       HW type     Flags       HW address            Mask     Device\n" +
			"192.168.1.1      0x1         0x2         11:11:11:11:11:11     *        wlan0\n" +
			"192.168.1.1      0x1         0x2         3c:84:6a:65:43:21     *        enp5s0",
	}
	homeAddrs = map[string]string{"enp5s0": "192.168.1.20/24"}
)

// with is a copy of m with changes; an empty value takes a file away.
func with(m map[string]string, changes ...string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	for i := 0; i < len(changes); i += 2 {
		if out[changes[i]] = changes[i+1]; changes[i+1] == "" {
			delete(out, changes[i])
		}
	}
	return out
}

// options are those of a fake host on which Docker starts at boot; url is the metadata service.
func options(t *testing.T, sys, proc map[string]string, addrs map[string]string, url string) Options {
	t.Helper()
	return Options{
		SysRoot: root(t, sys), ProcRoot: root(t, proc), MetadataURL: url, Now: func() time.Time { return time.UnixMilli(at) },
		Addrs: func(ifname string) ([]netip.Prefix, error) {
			if addrs[ifname] == "" {
				return nil, errors.New("no such interface")
			}
			return []netip.Prefix{netip.MustParsePrefix("fe80::1/64"), netip.MustParsePrefix(addrs[ifname])}, nil
		},
		Wake:         func(string) contract.WakeSetting { return contract.WakeOn },
		DockerAtBoot: true,
		limit:        time.Second, // long enough for a busy computer; the tests that wait for it run side by side
	}
}

func detect(t *testing.T, sys, proc map[string]string, addrs map[string]string, url string) contract.HostFacts {
	t.Helper()
	return Detect(context.Background(), options(t, sys, proc, addrs, url))
}

func example(t *testing.T, name string) contract.HostFacts {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", "power", "HostFacts."+name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var f contract.HostFacts
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// Each provider's host gives the contract's example, and its service is asked for the paths of power.md §1.1 and no
// other.
func TestDetectAsksOnlyTheHostsProvider(t *testing.T) {
	aws := []string{
		"PUT /latest/api/token", "GET /latest/dynamic/instance-identity/document", "GET /latest/meta-data/instance-life-cycle",
		"GET /latest/meta-data/autoscaling/target-lifecycle-state",
	}
	azure := []string{
		"GET " + azureCompute + "resourceId" + azureQuery, "GET " + azureCompute + "vmSize" + azureQuery,
		"GET " + azureCompute + "priority" + azureQuery, "GET " + azureCompute + "vmScaleSetName" + azureQuery,
		"GET " + azureCompute + "storageProfile/osDisk/diffDiskSettings/option" + azureQuery,
		"GET " + azureCompute + "storageProfile/resourceDisk/size" + azureQuery,
	}
	group := awsService()
	group.answers["/latest/dynamic/instance-identity/document"] = `{"instanceId":"i-0fedcba9876543210","region":"eu-central-1","accountId":"111122223333"}`
	group.answers["/latest/meta-data/instance-life-cycle"] = "spot"
	group.answers["/latest/meta-data/autoscaling/target-lifecycle-state"] = "InService"
	ephemeral := azureService()
	ephemeral.answers[azureCompute+"vmSize"+azureQuery] = "Standard_D4s_v5"
	ephemeral.answers[azureCompute+"resourceId"+azureQuery] = "/subscriptions/11111111-2222-4333-8444-555555555555/resourceGroups/build/providers/Microsoft.Compute/virtualMachines/build-box"
	ephemeral.answers[azureCompute+"storageProfile/osDisk/diffDiskSettings/option"+azureQuery] = "Local"
	ephemeral.answers[azureCompute+"storageProfile/resourceDisk/size"+azureQuery] = "0"
	for _, c := range []struct {
		name    string
		sys     map[string]string
		service *service
		asked   []string
	}{
		{"aws", awsHost, awsService(), aws},
		{"aws-group", with(awsHost, dmi+"product_name", "c7i.large", "class/nvme/nvme1/model", ""), group, aws},
		{"gcp", gcpHost, gcpService(), []string{
			"GET /computeMetadata/v1/instance/name", "GET /computeMetadata/v1/instance/zone", "GET /computeMetadata/v1/instance/machine-type",
			"GET /computeMetadata/v1/project/project-id",
			"GET /computeMetadata/v1/instance/scheduling/preemptible", "GET /computeMetadata/v1/instance/attributes/created-by",
			"GET /computeMetadata/v1/instance/disks/?recursive=true",
		}},
		{"azure", azureHost, azureService(), azure},
		{"azure-local-system-disk", azureHost, ephemeral, azure},
		{"hetzner", map[string]string{dmi + "sys_vendor": "Hetzner"}, hetznerService(), []string{"GET /hetzner/v1/metadata/instance-id"}},
		{"digitalocean-gpu", map[string]string{dmi + "sys_vendor": "DigitalOcean",
			"bus/pci/devices/0000:00:05.0/class": "0x030200", "bus/pci/devices/0000:00:05.0/vendor": "0x10de"},
			digitalOceanService(), []string{"GET /metadata/v1/id"}},
		{"home", homeHost, awsService(), nil},
		{"other", map[string]string{dmi + "sys_vendor": "QEMU", dmi + "product_name": "Standard PC (Q35 + ICH9, 2009)"}, awsService(), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := detect(t, c.sys, homeProc, homeAddrs, c.service.start(t))
			if want := example(t, c.name); !reflect.DeepEqual(got, want) {
				t.Errorf("facts %+v\nwant  %+v", got, want)
			}
			if asked := c.service.calls(); !slices.Equal(asked, c.asked) {
				t.Errorf("asked %q\nwant  %q", asked, c.asked)
			}
		})
	}
}

// The signs of a provider that the examples do not show, and the disks that a stop erases (power.md §1.1, §1.2).
func TestDetectSigns(t *testing.T) {
	disks := func(types ...string) *service {
		s := gcpService()
		s.answers["/computeMetadata/v1/instance/disks/?recursive=true"] = `[{"type":"` + strings.Join(types, `"},{"type":"`) + `"}]`
		return s
	}
	answer := func(s *service, path, value string) *service {
		s.answers[path] = value
		return s
	}
	const azureSize = azureCompute + "storageProfile/resourceDisk/size" + azureQuery
	nvme := func(model string) []string {
		return []string{"class/nvme/nvme0/model", "something else", "class/nvme/nvme1/model", model}
	}
	xen := map[string]string{dmi + "sys_vendor": "Xen", dmi + "product_name": "HVM domU", "hypervisor/uuid": "ec2e1916-9099-7caf-fd21-012345abcdef"}
	for name, c := range map[string]struct {
		sys      map[string]string
		service  *service
		provider contract.HostProvider
		disks    contract.LocalDisks
	}{
		"xen, uuid of the hypervisor":  {xen, awsService(), contract.HostAWS, "yes"},
		"xen, uuid of the board":       {with(xen, "hypervisor/uuid", "", dmi+"product_uuid", "EC2E1916-9099-7CAF-FD21-012345ABCDEF"), awsService(), contract.HostAWS, "yes"},
		"xen, no instance store":       {xen, answer(awsService(), awsMapping, "ami\nroot"), contract.HostAWS, "no"},
		"xen, no list of its disks":    {xen, answer(awsService(), awsMapping, ""), contract.HostAWS, "unknown"},
		"xen, NVMe instance store":     {with(xen, nvme(instanceStore)...), answer(awsService(), awsMapping, "ami\nroot"), contract.HostAWS, "yes"},
		"a PC with such a uuid":        {with(homeHost, dmi+"product_uuid", "ec2e1916-9099-7caf-fd21-012345abcdef"), awsService(), contract.HostHome, "no"},
		"aws, NVMe instance store":     {awsHost, answer(awsService(), awsMapping, "ami\nroot"), contract.HostAWS, "yes"},
		"aws, a disk only in the list": {with(awsHost, "class/nvme/nvme1/model", ebs), awsService(), contract.HostAWS, "no"},
		"aws, no disk to read":         {with(awsHost, "class/nvme/nvme0/model", "", "class/nvme/nvme1/model", ""), awsService(), contract.HostAWS, "unknown"},
		"google by its serial":         {map[string]string{dmi + "product_serial": "GoogleCloud-1234"}, gcpService(), contract.HostGCP, "no"},
		"google, local SSD":            {gcpHost, disks("PERSISTENT", "LOCAL-SSD"), contract.HostGCP, "yes"},
		"google, a new kind of disk":   {gcpHost, disks("SOMETHING", "PERSISTENT"), contract.HostGCP, "unknown"},
		"azure, no temporary disk":     {azureHost, answer(azureService(), azureSize, "0"), contract.HostAzure, "no"},
		"azure, NVMe temporary disk":   {with(azureHost, nvme("Microsoft NVMe Direct Disk v2")...), answer(azureService(), azureSize, "0"), contract.HostAzure, "yes"},
		"azure, size without number":   {azureHost, answer(azureService(), azureSize, ""), contract.HostAzure, "unknown"},
		"digitalocean without a GPU":   {map[string]string{dmi + "sys_vendor": "DigitalOcean", "bus/pci/devices/1/class": "0x030000", "bus/pci/devices/1/vendor": "0x1af4"}, digitalOceanService(), contract.HostDigitalOcean, "no"},
		"digitalocean, an MI300X":      {map[string]string{dmi + "sys_vendor": "DigitalOcean", "bus/pci/devices/1/class": "0x120000", "bus/pci/devices/1/vendor": "0x1002"}, digitalOceanService(), contract.HostDigitalOcean, "unknown"},
		"digitalocean, not of AMD":     {map[string]string{dmi + "sys_vendor": "DigitalOcean", "bus/pci/devices/1/class": "0x120000", "bus/pci/devices/1/vendor": "0x1af4"}, digitalOceanService(), contract.HostDigitalOcean, "no"},
	} {
		t.Run(name, func(t *testing.T) {
			f := detect(t, c.sys, homeProc, homeAddrs, c.service.start(t))
			if f.Provider != c.provider || f.LocalDisks != c.disks {
				t.Errorf("%s, local disks %s; want %s, %s", f.Provider, f.LocalDisks, c.provider, c.disks)
			}
			if _, no := contract.PowerPlanOf("dev_01m3f0e8y8fyaaajtar921sh8d", f); no != "" {
				t.Errorf("no plan: %s, %+v", no, f)
			}
		})
	}
}

// A question that forbids a stop and gets no answer leaves the machine without an id, and so without a plan; at Google
// nothing powers it off from inside either.
func TestDetectNeverGuessesAGroupOrASystemDisk(t *testing.T) {
	for name, c := range map[string]struct {
		sys     map[string]string
		service *service
		path    string
	}{
		"aws group":         {awsHost, awsService(), "/latest/meta-data/autoscaling/target-lifecycle-state"},
		"google group":      {gcpHost, gcpService(), "/computeMetadata/v1/instance/attributes/created-by"},
		"google spot":       {gcpHost, gcpService(), "/computeMetadata/v1/instance/scheduling/preemptible"},
		"azure scale set":   {azureHost, azureService(), azureCompute + "vmScaleSetName" + azureQuery},
		"azure system disk": {azureHost, azureService(), azureCompute + "storageProfile/osDisk/diffDiskSettings/option" + azureQuery},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c.service.status = map[string]int{c.path: http.StatusInternalServerError}
			f := detect(t, c.sys, homeProc, homeAddrs, c.service.start(t))
			if _, no := contract.PowerPlanOf("dev_01m3f0e8y8fyaaajtar921sh8d", f); no != contract.NoPlanIDs || f.PowerOffInside(true) != "no" {
				t.Errorf("no plan %q, from inside %v: %+v", no, f.PowerOffInside(true), f)
			}
		})
	}
	group := gcpService()
	group.answers["/computeMetadata/v1/instance/attributes/created-by"] = "projects/1/zones/us-central1-a/instanceGroupManagers/farm"
	if f := detect(t, gcpHost, homeProc, homeAddrs, group.start(t)); !f.Grouped {
		t.Errorf("a managed instance group: %+v", f)
	}
	set := azureService()
	set.answers[azureCompute+"vmScaleSetName"+azureQuery] = "farm"
	if f := detect(t, azureHost, homeProc, homeAddrs, set.start(t)); !f.Grouped {
		t.Errorf("a scale set: %+v", f)
	}
	detached := awsService()
	detached.answers["/latest/meta-data/autoscaling/target-lifecycle-state"] = "Detached"
	if f := detect(t, awsHost, homeProc, homeAddrs, detached.start(t)); f.Grouped || f.ID == "" {
		t.Errorf("a server that left its group: %+v", f)
	}
}

// Whatever the service does, the run ends, and a value that is not one is left out.
func TestDetectWithABrokenService(t *testing.T) {
	const id = "/hetzner/v1/metadata/instance-id"
	want := contract.HostFacts{Provider: contract.HostHetzner, ComesBack: true, LocalDisks: contract.LocalDisksNo, At: at}
	hetzner := map[string]string{dmi + "sys_vendor": "Hetzner"}
	for name, c := range map[string]struct {
		status int
		answer string
		id     string
		asked  int
	}{
		"a redirect":            {http.StatusFound, "", "", 2},
		"no such path":          {http.StatusNotFound, "", "", 1},
		"its own trouble":       {http.StatusServiceUnavailable, "", "", 2},
		"no answer":             {-1, "", "", 2},
		"too much":              {0, strings.Repeat("1", 2*contract.PowerOutputMaxBytes), "", 1},
		"an option":             {0, "--config=/tmp/x", "", 1},
		"too many requests now": {http.StatusTooManyRequests, "42", "42", 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := hetznerService()
			s.status, s.answers[id] = map[string]int{id: c.status}, c.answer
			got := detect(t, hetzner, nil, nil, s.start(t))
			want := want
			want.ID = c.id
			if asked := s.calls(); !reflect.DeepEqual(got, want) || len(asked) != c.asked {
				t.Errorf("%+v after %q", got, asked)
			}
		})
	}
	if got := detect(t, hetzner, nil, nil, "http://127.0.0.1:1"); !reflect.DeepEqual(got, want) {
		t.Errorf("without a service: %+v", got)
	}
}

// What makes a host a computer at home (power.md §1.3), and the card that a magic packet has to reach.
func TestHome(t *testing.T) {
	const driver = "class/net/enp5s0/device/driver"
	route := func(to string) map[string]string {
		return with(homeProc, "net/route", strings.ReplaceAll(homeProc["net/route"], "enp5s0", to), "net/arp", strings.ReplaceAll(homeProc["net/arp"], "enp5s0", to))
	}
	below := func(ifname, card string) string { return "class/net/" + ifname + "/lower_" + card }
	arm := with(homeProc, "cpuinfo", "Features\t: fp asimd")
	wired := example(t, "home").Card
	card := func(change func(*contract.HostCard)) *contract.HostCard {
		c := *wired
		change(&c)
		return &c
	}
	for name, c := range map[string]struct {
		sys, proc, addrs map[string]string
		want             *contract.HostCard
	}{
		"a cable":  {homeHost, homeProc, homeAddrs, wired},
		"Wi-Fi":    {with(homeHost, "class/net/enp5s0/phy80211/name", "phy0"), homeProc, homeAddrs, card(func(c *contract.HostCard) { c.Wired = false })},
		"a bridge": {with(homeHost, below("br0", "vnet0"), "-> ../vnet0", "class/net/vnet0/address", "fe:54:00:00:00:01", below("br0", "enp5s0"), "-> ../enp5s0"), route("br0"), map[string]string{"br0": "192.168.1.20/24"}, wired},
		"a VLAN on a bond": {with(homeHost, below("bond0.7", "bond0"), "-> ../bond0", below("bond0", "enp5s0"), "-> ../enp5s0"), route("bond0.7"),
			map[string]string{"bond0.7": "192.168.1.20/24"}, wired},
		"an unknown gateway": {homeHost, with(homeProc, "net/arp", ""), homeAddrs, card(func(c *contract.HostCard) { c.GatewayMac = "" })},
		"a neighbour that does not answer": {homeHost, with(homeProc, "net/arp", "192.168.1.1 0x1 0x0 00:00:00:00:00:00 * enp5s0"), homeAddrs,
			card(func(c *contract.HostCard) { c.GatewayMac = "" })},
		"a virtual machine":            {homeHost, with(homeProc, "cpuinfo", "flags\t: fpu hypervisor sse2"), homeAddrs, nil},
		"QEMU on ARM":                  {with(homeHost, dmi+"sys_vendor", "QEMU"), arm, homeAddrs, nil},
		"VMware on ARM":                {with(homeHost, dmi+"sys_vendor", "VMware, Inc.", dmi+"product_name", "VMware20,1"), arm, homeAddrs, nil},
		"Hyper-V on ARM":               {with(homeHost, dmi+"sys_vendor", "Microsoft Corporation", dmi+"product_version", "Hyper-V UEFI Release v4.1"), arm, homeAddrs, nil},
		"a virtual machine of macOS":   {with(homeHost, dmi+"sys_vendor", "Apple Inc.", dmi+"product_name", "Apple Virtualization Generic Platform"), arm, homeAddrs, nil},
		"an ARM computer":              {homeHost, arm, homeAddrs, wired},
		"a real computer of a cloud":   {with(homeHost, dmi+"sys_vendor", "Oracle Corporation", dmi+"chassis_asset_tag", "OracleCloud.com"), homeProc, homeAddrs, nil},
		"a virtual network card":       {with(homeHost, driver, "-> ../../../../bus/virtio/drivers/virtio_net"), homeProc, homeAddrs, nil},
		"Xen":                          {with(homeHost, "hypervisor/type", "xen"), homeProc, homeAddrs, nil},
		"a public address":             {homeHost, with(homeProc, "net/route", strings.ReplaceAll(homeProc["net/route"], "0101A8C0", "017100CB")), map[string]string{"enp5s0": "203.0.113.20/24"}, nil},
		"a provider's private network": {homeHost, homeProc, map[string]string{"enp5s0": "10.0.0.2/32"}, nil},
		"no default route":             {homeHost, with(homeProc, "net/route", "Iface\tDestination\tGateway"), homeAddrs, nil},
		"no card below the route":      {homeHost, route("docker0"), map[string]string{"docker0": "192.168.1.20/24"}, nil},
		"a card's name with a command": {map[string]string{"class/net/e$(id)/address": wired.Mac, "class/net/e$(id)/device/driver": "-> r8169"},
			route("e$(id)"), map[string]string{"e$(id)": "192.168.1.20/24"}, nil},
		"a card without a MAC address":   {with(homeHost, "class/net/enp5s0/address", ""), homeProc, homeAddrs, nil},
		"an address that cannot be read": {homeHost, homeProc, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := detect(t, c.sys, c.proc, c.addrs, "http://127.0.0.1:1")
			if !reflect.DeepEqual(f.Card, c.want) || (f.Provider == contract.HostHome) != (c.want != nil) {
				t.Errorf("%+v, card %+v, want card %+v", f, f.Card, c.want)
			}
		})
	}
}

// A maker's text is one line of valid text, at most as long as the schema has it.
func TestModel(t *testing.T) {
	for text, want := range map[string]string{
		"  ASUS\t \nBoard ": "ASUS Board", "\xffDell": "Dell", " ": "", strings.Repeat("ä", 200): strings.Repeat("ä", modelMaxChars),
	} {
		if got := model(text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

// The two lines hold only characters that the installer takes (lf_safe in deploy/install.sh), and give the same facts
// back. A server at home may go down from inside only once a laptop has seen it there.
func TestEnvLines(t *testing.T) {
	safe := regexp.MustCompile(`^LUNAFOLD_HOST_FACTS=([A-Za-z0-9._~:/@+=,%-]+)\nLUNAFOLD_HOST_POWEROFF=([A-Za-z0-9._~:/@+=,%-]+)\n$`)
	for name, inside := range map[string][2]string{ // seen by no laptop, seen at home
		"aws": {"no", "no"}, "aws-group": {"no", "no"}, "azure": {"no", "no"}, "azure-local-system-disk": {"no", "no"},
		"digitalocean-gpu": {"no", "no"}, "gcp": {"yes", "yes"}, "hetzner": {"yes", "yes"}, "home": {"no", "wakes:enp5s0"}, "other": {"no", "no"},
	} {
		for i, atHome := range []bool{false, true} {
			want := example(t, name)
			m := safe.FindStringSubmatch(EnvLines(want, atHome))
			if m == nil {
				t.Fatalf("%s: %q", name, EnvLines(want, atHome))
			}
			raw, err := base64.RawURLEncoding.DecodeString(m[1])
			var got contract.HostFacts
			if err == nil {
				err = json.Unmarshal(raw, &got)
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %+v (%v)", name, got, err)
			}
			if m[2] != inside[i] {
				t.Errorf("%s, at home %v: from inside %s, want %s", name, atHome, m[2], inside[i])
			}
		}
	}
}

// Lunafold comes back after a start only where Docker starts with the server, as the installer says, and where a stop
// leaves the disk with Docker's folder alone. The mounts and the disks are those of containers at the providers.
func TestComesBack(t *testing.T) {
	mount := func(device string) map[string]string {
		return with(homeProc, "self/mountinfo", "512 498 0:62 / / rw,relatime - overlay overlay rw\n"+
			"521 512 "+device+" /var/lib/docker/containers/4f1c/hosts /etc/hosts rw,relatime - ext4 /dev/x rw")
	}
	// disk is one block device with its place on the bus and its model; more are changes.
	disk := func(place, model string, more ...string) map[string]string {
		return with(map[string]string{"dev/block/8:16": "-> ../../" + place + "/block/sdb", place + "/block/sdb/size": "1", place + "/block/sdb/device": "-> ../../../" + filepath.Base(place), place + "/model": model}, more...)
	}
	const pci, bus = "devices/pci0000:00/", "devices/LNXSYSTM:00/LNXSYBUS:00/ACPI0004:00/VMBUS:00/"
	const store = pci + "0000:00:1f.0/nvme/nvme1"
	raid := func(model string) map[string]string {
		return with(disk(store, model), "dev/block/9:127", "-> ../../devices/virtual/block/md127",
			"devices/virtual/block/md127/size", "2", "devices/virtual/block/md127/slaves/sdb", "-> ../../../../../"+store+"/block/sdb")
	}
	for name, c := range map[string]struct {
		sys    map[string]string
		device string
		want   bool
	}{
		"AWS's own disk":              {disk(store, ebs), "8:16", true},
		"an instance store":           {disk(store, instanceStore), "8:16", false},
		"a partition of one":          {with(disk(store, instanceStore), store+"/block/sdb/sdb1/partition", "1", "dev/block/8:17", "-> ../../"+store+"/block/sdb/sdb1"), "8:17", false},
		"a RAID of instance stores":   {raid(instanceStore), "9:127", false},
		"a RAID of AWS's own disks":   {raid(ebs), "9:127", true},
		"Google's own disk":           {disk(store, "nvme_card-pd"), "8:16", true},
		"a Local SSD":                 {disk(store, "nvme_card"), "8:16", false},
		"the second of Local SSDs":    {disk(store, "nvme_card1"), "8:16", false},
		"a Local SSD on SCSI":         {disk(pci+"0000:00:04.0/virtio1/host0/target0:0:2/0:0:2:0", "EphemeralDisk"), "8:16", false},
		"Google's own disk on SCSI":   {disk(pci+"0000:00:03.0/virtio0/host0/target0:0:1/0:0:1:0", "PersistentDisk"), "8:16", true},
		"Azure's local NVMe disk":     {disk(store, "Microsoft NVMe Direct Disk v2"), "8:16", false},
		"Azure's NVMe disk":           {disk(store, "MSFT NVMe Accelerator v1.0"), "8:16", true},
		"Azure's temporary disk":      {disk(bus+"00000000-0001-8899-0000-000000000000/host1/target1:0:1/1:0:1:0", "Virtual Disk"), "8:16", false},
		"its system disk":             {disk(bus+"00000000-0000-8899-0000-000000000000/host0/target0:0:0/0:0:0:0", "Virtual Disk"), "8:16", true},
		"a newer temporary disk":      {disk(bus+"f8b3781a-1e82-4818-a1c3-63d806ec15bb/host0/target0:0:0/0:0:0:1", "Virtual Disk"), "8:16", false},
		"a newer system disk":         {disk(bus+"f8b3781a-1e82-4818-a1c3-63d806ec15bb/host0/target0:0:0/0:0:0:0", "Virtual Disk"), "8:16", true},
		"a data disk with its number": {disk(bus+"f8b3781b-1e82-4818-a1c3-63d806ec15bb/host1/target1:0:0/1:0:0:1", "Virtual Disk"), "8:16", true},
		"no device of that number":    {disk(store, instanceStore), "0:45", true},
	} {
		t.Run(name, func(t *testing.T) {
			o := options(t, with(c.sys, dmi+"sys_vendor", "Hetzner"), mount(c.device), nil, "http://127.0.0.1:1")
			o.limit = time.Millisecond
			if got := Detect(context.Background(), o).ComesBack; got != c.want {
				t.Errorf("comes back: %v", got)
			}
			if o.DockerAtBoot = false; Detect(context.Background(), o).ComesBack {
				t.Error("nobody said that Docker starts with the server")
			}
		})
	}
}

// At each start the runner finds what changed about its server, and sees when it woke up on another one.
func TestRefresh(t *testing.T) {
	refresh := func(old contract.HostFacts, sys map[string]string, url string) (contract.HostFacts, bool) {
		// A container has a network of its own: no card, no route of the host's.
		o := options(t, sys, map[string]string{"cpuinfo": homeProc["cpuinfo"]}, nil, url)
		o.limit, o.Now = 100*time.Millisecond, func() time.Time { return time.UnixMilli(at + 1) }
		return Refresh(context.Background(), old, o)
	}
	noToken := awsService() // AWS's token does not reach a container
	noToken.status = map[string]int{"/latest/api/token": -1}
	silent := noToken.start(t)
	resized := azureService()
	resized.answers[azureCompute+"vmSize"+azureQuery] = "Standard_D4s_v5"
	resized.answers[azureCompute+"storageProfile/resourceDisk/size"+azureQuery] = "0"
	joined := azureService()
	joined.answers[azureCompute+"vmScaleSetName"+azureQuery] = "farm"
	moved := gcpService()
	moved.answers["/computeMetadata/v1/instance/zone"] = "projects/123456789012/zones/europe-west4-a"
	hetzner := map[string]string{dmi + "sys_vendor": "Hetzner"}
	copied := hetznerService()
	copied.answers["/hetzner/v1/metadata/instance-id"] = "42000002"
	for name, c := range map[string]struct {
		old    string
		sys    map[string]string
		url    string
		change func(*contract.HostFacts) // nil: another host
	}{
		"aws": {"aws", awsHost, silent, func(*contract.HostFacts) {}},
		"aws, resized": {"aws", with(awsHost, dmi+"product_name", "c7i.large", "class/nvme/nvme1/model", ""), silent,
			func(f *contract.HostFacts) { f.Size, f.LocalDisks = "c7i.large", "no" }},
		"aws, made from an image": {"aws", with(awsHost, dmi+"board_asset_tag", "i-0fedcba9876543210"), silent, nil},
		"azure, resized": {"azure", azureHost, resized.start(t),
			func(f *contract.HostFacts) { f.Size, f.LocalDisks = "Standard_D4s_v5", "no" }},
		"azure, joined a scale set":    {"azure", azureHost, joined.start(t), func(f *contract.HostFacts) { f.Grouped = true }},
		"google, made in another zone": {"gcp", gcpHost, moved.start(t), nil},
		"hetzner":                      {"hetzner", hetzner, hetznerService().start(t), func(*contract.HostFacts) {}},
		"hetzner, no answer":           {"hetzner", hetzner, "http://127.0.0.1:1", func(*contract.HostFacts) {}},
		"hetzner, from a snapshot":     {"hetzner", hetzner, copied.start(t), nil},
		"another provider":             {"hetzner", awsHost, silent, nil},
		"home":                         {"home", homeHost, "http://127.0.0.1:1", func(*contract.HostFacts) {}},
		"another computer at home":     {"home", with(homeHost, dmi+"sys_vendor", "Dell Inc."), "http://127.0.0.1:1", nil},
	} {
		t.Run(name, func(t *testing.T) {
			want := example(t, c.old)
			got, ok := refresh(want, c.sys, c.url)
			if ok != (c.change != nil) {
				t.Fatalf("the same host: %v, %+v", ok, got)
			}
			if !ok {
				return
			}
			want.At++
			if c.change(&want); !reflect.DeepEqual(got, want) {
				t.Errorf("%+v\nwant %+v", got, want)
			}
		})
	}
	// Without the installer's word that Docker starts with the server, no later start says so either.
	old := example(t, "hetzner")
	old.ComesBack = false
	if got, ok := refresh(old, hetzner, hetznerService().start(t)); !ok || got.ComesBack {
		t.Errorf("%+v", got)
	}
}
