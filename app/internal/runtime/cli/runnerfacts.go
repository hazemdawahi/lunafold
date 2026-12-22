package cli

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/hostfacts"
)

// hostPlaces is where `runner facts` reads; tests put a fake host there.
var hostPlaces hostfacts.Options

// runRunnerFacts is `lunafold runner facts [--env] [--docker-at-boot] [--at-home]` (power.md §1): it prints where the host
// runs, for the installer, which starts it on the host's own network and adds the two things that a container cannot see.
// It needs no token and no configuration, and it always exits 0.
func runRunnerFacts(ctx context.Context, e *Env, args []string) error {
	f, rest, err := flags(args)
	if err == nil {
		err = onlyFlags(f, "env", "docker-at-boot", "at-home")
	}
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return usageError{"expected runner facts [--env] [--docker-at-boot] [--at-home]"}
	}
	given := func(flag string) bool { _, ok := f[flag]; return ok }
	places := hostPlaces
	places.DockerAtBoot = given("docker-at-boot")
	facts := hostfacts.Detect(ctx, places)
	if !given("env") {
		return e.printJSON(facts)
	}
	e.printf("%s", hostfacts.EnvLines(facts, given("at-home")))
	return nil
}
