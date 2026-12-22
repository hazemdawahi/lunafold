package wakelan

import (
	"net"
	"net/netip"
	"syscall"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

const canSend = true

// networks reads this Mac's own IPv4 networks that take a broadcast, each with the MAC address of its gateway. Without
// the Local Network permission macOS may show no neighbour, and that address is then unknown.
func networks() []network {
	gateways := map[int]netip.Addr{} // by interface
	each(route.RIBTypeRoute, 0, func(index int, to netip.Addr, via route.Addr) {
		if via, ok := via.(*route.Inet4Addr); ok && to.IsUnspecified() {
			gateways[index] = netip.AddrFrom4(via.IP)
		}
	})
	macs := map[int]string{}
	each(syscall.NET_RT_FLAGS, syscall.RTF_LLINFO, func(index int, to netip.Addr, via route.Addr) {
		if via, ok := via.(*route.LinkAddr); ok && len(via.Addr) == 6 && to == gateways[index] {
			macs[index] = net.HardwareAddr(via.Addr).String()
		}
	})
	const wanted = net.FlagUp | net.FlagBroadcast
	var out []network
	interfaces, _ := net.Interfaces()
	for _, ifc := range interfaces {
		addresses, _ := ifc.Addrs()
		for _, a := range addresses {
			p, err := netip.ParsePrefix(a.String())
			if err == nil && p.Addr().Is4() && ifc.Flags&wanted == wanted {
				out = append(out, network{ifc.Index, p, gateways[ifc.Index].IsValid(), macs[ifc.Index]})
			}
		}
	}
	return out
}

// each calls fn for each IPv4 entry of the kernel's routing table: its interface, its destination and its gateway.
func each(kind route.RIBType, flags int, fn func(index int, to netip.Addr, via route.Addr)) {
	raw, err := route.FetchRIB(syscall.AF_INET, kind, flags)
	if err != nil {
		return
	}
	messages, _ := route.ParseRIB(route.RIBTypeRoute, raw)
	for _, m := range messages {
		m, ok := m.(*route.RouteMessage)
		if !ok || len(m.Addrs) <= syscall.RTAX_GATEWAY {
			continue
		}
		if to, ok := m.Addrs[syscall.RTAX_DST].(*route.Inet4Addr); ok {
			fn(m.Index, netip.AddrFrom4(to.IP), m.Addrs[syscall.RTAX_GATEWAY])
		}
	}
}

// boundTo keeps a socket on one interface, whatever the routes say: with a VPN they lead away from the local network.
func boundTo(index int) func(string, string, syscall.RawConn) error {
	return func(_, _ string, c syscall.RawConn) error {
		var bound error
		err := c.Control(func(fd uintptr) {
			bound = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, index)
		})
		if err != nil {
			return err
		}
		return bound
	}
}
