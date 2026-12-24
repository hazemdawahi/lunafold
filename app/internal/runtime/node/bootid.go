package node

import (
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// TestBootIDEnv replaces the kernel's boot id under LUNAFOLD_TEST_HOOKS=1: two runners of one test share
// the computer that runs it.
const TestBootIDEnv = "LUNAFOLD_TEST_BOOT_ID"

// BootID is hello.bootId (stream.md §4.1, D-403): the same for every process of the running system, another
// one after its restart and on every other computer, so the router can tell a restarted process from a
// copied server. The containers of one computer share its kernel, so a machine adds its host name. "" when
// the system does not say.
func BootID(role contract.DeviceKind) string {
	id := kernelBootID()
	if v := os.Getenv(TestBootIDEnv); v != "" && os.Getenv(control.TestHooksEnv) == "1" {
		id = v
	}
	if id == "" {
		return ""
	}
	if role == contract.DeviceMachine {
		host, err := os.Hostname()
		if err != nil {
			return ""
		}
		id += "\n" + host
	}
	return contract.SHA256Hex([]byte(id))[:32]
}
