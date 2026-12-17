// Command probe is a test tool of the machine image tests (machine/test/imagetest). The tests mount its linux build
// read-only into the containers at /opt/lunafold-test/probe; it is never part of the image.
//
//	probe                          prints what the calling user can and cannot do as one JSON line (machine.md §1.2,
//	                               agents.md §2.2)
//	probe --exec <argv>...         the same line on stderr, then becomes argv in the same process: as
//	                               LUNAFOLD_ACP_AGENT_COMMAND the runner starts it as the agent, the line lands in the
//	                               agent's log under /data/logs/agents, and the real agent (the fake ACP agent) runs on
//	probe fly-api-server <socket>  serves HTTP on a unix socket like Fly's /.fly/api (the /.fly lock's fixture)
package main

import (
	"fmt"
	"os"
)

func main() {
	args := os.Args[1:]
	switch {
	case len(args) == 0:
		os.Exit(runProbe(os.Stdout, nil))
	case len(args) >= 2 && args[0] == "--exec":
		os.Exit(runProbe(os.Stderr, args[1:]))
	case len(args) == 2 && args[0] == "fly-api-server":
		os.Exit(runFlyAPIServer(args[1]))
	default:
		fmt.Fprintln(os.Stderr, "usage: probe [--exec <argv>...] | probe fly-api-server <socket>")
		os.Exit(2)
	}
}
