//go:build lunafold_tray

package tray

import (
	"context"

	"fyne.io/systray"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// OpenPage opens the page of the hub in the person's browser (auth.md §13.1). Whoever calls Run sets it before.
var OpenPage func(ctx context.Context) error

// addOpen adds "Open Lunafold". When the page does not open, status says why until the next status of the daemon.
func addOpen(ctx context.Context, status *systray.MenuItem) {
	open := systray.AddMenuItem("Open Lunafold", "lunafold open")
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-open.ClickedCh:
				if err := OpenPage(ctx); err != nil {
					status.SetTitle("Could not open the page: " + statustext.Why(err))
				}
			}
		}
	}()
}
