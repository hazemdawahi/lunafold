//go:build !linux

package stay

import (
	"log/slog"
	"os"
)

// adopts: a server is a Linux machine. Elsewhere nothing comes to this process, so nothing here ends what an agent left.
const adopts = false

func adopt(chan os.Signal, *slog.Logger) (stop func()) { return func() {} }

func children() []int { return nil }

func collect(int) bool { return false }
