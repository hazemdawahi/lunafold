package hostfacts

import (
	"encoding/hex"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// modelMaxChars is the longest HostFacts.model (power.json).
const modelMaxChars = 128

// home fills the facts of a host that no provider's name is on: a computer at home, else a host that Lunafold neither
// stops nor starts (power.md §1.3). A rented real computer behind its provider's address translation can look like one at
// home, so nothing is stopped or started there before a laptop of the owner's has seen it on its own network.
func (h *host) home(f *contract.HostFacts) {
	f.Model = model(h.dmi("sys_vendor") + " " + h.dmi("product_name"))
	if card, ok := h.card(); ok {
		f.Provider, f.LocalDisks, f.Card = contract.HostHome, contract.LocalDisksNo, &card
	}
}

// model is a maker's text in one line.
func model(text string) string {
	chars := []rune(strings.Join(strings.Fields(strings.ToValidUTF8(text, "")), " "))
	return string(chars[:min(len(chars), modelMaxChars)])
}

// card is the network card of the default route, which a magic packet has to reach; false when the host is a virtual
// machine, one of a cloud's computers, or not on a network like one at home.
func (h *host) card() (contract.HostCard, bool) {
	route, gateway := h.defaultRoute()
	name := h.physical(route)
	dir := filepath.Join(h.SysRoot, "class/net", name)
	mac := strings.ToLower(h.read(dir, "address"))
	if !contract.FieldCardName.Valid(name) || !contract.FieldMac.Valid(mac) || h.elsewhere(dir) {
		return contract.HostCard{}, false
	}
	addrs, _ := h.Addrs(route)
	i := slices.IndexFunc(addrs, func(p netip.Prefix) bool {
		return p.Addr().IsPrivate() && gateway.IsPrivate() && p.Contains(gateway)
	})
	if i < 0 {
		return contract.HostCard{}, false
	}
	return contract.HostCard{
		Name: name, Mac: mac, IP: addrs[i].String(), GatewayMac: h.neighbour(route, gateway),
		Wired: !exists(dir, "wireless") && !exists(dir, "phy80211"), Wake: h.Wake(name),
	}, true
}

// makers are the names of virtual machines, as systemd's src/basic/virt.c has them, and of clouds, as cloud-init's
// ds-identify has them: some rent out real computers too.
var makers = []string{
	"KVM", "QEMU", "OpenStack", "KubeVirt", "VMware", "VMW", "VirtualBox", "innotek GmbH", "Xen", "Bochs", "Parallels", "BHYVE",
	"Hyper-V", "Apple Virtualization",
	"OracleCloud.com", "OpenTelekomCloud", "HUAWEICLOUD", "SAP CCloud VM", "Samsung Cloud Platform", "Alibaba Cloud", "Scaleway",
	"Vultr", "Linode", "Akamai", "UpCloud", "Exoscale", "CloudSigma", "CloudStack", "CloudCIX", "SmartDC", "NWCS",
}

// elsewhere reports whether the host is a virtual machine or a cloud's: the processor says so (not on ARM), Xen does, a
// maker's name does, or the network card is one that only a hypervisor has.
func (h *host) elsewhere(card string) bool {
	for line := range strings.Lines(h.read(h.ProcRoot, "cpuinfo")) {
		if strings.HasPrefix(line, "flags") && slices.Contains(strings.Fields(line), "hypervisor") {
			return true
		}
	}
	for _, file := range []string{"sys_vendor", "product_name", "product_version", "chassis_asset_tag"} {
		text := h.dmi(file)
		if slices.ContainsFunc(makers, func(name string) bool { return strings.HasPrefix(text, name) }) {
			return true
		}
	}
	driver, _ := os.Readlink(filepath.Join(card, "device/driver"))
	return exists(h.SysRoot, "hypervisor/type") ||
		slices.Contains([]string{"virtio_net", "hv_netvsc", "vmxnet3", "xen_netfront", "ena"}, filepath.Base(driver))
}

// defaultRoute is the interface and the gateway of the default route with the lowest metric (/proc/net/route: the
// addresses are hexadecimal, last byte first).
func (h *host) defaultRoute() (ifname string, gateway netip.Addr) {
	lowest := -1
	for line := range strings.Lines(h.read(h.ProcRoot, "net/route")) {
		f := strings.Fields(line) // Iface Destination Gateway Flags RefCnt Use Metric Mask MTU Window IRTT
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		ip, err := hex.DecodeString(f[2])
		metric, metricErr := strconv.Atoi(f[6])
		if err != nil || len(ip) != 4 || metricErr != nil || lowest >= 0 && metric >= lowest {
			continue
		}
		lowest, ifname, gateway = metric, f[0], netip.AddrFrom4([4]byte{ip[3], ip[2], ip[1], ip[0]})
	}
	return ifname, gateway
}

// physical follows a bridge, a bond or a VLAN down to the card that carries it; "" when there is none.
func (h *host) physical(ifname string) string {
	dir := filepath.Join(h.SysRoot, "class/net", ifname)
	if exists(dir, "device") {
		return ifname
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if lower, ok := strings.CutPrefix(e.Name(), "lower_"); ok {
			if card := h.physical(lower); card != "" {
				return card
			}
		}
	}
	return ""
}

// neighbour is the MAC address of ip on an interface, "" when the host does not know it (/proc/net/arp).
func (h *host) neighbour(ifname string, ip netip.Addr) string {
	for line := range strings.Lines(h.read(h.ProcRoot, "net/arp")) {
		f := strings.Fields(line) // IP address, HW type, Flags, HW address, Mask, Device
		if len(f) == 6 && f[0] == ip.String() && f[5] == ifname && f[3] != "00:00:00:00:00:00" {
			return valid(contract.FieldMac, strings.ToLower(f[3]))
		}
	}
	return ""
}

func exists(path ...string) bool {
	_, err := os.Stat(filepath.Join(path...))
	return err == nil
}
