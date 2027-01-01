//go:build !lunafold_tray

package cli

import (
	"context"
	"encoding/json"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/tray"
)

const hasTray = false

// Only in this copy, for the story of the lines: what the icon says, one JSON line for each change.
func runTray(ctx context.Context, e *Env, _ []string) error {
	tray.Others = e.iconSays
	last := ""
	tray.Follow(ctx, e.client(), func(m tray.Menu) {
		b, _ := json.Marshal(m)
		if string(b) != last {
			last = string(b)
			e.printf("%s\n", b)
		}
	}, 2*time.Second)
	list, _ := e.client().Projects(ctx)
	_ = statustext.MoreProjects(len(list))
	return nil
}
