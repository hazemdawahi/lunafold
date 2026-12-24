//go:build !lunafold_tray

package cli

import (
	"context"
	"errors"
)

const hasTray = false

func runTray(context.Context, *Env, []string) error {
	return errors.New("this lunafold was built without the tray (build with -tags lunafold_tray)")
}
