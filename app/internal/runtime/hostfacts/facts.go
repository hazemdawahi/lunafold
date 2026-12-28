// Package hostfacts finds out where an own machine's host runs (power.md §1): from the host's own files, and only when
// they name a provider also from that provider's metadata service. It asks for named paths only, never for the user
// data, the startup scripts and the tokens beside them, and it logs nothing.
package hostfacts

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Options says where Detect reads; a zero value is the real place.
type Options struct {
	SysRoot, ProcRoot string                                      // /sys and /proc
	MetadataURL       string                                      // http://169.254.169.254
	Addrs             func(ifname string) ([]netip.Prefix, error) // the addresses of a network interface
	Wake              func(ifname string) contract.WakeSetting    // a card's setting for the magic packet
	Now               func() time.Time

	// DockerAtBoot is the installer's word that Docker starts with this server. A container cannot see it.
	DockerAtBoot bool

	limit time.Duration // hostFactsTimeoutMs; tests shorten it
}

// Detect never fails: what it cannot read it leaves out. Where the service does not say whether the server is in a
// group or has a local system disk, the id is left out too, and with it the plan: a stop never rests on a guess.
func Detect(ctx context.Context, o Options) contract.HostFacts {
	o.SysRoot, o.ProcRoot = cmp.Or(o.SysRoot, "/sys"), cmp.Or(o.ProcRoot, "/proc")
	o.MetadataURL = cmp.Or(o.MetadataURL, "http://169.254.169.254")
	o.limit = cmp.Or(o.limit, contract.HostFactsTimeoutMs*time.Millisecond)
	if o.Addrs == nil {
		o.Addrs = addrs
	}
	if o.Wake == nil {
		o.Wake = wake
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	h := host{Options: o, client: &http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true}, // and no proxy, whatever the environment says
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       o.limit,
	}}
	f := contract.HostFacts{
		Provider: h.provider(), ComesBack: o.DockerAtBoot && !h.erasesDocker(), LocalDisks: contract.LocalDisksUnknown,
		At: o.Now().UnixMilli(),
	}
	switch f.Provider {
	case contract.HostAWS:
		h.aws(ctx, &f)
	case contract.HostGCP:
		h.gcp(ctx, &f)
	case contract.HostAzure:
		h.azure(ctx, &f)
	case contract.HostHetzner:
		id, _ := h.get(ctx, "/hetzner/v1/metadata/instance-id", "", "")
		f.ID, f.LocalDisks = valid(contract.FieldServerNumber, id), contract.LocalDisksNo
	case contract.HostDigitalOcean:
		id, _ := h.get(ctx, "/metadata/v1/id", "", "")
		f.ID = valid(contract.FieldServerNumber, id)
		if !h.gpu() {
			f.LocalDisks = contract.LocalDisksNo
		}
	default:
		h.home(&f)
	}
	return f
}

// Refresh is for the runner, which looks at its host again at each start, from a container with a network of its own
// (power.md §1.6). It gives the facts of the installation with what changed since: the server's size, its disks, its
// group. ok is false on another host: a server made from an image or a snapshot has the facts of the one that it was made
// from, and a stop or a start would go there.
func Refresh(ctx context.Context, old contract.HostFacts, o Options) (f contract.HostFacts, ok bool) {
	o.DockerAtBoot = old.ComesBack
	now := Detect(ctx, o)
	f = old
	f.At, f.ComesBack = now.At, now.ComesBack
	if old.Provider == contract.HostHome || old.Provider == contract.HostOther {
		return f, now.Model == old.Model // the network card cannot be seen from a container
	}
	other := func(was, is string) bool { return is != "" && is != was }
	if now.Provider != old.Provider || other(old.ID, now.ID) || other(old.Region, now.Region) || other(old.Zone, now.Zone) ||
		other(old.Project, now.Project) || other(old.Account, now.Account) {
		return contract.HostFacts{}, false
	}
	f.Spot, f.Grouped = old.Spot || now.Spot, old.Grouped || now.Grouped
	f.SystemDiskLocal = old.SystemDiskLocal || now.SystemDiskLocal
	f.Size = cmp.Or(now.Size, old.Size)
	if now.LocalDisks != contract.LocalDisksUnknown {
		f.LocalDisks = now.LocalDisks
	}
	return f, true
}

// EnvLines are the two lines of `lunafold runner facts --env` for machine.env (power.md §1). atHome: a laptop of the
// owner's has seen this server on its own network.
func EnvLines(f contract.HostFacts, atHome bool) string {
	raw, err := contract.Marshal(f)
	if err != nil {
		panic(err) // strings, booleans and one number
	}
	return "LUNAFOLD_HOST_FACTS=" + base64.RawURLEncoding.EncodeToString(raw) + "\nLUNAFOLD_HOST_POWEROFF=" + f.PowerOffInside(atHome) + "\n"
}

type host struct {
	Options
	client *http.Client
}

// provider is what the host's own files say (power.md §1.1). A UUID that starts with "ec2" counts only on Xen, which
// AWS's older servers run on: one of 4096 other computers has such a UUID by chance.
func (h *host) provider() contract.HostProvider {
	vendor := h.dmi("sys_vendor")
	switch {
	case vendor == "Amazon EC2", ec2(h.read(h.SysRoot, "hypervisor/uuid")), vendor == "Xen" && ec2(h.dmi("product_uuid")):
		return contract.HostAWS
	case h.dmi("product_name") == "Google Compute Engine", strings.HasPrefix(h.dmi("product_serial"), "GoogleCloud-"):
		return contract.HostGCP
	case h.dmi("chassis_asset_tag") == "7783-7084-3265-9085-8269-3286-77":
		return contract.HostAzure
	case vendor == "Hetzner":
		return contract.HostHetzner
	case vendor == "DigitalOcean":
		return contract.HostDigitalOcean
	}
	return contract.HostOther
}

func ec2(uuid string) bool { return strings.HasPrefix(strings.ToLower(uuid), "ec2") }

// aws reads a server's id, size and disks from its own files where they have them: its older servers, on Xen, do not. In a
// container with a network of its own the service gives no token, and only the files answer.
func (h *host) aws(ctx context.Context, f *contract.HostFacts) {
	f.ID, f.Size = valid(contract.FieldAWSInstance, h.dmi("board_asset_tag")), valid(contract.FieldServerSize, h.dmi("product_name"))
	xen := h.dmi("sys_vendor") != "Amazon EC2"
	if disks := h.nvme("Amazon EC2 NVMe Instance Storage"); !xen || disks == contract.LocalDisksYes {
		f.LocalDisks = disks
	}
	token, _ := h.ask(ctx, http.MethodPut, "/latest/api/token", "X-aws-ec2-metadata-token-ttl-seconds", "60")
	if token == "" {
		return
	}
	get := func(path string) (string, bool) {
		return h.get(ctx, "/latest/"+path, "X-aws-ec2-metadata-token", token)
	}
	document, _ := get("dynamic/instance-identity/document")
	var ids struct{ InstanceID, InstanceType, Region, AccountID string }
	_ = json.Unmarshal([]byte(document), &ids)
	f.Region, f.Account = valid(contract.FieldAWSRegion, ids.Region), valid(contract.FieldAWSAccount, ids.AccountID)
	f.Size = cmp.Or(valid(contract.FieldServerSize, ids.InstanceType), f.Size)
	life, _ := get("meta-data/instance-life-cycle")
	group, answered := get("meta-data/autoscaling/target-lifecycle-state")
	f.Spot, f.Grouped = life == "spot", group != "" && group != "Detached"
	if f.ID = ""; answered {
		f.ID = valid(contract.FieldAWSInstance, ids.InstanceID)
	}
	if xen && f.LocalDisks == contract.LocalDisksUnknown {
		// An entry can be for a disk that this size does not have; nothing better says so there.
		if disks, _ := get("meta-data/block-device-mapping/"); disks != "" {
			f.LocalDisks = erased(strings.Contains(disks, "ephemeral"))
		}
	}
}

func (h *host) gcp(ctx context.Context, f *contract.HostFacts) {
	get := func(path string) (string, bool) {
		return h.get(ctx, "/computeMetadata/v1/"+path, "Metadata-Flavor", "Google")
	}
	name, _ := get("instance/name")
	if name == "" {
		return
	}
	zone, _ := get("instance/zone")         // projects/<number>/zones/<zone>
	size, _ := get("instance/machine-type") // projects/<number>/machineTypes/<size>
	project, _ := get("project/project-id")
	f.Zone, f.Project = valid(contract.FieldGCPZone, path.Base(zone)), valid(contract.FieldGCPProject, project)
	f.Size = valid(contract.FieldServerSize, path.Base(size))
	spot, answered := get("instance/scheduling/preemptible")
	creator, alsoAnswered := get("instance/attributes/created-by")
	f.Spot, f.Grouped = spot == "TRUE", strings.Contains(creator, "/instanceGroupManagers/")
	if !answered || !alsoAnswered {
		return // and localDisks stays unknown, so that nothing powers it off from inside either
	}
	f.ID = valid(contract.FieldGCPInstance, name)
	list, _ := get("instance/disks/?recursive=true")
	var disks []struct{ Type string }
	if json.Unmarshal([]byte(list), &disks) != nil || len(disks) == 0 {
		return
	}
	f.LocalDisks = contract.LocalDisksNo
	for _, d := range disks {
		switch {
		case strings.HasPrefix(d.Type, "LOCAL"):
			f.LocalDisks = contract.LocalDisksYes
			return
		case !strings.HasPrefix(d.Type, "PERSISTENT") && !strings.HasPrefix(d.Type, "HYPERDISK"):
			f.LocalDisks = contract.LocalDisksUnknown
		}
	}
}

func (h *host) azure(ctx context.Context, f *contract.HostFacts) {
	get := func(path string) (string, bool) {
		return h.get(ctx, "/metadata/instance/compute/"+path+"?api-version=2021-12-13&format=text", "Metadata", "true")
	}
	id, _ := get("resourceId")
	if id == "" {
		return
	}
	size, _ := get("vmSize")
	priority, _ := get("priority")
	set, answered := get("vmScaleSetName")
	disk, alsoAnswered := get("storageProfile/osDisk/diffDiskSettings/option")
	f.Size, f.Spot = valid(contract.FieldServerSize, size), priority == "Spot" || priority == "Low"
	f.Grouped, f.SystemDiskLocal = set != "", disk == "Local"
	if answered && alsoAnswered {
		f.ID = azureID(id)
	}
	temporary, _ := get("storageProfile/resourceDisk/size")
	nvme := h.nvme("Microsoft NVMe Direct Disk") == contract.LocalDisksYes
	if kb, err := strconv.ParseUint(temporary, 10, 64); err == nil || nvme {
		f.LocalDisks = erased(nvme || kb > 0)
	}
}

// azureID writes a VM's resource id as power.md §4.1 has it: Azure gives the fixed words in either case.
func azureID(id string) string {
	p := strings.Split(id, "/")
	if len(p) != 9 {
		return ""
	}
	out := "/subscriptions/" + strings.ToLower(p[2]) + "/resourceGroups/" + p[4] + "/providers/Microsoft.Compute/virtualMachines/" + p[8]
	if !strings.EqualFold(out, id) {
		return ""
	}
	return valid(contract.FieldAzureVM, out)
}

func (h *host) get(ctx context.Context, path, header, value string) (string, bool) {
	return h.ask(ctx, http.MethodGet, path, header, value)
}

// ask reads one path of the metadata service. A path that it does not have (404) is an answer, "". ok is false when it
// gave no answer twice, the time of one request apart.
func (h *host) ask(ctx context.Context, method, path, header, value string) (answer string, ok bool) {
	if answer, ok = h.askOnce(ctx, method, path, header, value); ok {
		return answer, true
	}
	select {
	case <-ctx.Done():
		return "", false
	case <-time.After(h.limit):
		return h.askOnce(ctx, method, path, header, value)
	}
}

func (h *host) askOnce(ctx context.Context, method, path, header, value string) (string, bool) {
	req, err := http.NewRequestWithContext(ctx, method, h.MetadataURL+path, nil)
	if err != nil {
		return "", false
	}
	if header != "" {
		req.Header.Set(header, value)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, contract.PowerOutputMaxBytes))
	if err == nil && resp.StatusCode == http.StatusOK {
		return strings.TrimSpace(string(body)), true
	}
	return "", resp.StatusCode == http.StatusNotFound
}

// valid is v when it has the field's pattern, else "": a value that breaks it is left out (power.md §1).
func valid(f contract.PowerField, v string) string {
	if !f.Valid(v) {
		return ""
	}
	return v
}

func erased(yes bool) contract.LocalDisks {
	if yes {
		return contract.LocalDisksYes
	}
	return contract.LocalDisksNo
}

// nvme says whether one of the NVMe disks is of a model that a stop erases (power.md §1.2); unknown when there is no NVMe
// disk at all.
func (h *host) nvme(model string) contract.LocalDisks {
	models, _ := filepath.Glob(filepath.Join(h.SysRoot, "class/nvme/*/model"))
	found := contract.LocalDisksUnknown
	for _, m := range models {
		if strings.HasPrefix(h.read(m), model) {
			return contract.LocalDisksYes
		}
		found = contract.LocalDisksNo
	}
	return found
}

// erasesDocker reports whether a stop erases the disk that holds Docker's own folder, and with it Lunafold's container
// and its data (power.md §1.5). Docker mounts /etc/hosts into each container from that folder, so this program's own list
// of mounts has the disk's number.
func (h *host) erasesDocker() bool {
	for line := range strings.Lines(h.read(h.ProcRoot, "self/mountinfo")) {
		f := strings.Fields(line) // id, parent, major:minor, root, mount point, ...
		if len(f) > 4 && f[4] == "/etc/hosts" {
			return h.erases(filepath.Join(h.SysRoot, "dev/block", f[2]))
		}
	}
	return false
}

// erasedModel is the model of a disk that a stop erases, of any kind: AWS's instance store, Google's Local SSD (its other
// disks are "nvme_card-pd" and "PersistentDisk"), Azure's local NVMe disk.
var erasedModel = regexp.MustCompile(`^(Amazon EC2 NVMe Instance Storage|Microsoft NVMe Direct Disk|EphemeralDisk$|nvme_card[0-9]*$)`)

// erases reports whether a stop erases a block device: a partition by its disk, a RAID or a volume by the disks below it.
// Azure's temporary disk on SCSI has no model of its own, only its place on the bus (WALinuxAgent, 66-azure-storage.rules).
func (h *host) erases(device string) bool {
	dir, err := filepath.EvalSymlinks(device)
	if err != nil {
		return false // some file systems have a number that no device has
	}
	if exists(dir, "partition") {
		return h.erases(filepath.Dir(dir))
	}
	below, _ := filepath.Glob(filepath.Join(dir, "slaves/*"))
	place, _ := filepath.EvalSymlinks(filepath.Join(dir, "device"))
	return slices.ContainsFunc(below, h.erases) || erasedModel.MatchString(h.read(dir, "device/model")) ||
		strings.Contains(place, "/00000000-0001-") ||
		strings.Contains(place, "/f8b3781a-1e82-4818-a1c3-63d806ec15bb/") && strings.HasSuffix(place, ":1")
}

// gpu reports whether the host has a graphics card of NVIDIA or AMD. AMD's MI300X says that it is a processing
// accelerator (class 1200).
func (h *host) gpu() bool {
	devices, _ := filepath.Glob(filepath.Join(h.SysRoot, "bus/pci/devices/*"))
	for _, d := range devices {
		vendor, class := h.read(d, "vendor"), h.read(d, "class")
		if strings.HasPrefix(class, "0x03") && (vendor == "0x10de" || vendor == "0x1002") || strings.HasPrefix(class, "0x1200") && vendor == "0x1002" {
			return true
		}
	}
	return false
}

func (h *host) dmi(name string) string { return h.read(h.SysRoot, "class/dmi/id", name) }

// read returns a file without the white space around its text, "" when it cannot be read.
func (h *host) read(path ...string) string {
	raw, _ := os.ReadFile(filepath.Join(path...))
	return strings.TrimSpace(string(raw))
}

func addrs(ifname string) ([]netip.Prefix, error) {
	ifc, err := net.InterfaceByName(ifname)
	if err != nil {
		return nil, err
	}
	list, err := ifc.Addrs()
	if err != nil {
		return nil, err
	}
	var out []netip.Prefix
	for _, a := range list {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p)
		}
	}
	return out, nil
}
