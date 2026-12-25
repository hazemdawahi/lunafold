package runner

import (
	"os"
	"os/exec"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/ports"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/tunnel"
)

// newPorts makes what finds the listening ports and what answers forwarded connections to them (machine.md §1.9). Both
// outlive a node that is built again for new paths.
func (r *runner) newPorts() {
	cfg := ports.Config{UID: uint32(r.base.UID), Spaces: r.spaces, Report: func() { r.node().Engine.RefreshStatus() }, Clock: r.clock,
		Logger: r.log.With("component", "ports"), Read: r.o.ReadSockets}
	var luna *contract.FileOwner
	if r.base.UID != int64(os.Geteuid()) {
		luna = &contract.FileOwner{UID: LunaUID, GID: LunaGID}
	} else { // the local provider: a daemon may run on the same computer
		cfg.Own = "lunafold"
	}
	if r.o.Executable != "" {
		cfg.Labels = ports.Helper(r.o.Executable, func(cmd *exec.Cmd) { asUser(cmd, luna) })
	}
	r.watcher = ports.New(cfg)
	r.tunnels = tunnel.New(tunnel.Config{Role: contract.DeviceMachine, RouterURL: r.env.RouterURL, Token: r.tok.get,
		UserAgent: contract.UserAgent(r.o.Version, contract.OSLinux, hostArch(), contract.DeviceMachine), HTTPClient: r.o.HTTPClient,
		Clock: r.clock, Logger: r.log.With("component", "tunnel"), Dial: r.watcher.Dial})
}
