// Package keeper is `lunafold-sh` (contracts/jobs.md §3, §4 and §8): the wrapper that an agent starts in the place of its
// command, and the keeper that owns the command. It is the lunafold program under another name.
//
// Not switched on: no agent is started with it yet.
package keeper

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Help is `lunafold-sh __help <jobs>`: it answers on out what the runner asks on in (jobs.md §6). app/cmd/lunafold fills it
// from the store, which the wrapper itself has no use for.
var Help func(ctx context.Context, jobs string, in io.Reader, out io.Writer) error

// Lunafold's own calls. Each has more than one argument, so no line of an agent is ever taken for one.
const (
	checkCall  = "__check"  // <jobs>
	stopCall   = "__stop"   // <jobs> <by> <graceMs>
	helpCall   = "__help"   // <jobs>
	launchCall = "__launch" // <jobs> <jobId> [machine]: starts the keeper in a session of its own and leaves
	keepCall   = "__keep"   // <jobs> <jobId> [machine]: the keeper
)

// What tests set lower. Everything else reads the contract's numbers where it needs them.
var (
	minMs        int64  = contract.JobMinMs
	workedMs     int64  = contract.JobWorkedMs
	runningMax          = contract.JobsRunningMax
	processesMax uint64 = contract.JobProcessesMax
)

// Main is the whole program under the name contract.JobShellName. args are the arguments without that name, and it returns
// the exit code.
func Main(args []string) int {
	call := ""
	if len(args) > 1 {
		call = args[0]
	}
	switch {
	case len(args) == 1:
		return wrap(args[0])
	case call == checkCall && len(args) == 2:
		return check(args[1])
	case call == stopCall && len(args) == 4:
		return stopAll(args[1], args[2], args[3])
	case call == helpCall && len(args) == 2 && Help != nil:
		return failed(Help(context.Background(), args[1], os.Stdin, os.Stdout))
	case call == launchCall && len(args) >= 3:
		return launch(args[1:])
	case call == keepCall && len(args) >= 3:
		return keep(args[1], args[2], len(args) > 3)
	}
	fmt.Fprintf(os.Stderr, "usage: %s '<line>'\n", contract.JobShellName)
	return 2
}

// failed is the exit code of one of Lunafold's own calls.
func failed(err error) int {
	if err == nil {
		return 0
	}
	fmt.Fprintf(os.Stderr, "%s: %v\n", contract.JobShellName, err)
	return 1
}
