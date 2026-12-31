//go:build !darwin

package sync

import "testing"

func handlePath(dirHandle) string { return "" }

func newLinuxDisk(*testing.T) string { return "" }
