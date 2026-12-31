//go:build !darwin

package sync

import "testing"

func losePath(dirHandle) string { return "" }

func newLinuxDisk(*testing.T) string { return "" }
