//go:build !linux

package runner

// setNotDumpable is Linux-only; the runner only runs on Linux machines.
func setNotDumpable() error { return nil }

func setNoCoreDumps() error { return nil }

func dumpable() (int, error) { return 0, nil }
