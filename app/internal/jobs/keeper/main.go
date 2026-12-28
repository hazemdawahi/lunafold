// Package keeper is `lunafold-sh` (contracts/jobs.md §3, §4 and §8): the wrapper that an agent starts in the place of its
// command, and the keeper that owns the command. It is the lunafold program under another name.
//
// The wrapper is not switched on: no agent is started with it yet. What another device of the owner's asked for has a keeper (§13).
package keeper

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"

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
	startCall  = "__start"  // <jobs> [machine]: starts the command that its input names, and says on out whether it began (jobs.md §13.5)
	launchCall = "__launch" // <jobs> <jobId> [machine] [begins]: starts the keeper in a session of its own and leaves
	keepCall   = "__keep"   // <jobs> <jobId> [machine] [begins]: the keeper
)

const (
	machineArg = "machine"
	beginsArg  = "begins" // the reader leaves once the command began, so the keeper says that too
)

// What a start says on its output: Began once the command runs or ran, NotStarted when it never will, and why in the next line.
// Nothing: nobody knows.
const (
	Began      = "began"
	NotStarted = "not started"
)

// What tests set lower. Everything else reads the contract's numbers where it needs them.
var (
	minMs        int64  = contract.JobMinMs
	workedMs     int64  = contract.JobWorkedMs
	runningMax          = contract.JobsRunningMax
	processesMax uint64 = contract.JobProcessesMax
)

// Begin is what `lunafold-sh __start` reads (jobs.md §13.5). It comes on the input, since every program of the same user can
// read arguments.
type Begin struct {
	Record contract.JobRecord `json:"record"` // without a Shell: bash, else sh
	Env    []string           `json:"env"`    // the whole environment of the command, NAME=value each
	First  string             `json:"first,omitempty"`
}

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
	case call == startCall && len(args) <= 3:
		return begin(args[1], slices.Contains(args[2:], machineArg), os.Stdin, os.Stdout)
	case call == launchCall && len(args) >= 3:
		return launch(args[1:])
	case call == keepCall && len(args) >= 3:
		return keep(args[1], args[2], slices.Contains(args[3:], machineArg), slices.Contains(args[3:], beginsArg))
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
