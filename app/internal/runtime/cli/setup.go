package cli

import "context"

// devVersion is the version of a build without -X main.version.
const devVersion = "0.0.0-dev"

// runSetup is `lunafold setup [args]`: the setup wizard of this very version (`npx --yes
// lunafold@<version> init`) on this terminal; its exit code is ours.
func runSetup(ctx context.Context, e *Env, args []string) error {
	return e.runPackage(ctx, "setup", "init", args)
}
