//go:build !windows

package cli

import (
	"syscall"
	"testing"
)

func makePipe(t *testing.T, at string) {
	t.Helper()
	if err := syscall.Mkfifo(at, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Only Windows lets a program keep others from a file by having it open.
func holdFile(t *testing.T, _ string)  { t.Fatal("only on Windows") }
func letGo(t *testing.T)               { t.Fatal("only on Windows") }
func writeHeld(t *testing.T, _ string) { t.Fatal("only on Windows") }
