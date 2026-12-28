package keeper

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// No keeper on a Windows computer yet: every command runs plainly.

var errNotHere = errors.New("no command is kept on Windows yet")

func wrap(line string) int {
	c := exec.Command(shellOf(line), "-c", line)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := c.Run()
	if c.ProcessState == nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", contract.JobShellName, err)
		return 127
	}
	return c.ProcessState.ExitCode()
}

func check(string) int                { return failed(errNotHere) }
func stopAll(_, _, _ string) int      { return failed(errNotHere) }
func launch([]string) int             { return failed(errNotHere) }
func keep(_, _ string, _, _ bool) int { return failed(errNotHere) }

func begin(_ string, _ bool, _ io.Reader, out io.Writer) int {
	fmt.Fprintf(out, "%s\n%v\n", NotStarted, errNotHere)
	return 1
}
