package cli

import (
	"context"
	"net"
	"net/netip"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wakelan"
)

const atHomeUsage = "at-home <ip/prefix> <gateway mac>"

// sameNetwork is wakelan.Same; tests put another network there.
var sameNetwork = wakelan.Same

// runAtHome is `lunafold at-home <ip/prefix> <gateway mac>`, for setup (power.md §1.3): it prints yes, maybe or no, whether
// this computer is on the network of the server that has this address and this gateway. It changes nothing and sends nothing.
func runAtHome(_ context.Context, e *Env, args []string) error {
	if len(args) != 2 {
		return usageError{"expected a server's address and its gateway's MAC address"}
	}
	if _, err := netip.ParsePrefix(args[0]); err != nil {
		return usageError{"the first argument is no address with its prefix length, such as 192.168.1.20/24"}
	}
	if _, err := net.ParseMAC(args[1]); err != nil {
		return usageError{"the second argument is no MAC address"}
	}
	e.printf("%s\n", sameNetwork(contract.HostCard{IP: args[0], GatewayMac: args[1]}))
	return nil
}
