package cli

import "github.com/hazemdawahi/lunafold/app/internal/runtime/hosthelper"

// runRunnerHelper is `lunafold runner helper script|path|service --name <container> [--poweroff yes|no|wakes:<card>]`
// (power.md §6.2): it prints one file of the helper on the host, for the installer, which hands on what `runner facts
// --env` said about the power-off.
func runRunnerHelper(e *Env, args []string) error {
	f, kinds, err := flags(args, "name", "poweroff")
	if err == nil {
		err = onlyFlags(f, "name", "poweroff")
	}
	if err != nil {
		return err
	}
	if len(kinds) != 1 {
		return usageError{"expected runner helper script|path|service --name <container> [--poweroff yes|no|wakes:<card>]"}
	}
	poweroff, given := f["poweroff"]
	if !given {
		poweroff = "no"
	}
	text, err := hosthelper.File(kinds[0], f["name"], poweroff)
	if err != nil {
		return usageError{err.Error()}
	}
	e.printf("%s", text)
	return nil
}
