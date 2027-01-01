//go:build !lunafold_tray

package cli

import (
	"context"
	"encoding/json"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/tray"
)

const hasTray = false

func runTray(ctx context.Context, e *Env, _ []string) error {
	tray.Others = e.iconSays
	tray.Follow(ctx, e.client(), func(m tray.Menu) {
		b, _ := json.Marshal(m)
		e.printf("%s\n", b)
	}, 2*time.Second)
	return nil
}
