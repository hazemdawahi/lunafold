// Package wakelan starts a server at home with the magic packet, from a computer on its network (power.md §7). Only a
// Mac sends it so far.
package wakelan

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Where says whether this computer is on a server's network.
type Where string

const (
	Yes   Where = "yes"
	Maybe Where = "maybe" // the addresses fit, or one of the two gateways is not known
	No    Where = "no"
)

// port is the discard port, where nothing answers a magic packet.
const port = 9

// Packet is the magic packet for a network card: 6 bytes FF, then its MAC address 16 times.
func Packet(mac string) ([]byte, error) {
	address, err := net.ParseMAC(mac)
	if err != nil || !contract.FieldMac.Valid(mac) {
		return nil, fmt.Errorf("%q is not a MAC address", mac)
	}
	return append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(address, 16)...), nil
}

// Same reports whether this computer is on the card's network: its own gateway has the MAC address that the server's
// gateway had.
func Same(card contract.HostCard) Where {
	where, _ := find(card, networks())
	return where
}

// Send wakes the card's server. A nil error says that a packet went out, not that the server is on: a packet on another
// network wakes nothing. None goes out after notAfter, by the wall clock: a computer that slept in the middle of this
// would else start the server hours later. Every error is a contract.PowerError.
func Send(ctx context.Context, card contract.HostCard, notAfter time.Time) error {
	if !canSend {
		return contract.PowerError{Class: contract.PowerNoWay, Message: "only a Mac can wake a server"}
	}
	packet, err := Packet(card.Mac)
	if err != nil {
		return contract.PowerError{Class: contract.PowerFailed, Message: err.Error()}
	}
	where, from := find(card, networks())
	if where == No || from == nil {
		return contract.PowerError{Class: contract.PowerUnreachable, Message: "this computer is not on the server's network"}
	}
	late := func() bool { return !time.Now().Round(0).Before(notAfter) } // Round drops the clock that stands still in a sleep
	return from.send(ctx, packet, contract.WakePacketGapMs*time.Millisecond, late,
		netip.AddrPortFrom(broadcast(from.address), port), netip.MustParseAddrPort(fmt.Sprintf("255.255.255.255:%d", port)))
}

// network is one IPv4 network that this computer is on.
type network struct {
	index      int          // of the interface
	address    netip.Prefix // this computer's own address there
	hasGateway bool         // a default route goes through it
	gatewayMac string       // "" when it is not known
}

// sharedMac is an address that several routers have together (VRRP, HSRP). Networks everywhere have the same one, so it
// names none.
var sharedMac = regexp.MustCompile(`^(00:00:5e:00:0[12]|00:00:0c:07:ac|00:00:0c:9f:f[0-9a-f]):`)

// find compares the card's network with this computer's own and picks the one to send from: the one with the server's
// gateway, else the one that holds the server's address, else one that goes to a gateway. nil: there is none.
func find(card contract.HostCard, own []network) (Where, *network) {
	server, _ := netip.ParsePrefix(card.IP)
	var holds, first *network
	named := card.GatewayMac != "" && !sharedMac.MatchString(card.GatewayMac)
	known := named
	for i := range own {
		n := &own[i]
		switch {
		case named && n.hasGateway && n.gatewayMac == card.GatewayMac:
			return Yes, n
		case holds == nil && n.address.Contains(server.Addr()):
			holds = n
		}
		if n.hasGateway {
			known = known && n.gatewayMac != ""
			if first == nil {
				first = n
			}
		}
	}
	switch {
	case holds != nil:
		return Maybe, holds
	case first == nil || known:
		return No, nil
	}
	return Maybe, first
}

// broadcast is the last address of a network.
func broadcast(p netip.Prefix) netip.Addr {
	ip := p.Addr().As4()
	for i := range ip {
		ip[i] |= byte(0xff >> min(8, max(0, p.Bits()-8*i)))
	}
	return netip.AddrFrom4(ip)
}

// send sends the packet to each address, wakePackets times, since UDP may lose one. It fails only when none went out. late
// is asked before each of them.
func (n *network) send(ctx context.Context, packet []byte, gap time.Duration, late func() bool, to ...netip.AddrPort) error {
	conn, err := (&net.ListenConfig{Control: boundTo(n.index)}).ListenPacket(ctx, "udp4", netip.AddrPortFrom(n.address.Addr(), 0).String())
	if err != nil {
		return contract.PowerError{Class: contract.PowerUnreachable, Message: err.Error()}
	}
	defer conn.Close()
	sent := false
	for i := range contract.WakePackets {
		if i > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(gap):
			}
		}
		if ctx.Err() != nil {
			err = ctx.Err()
			break
		}
		if late() {
			if sent {
				return nil
			}
			return contract.PowerError{Class: contract.PowerTimeout, Message: "the order came too late"}
		}
		for _, address := range to {
			if _, werr := conn.WriteTo(packet, net.UDPAddrFromAddrPort(address)); werr != nil {
				err = werr
			} else {
				sent = true
			}
		}
	}
	if !sent {
		return contract.PowerError{Class: contract.PowerUnreachable, Message: err.Error()}
	}
	return nil
}
