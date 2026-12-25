//go:build darwin && cgo

package netcost

/*
#cgo LDFLAGS: -framework Network
#include <Network/Network.h>
#include <dispatch/dispatch.h>

extern void lunafoldNetworkCosts(int costly);

// lf_follow watches the way out of this Mac for the life of the process. The system calls at once, and at each change.
static int lf_follow(void) {
	nw_path_monitor_t monitor = nw_path_monitor_create();
	if (monitor == NULL) return 0;
	nw_path_monitor_set_queue(monitor, dispatch_queue_create("lunafold.netcost", DISPATCH_QUEUE_SERIAL));
	nw_path_monitor_set_update_handler(monitor, ^(nw_path_t path) {
		lunafoldNetworkCosts(nw_path_is_expensive(path) || nw_path_is_constrained(path));
	});
	nw_path_monitor_start(monitor);
	return 1;
}
*/
import "C"

// follow asks the Network framework: a phone's hotspot is expensive, Low Data Mode is constrained.
func follow() bool { return C.lf_follow() != 0 }

//export lunafoldNetworkCosts
func lunafoldNetworkCosts(costly C.int) { says(costly != 0) }
