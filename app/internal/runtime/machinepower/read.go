package machinepower

import (
	"cmp"
	"encoding/json"
	"net/netip"
	"path"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// View is what a provider says about one server.
type View struct {
	State contract.ServerState
	// Tag is the device id of the machine that the server is tagged as, "" without a tag. Server is the value of the
	// second tag.
	Tag, Server string
	// Name is the server's name at the provider, which the owner knows it by; its id when it has none.
	Name string
	// Size is the kind of server, as in contract.PowerPlan.
	Size string
	// Grouped: a group at the provider replaces the server when it stops. It can have joined after its plan was made.
	Grouped bool
	// Addresses are the public and private ones: a single address is a /32 or a /128, and Hetzner gives a server a /64.
	Addresses []netip.Prefix
}

// SameServer reports whether one of the provider's addresses for a server was seen: one at which this computer reached it
// (power.md §5.1). A private address says nothing: many networks give out the same ones.
func SameServer(v View, seen []netip.Addr) bool {
	return slices.ContainsFunc(seen, func(a netip.Addr) bool {
		a = a.Unmap().WithZone("")
		return !a.IsPrivate() && slices.ContainsFunc(v.Addresses, func(p netip.Prefix) bool { return p.Contains(a) })
	})
}

// parse reads the answer to PowerRead.
func parse(p contract.PowerPlan, out []byte) (View, error) {
	var word, name, size, group string
	var addresses []string
	tags := map[string]string{}
	missing := false
	var err error
	switch p.Provider {
	case contract.HostAWS:
		var s *struct {
			State, Size, Public, Private string
			Tags                         []struct{ Key, Value string }
		}
		if err = json.Unmarshal(out, &s); s == nil {
			missing = true // null: the account has no such server
			break
		}
		for _, t := range s.Tags {
			tags[t.Key] = t.Value
		}
		word, name, addresses = s.State, tags["Name"], []string{s.Public, s.Private}
		size, group = s.Size, tags["aws:autoscaling:groupName"]
	case contract.HostGCP:
		var s struct {
			Status, MachineType string
			Labels              map[string]string
			NetworkInterfaces   []struct {
				NetworkIP     string
				AccessConfigs []struct{ NatIP string }
			}
		}
		err = json.Unmarshal(out, &s)
		word, tags, size = s.Status, s.Labels, path.Base(s.MachineType) // an address
		for _, n := range s.NetworkInterfaces {
			addresses = append(addresses, n.NetworkIP)
			for _, c := range n.AccessConfigs {
				addresses = append(addresses, c.NatIP)
			}
		}
	case contract.HostAzure:
		var s struct {
			State, Size, Group, Public, Private string
			Tags                                map[string]string
		}
		err = json.Unmarshal(out, &s)
		word, name, tags, size, group = s.State, path.Base(p.ID), s.Tags, s.Size, s.Group
		addresses = append(strings.Split(s.Public, ","), strings.Split(s.Private, ",")...)
	case contract.HostHetzner:
		type address struct{ IP string }
		var s struct {
			Name, Status string
			Labels       map[string]string
			PublicNet    struct{ IPv4, IPv6 address } `json:"public_net"`
			PrivateNet   []address                    `json:"private_net"`
		}
		err = json.Unmarshal(out, &s)
		word, name, tags, addresses = s.Status, s.Name, s.Labels, []string{s.PublicNet.IPv4.IP, s.PublicNet.IPv6.IP}
		for _, a := range s.PrivateNet {
			addresses = append(addresses, a.IP)
		}
	case contract.HostDigitalOcean:
		type address struct {
			IP string `json:"ip_address"`
		}
		var list []struct {
			Name, Status string
			Tags         []string
			Networks     struct{ V4, V6 []address }
		}
		if err = json.Unmarshal(out, &list); len(list) != 1 {
			missing = true
			break
		}
		word, name = list[0].Status, list[0].Name
		for _, t := range list[0].Tags {
			// A tag has no value here, so that of an earlier machine on the same server can still be there.
			if id, ok := strings.CutPrefix(t, contract.PowerTag+":"); ok && tags[contract.PowerTag] != p.MachineID {
				tags[contract.PowerTag] = id
			}
		}
		for _, a := range append(list[0].Networks.V4, list[0].Networks.V6...) {
			addresses = append(addresses, a.IP)
		}
	}
	if err != nil {
		return View{State: contract.ServerUnknown}, contract.PowerError{Class: contract.PowerFailed, Message: "its answer is not the JSON it was asked for"}
	}
	if missing {
		return View{State: contract.ServerUnknown}, contract.PowerError{Class: contract.PowerNotFound}
	}
	v := View{State: contract.ServerUnknown, Tag: tags[contract.PowerTag], Server: tags[contract.PowerServerTag], Name: cmp.Or(name, p.ID), Size: size, Grouped: group != ""}
	if s, ok := states[p.Provider][word]; ok {
		v.State = s
	}
	for _, text := range addresses {
		if a, err := netip.ParseAddr(strings.TrimSpace(text)); err == nil {
			v.Addresses = append(v.Addresses, netip.PrefixFrom(a, a.BitLen()))
		} else if network, err := netip.ParsePrefix(text); err == nil {
			v.Addresses = append(v.Addresses, network)
		}
	}
	return v, nil
}
