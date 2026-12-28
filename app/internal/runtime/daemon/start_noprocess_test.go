//go:build !darwin && !linux

package daemon

func startsProgram() bool { return false }
