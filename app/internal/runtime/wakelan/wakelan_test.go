package wakelan

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	serverMac = "a8:a1:59:12:34:56"
	homeMac   = "3c:84:6a:65:43:21" // of the router at home
	otherMac  = "00:11:22:33:44:55"
	vrrpMac   = "00:00:5e:00:01:01" // the first group of routers in any network
)

func server(gatewayMac string) contract.HostCard {
	return contract.HostCard{Name: "enp5s0", Mac: serverMac, IP: "192.168.1.20/24", GatewayMac: gatewayMac, Wired: true, Wake: contract.WakeOn}
}

func on(index int, address, gatewayMac string) network {
	return network{index, netip.MustParsePrefix(address), gatewayMac != "none", strings.TrimPrefix(gatewayMac, "none")}
}

func TestPacket(t *testing.T) {
	got, err := Packet(serverMac)
	want := strings.Repeat("ff", 6) + strings.Repeat("a8a159123456", 16)
	if err != nil || hex.EncodeToString(got) != want {
		t.Errorf("%x (%v), want %s", got, err, want)
	}
	for _, bad := range []string{"", "a8:a1:59:12:34", "a8-a1-59-12-34-56", "A8:A1:59:12:34:56", "00:00:5e:00:53:01:02:03", "-h"} {
		if p, err := Packet(bad); err == nil || p != nil {
			t.Errorf("%q: %x", bad, p)
		}
	}
}

// Whether this computer is on the server's network, and which of its own networks it sends from (power.md §7).
func TestFind(t *testing.T) {
	for name, c := range map[string]struct {
		card contract.HostCard
		own  []network
		want Where
		from int // interface, 0 for none
	}{
		"the same gateway":                       {server(homeMac), []network{on(4, "10.0.0.5/8", otherMac), on(5, "192.168.1.7/24", homeMac)}, Yes, 5},
		"the same gateway, new addresses":        {server(homeMac), []network{on(5, "192.168.178.7/24", homeMac)}, Yes, 5},
		"only the addresses fit":                 {server(homeMac), []network{on(5, "192.168.1.7/24", otherMac)}, Maybe, 5},
		"a second network without a gateway":     {server(homeMac), []network{on(4, "10.0.0.5/8", otherMac), on(5, "192.168.1.7/24", "none")}, Maybe, 5},
		"this computer's gateway is not known":   {server(homeMac), []network{on(5, "10.0.0.5/8", "")}, Maybe, 5},
		"the server's gateway is not known":      {server(""), []network{on(5, "10.0.0.5/8", otherMac)}, Maybe, 5},
		"neither is known, the addresses fit":    {server(""), []network{on(4, "10.0.0.5/8", ""), on(5, "192.168.1.7/24", "")}, Maybe, 5},
		"another network":                        {server(homeMac), []network{on(5, "10.0.0.5/8", otherMac)}, No, 0},
		"an address that many routers have":      {server(vrrpMac), []network{on(5, "10.0.0.5/8", vrrpMac)}, Maybe, 5},
		"no network":                             {server(homeMac), nil, No, 0},
		"no network and nothing known":           {server(""), nil, No, 0},
		"only a cable to something, no gateway":  {server(homeMac), []network{on(5, "169.254.3.4/16", "none")}, No, 0},
		"the server's address is not an address": {contract.HostCard{Mac: serverMac, IP: "x", GatewayMac: homeMac}, []network{on(5, "10.0.0.5/8", otherMac)}, No, 0},
	} {
		where, from := find(c.card, c.own)
		index := 0
		if from != nil {
			index = from.index
		}
		if where != c.want || index != c.from {
			t.Errorf("%s: %s from %d, want %s from %d", name, where, index, c.want, c.from)
		}
	}
}

func TestBroadcast(t *testing.T) {
	for network, want := range map[string]string{
		"192.168.1.20/24": "192.168.1.255", "192.168.0.20/23": "192.168.1.255", "10.1.2.3/8": "10.255.255.255",
		"192.168.1.20/26": "192.168.1.63", "192.168.1.20/32": "192.168.1.20", "192.168.1.20/0": "255.255.255.255",
	} {
		if got := broadcast(netip.MustParsePrefix(network)); got.String() != want {
			t.Errorf("%s: %s, want %s", network, got, want)
		}
	}
}

// A real send on this computer's own loopback: every packet arrives, to both addresses. After the caller's end or the
// order's no more goes out.
func TestSendOnTheLoopback(t *testing.T) {
	loopback := network{}
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, ifc := range interfaces {
		if ifc.Flags&net.FlagLoopback != 0 {
			loopback.index, loopback.address = ifc.Index, netip.MustParsePrefix("127.0.0.1/8")
		}
	}
	var listeners []net.PacketConn
	var to []netip.AddrPort
	for range 2 {
		l, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		listeners, to = append(listeners, l), append(to, netip.MustParseAddrPort(l.LocalAddr().String()))
	}
	packet, err := Packet(serverMac)
	if err != nil {
		t.Fatal(err)
	}
	never := func() bool { return false }
	if err := loopback.send(context.Background(), packet, time.Millisecond, never, to...); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1500)
	receive := func(l net.PacketConn, wait time.Duration) error {
		_ = l.SetReadDeadline(time.Now().Add(wait))
		n, _, err := l.ReadFrom(buf)
		if err == nil && !bytes.Equal(buf[:n], packet) {
			t.Errorf("read %x", buf[:n])
		}
		return err
	}
	for _, l := range listeners {
		for range contract.WakePackets {
			if err := receive(l, 10*time.Second); err != nil {
				t.Fatal(err)
			}
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var perr contract.PowerError
	if err := loopback.send(ctx, packet, time.Hour, never, to...); !errors.As(err, &perr) || perr.Class != contract.PowerUnreachable {
		t.Errorf("after the end: %v", err)
	}
	// The computer slept before the first packet, or between the first and the second.
	for sent, want := range []contract.PowerClass{contract.PowerTimeout, ""} {
		asked := 0
		late := func() bool { asked++; return asked > sent }
		perr = contract.PowerError{}
		if err := loopback.send(context.Background(), packet, time.Millisecond, late, to...); errors.As(err, &perr) != (want != "") || perr.Class != want {
			t.Errorf("late after %d: %v", sent, err)
		}
		for range sent {
			if err := receive(listeners[0], 10*time.Second); err != nil {
				t.Errorf("late after %d: %v", sent, err)
			}
		}
		if receive(listeners[0], 50*time.Millisecond) == nil {
			t.Errorf("late after %d: one more packet came", sent)
		}
	}
}

// Send never sends for a card whose address is not one, or too late, and gives a class the hub knows.
func TestSendRefuses(t *testing.T) {
	want := contract.PowerFailed
	if !canSend {
		want = contract.PowerNoWay
		if where := Same(server(homeMac)); where != No {
			t.Errorf("on a computer that cannot send: %s", where)
		}
	}
	var perr contract.PowerError
	if err := Send(context.Background(), contract.HostCard{Mac: "-h"}, time.Now().Add(time.Hour)); !errors.As(err, &perr) || perr.Class != want {
		t.Errorf("%v, want %s", err, want)
	}
	// Nothing leaves this computer here: the order is over. (Without a network it is unreachable.)
	if err := Send(context.Background(), server(""), time.Now()); !errors.As(err, &perr) ||
		canSend && perr.Class != contract.PowerTimeout && perr.Class != contract.PowerUnreachable {
		t.Errorf("too late: %v", err)
	}
}
