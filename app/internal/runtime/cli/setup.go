package cli

import (
	"context"
	"errors"
	"fmt"
)

// devVersion is the version of a build without -X main.version.
const devVersion = "0.0.0-dev"

// runSetup is `lunafold setup [args]`: the setup wizard of this very version (`npx --yes
// lunafold@<version> init`) on this terminal; its exit code is ours.
func runSetup(ctx context.Context, e *Env, args []string) error {
	if e.Version == devVersion {
		fmt.Fprintln(e.Stderr, "lunafold setup: development build; run setup from the repository (setup/)")
		return exitStatus(exitUsage)
	}
	if e.RunInput == nil {
		return errors.New("cannot run npx")
	}
	err := e.RunInput(ctx, e.Stdin, e.Stdout, e.Stderr, "npx", append([]string{"--yes", "lunafold@" + e.Version, "init"}, args...)...)
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) && exit.ExitCode() > 0 {
		return exitStatus(exit.ExitCode())
	}
	return err
}
