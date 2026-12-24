//go:build !windows

// Package ownfile reads and replaces files by their path that other programs use too: Lunafold's own under ~/.lunafold and
// the settings of an agent. On macOS and Linux an open file is in nobody's way, so these are the calls of package os. A
// workspace's files go through internal/sync, by the handle of their folder.
package ownfile

import "os"

// Open opens a file to read it, with flag besides.
func Open(path string, flag int) (*os.File, error) { return os.OpenFile(path, os.O_RDONLY|flag, 0) }

// Read is os.ReadFile.
func Read(path string) ([]byte, error) { return os.ReadFile(path) }

// Replace puts the file from in the place of to, which is in the same folder.
func Replace(from, to string) error { return os.Rename(from, to) }
