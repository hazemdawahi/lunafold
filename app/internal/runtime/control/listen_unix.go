//go:build !windows

package control

import (
	"net"
	"os"
)

// listenUnix listens on the socket at path, mode 0600.
func listenUnix(path string) (net.Listener, error) {
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}
