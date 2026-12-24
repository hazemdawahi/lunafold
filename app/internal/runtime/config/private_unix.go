//go:build !windows

package config

import "os"

// PrivateDir creates dir, or tightens an existing one, so that only its owner may open it: mode 0700.
func PrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}
