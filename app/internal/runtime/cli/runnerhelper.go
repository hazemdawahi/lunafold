package cli

import "github.com/hazemdawahi/lunafold/app/internal/runtime/hosthelper"

// runRunnerHelper is `lunafold runner helper script|path|service --name <container> [--poweroff yes|no|wakes:<card>]
// [--restart yes|no]` (power.md §6.2): it prints one file of the helper on the host, for the installer, which hands on
// what `runner facts --env` said about the power-off.
func runRunnerHelper(e *Env, args []string) error {
	f, kinds, err := flags(args, "name", "poweroff", "restart")
	if err == nil {
		err = onlyFlags(f, "name", "poweroff", "restart")
	}
	if err != nil {
		return err
	}
	if len(kinds) != 1 {
		return usageError{"expected runner helper script|path|service --name <container> [--poweroff yes|no|wakes:<card>] [--restart yes|no]"}
	}
	poweroff, given := f["poweroff"]
	if !given {
		poweroff = "no"
	}
	restart, given := f["restart"]
	if given && restart != "yes" && restart != "no" {
		return usageError{"--restart is yes or no"}
	}
	text, err := hosthelper.File(kinds[0], f["name"], poweroff, restart == "yes")
	if err != nil {
		return usageError{err.Error()}
	}
	e.printf("%s", text)
	return nil
}
