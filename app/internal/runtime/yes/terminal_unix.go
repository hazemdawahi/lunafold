//go:build !windows

package yes

import (
	"os"

	"golang.org/x/sys/unix"
)

// openTTY opens the terminal that this process belongs to. An agent's own shell has none.
func openTTY() (*Terminal, error) {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	return onTTY(f), nil
}

func onTTY(f *os.File) *Terminal {
	fd := int(f.Fd())
	return NewTerminal(f, f, func() (func(), error) {
		old, err := unix.IoctlGetTermios(fd, getTermios)
		if err != nil {
			return nil, err
		}
		new := *old
		new.Lflag &^= unix.ECHO
		new.Lflag |= unix.ICANON | unix.ISIG
		new.Iflag |= unix.ICRNL
		if err := unix.IoctlSetTermios(fd, setTermios, &new); err != nil {
			return nil, err
		}
		return func() { _ = unix.IoctlSetTermios(fd, setTermios, old) }, nil
	}, func() {}) // a read may still wait in it: the end of the process closes it
}
