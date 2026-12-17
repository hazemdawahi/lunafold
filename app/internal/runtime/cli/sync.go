package cli

import (
	"context"
	"maps"
	"slices"
)

// runSync is `lunafold sync flush|pause|resume|rescan [id]` and `lunafold sync reject
// <confirmationId>` over the control socket (config.md §3): flush takes a namespace and prints the
// reached heads; pause, resume and rescan take a space id, without one they act on every space.
func runSync(ctx context.Context, e *Env, args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return usageError{"expected flush|pause|resume|rescan [id] or reject <confirmationId>"}
	}
	var id *string
	if len(args) == 2 {
		id = &args[1]
	}
	switch args[0] {
	case "flush":
		heads, err := e.client().Flush(ctx, id)
		if err != nil {
			return err
		}
		for _, ns := range slices.Sorted(maps.Keys(heads)) {
			e.printf("%s %d\n", ns, heads[ns])
		}
		return nil
	case "pause", "resume", "rescan":
		if err := e.client().SyncControl(ctx, args[0], id); err != nil {
			return err
		}
		e.printf("sync %s: done\n", args[0])
		return nil
	case "reject":
		if id == nil {
			return usageError{"expected reject <confirmationId>"}
		}
		g, err := e.client().RejectGuard(ctx, *id)
		if err != nil {
			return err
		}
		e.printf("guard %s on %s: %s (%s, %d deletes)\n", g.ConfirmationID, g.Namespace, g.State, g.Reason, g.DeleteCount)
		return nil
	}
	return usageError{"unknown sync action " + args[0]}
}
