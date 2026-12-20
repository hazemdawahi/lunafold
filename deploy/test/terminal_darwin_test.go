package deploytest

import (
	"bytes"
	"os"
	"syscall"
	"unsafe"
)

// openTerminal makes a pseudo terminal: the test's end of it, and the name of the end a command gets as its terminal.
func openTerminal() (*os.File, string, error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, "", err
	}
	name := make([]byte, 128)
	for _, request := range []uintptr{syscall.TIOCPTYGRANT, syscall.TIOCPTYUNLK, syscall.TIOCPTYGNAME} {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), request, uintptr(unsafe.Pointer(&name[0]))); errno != 0 {
			_ = m.Close()
			return nil, "", errno
		}
	}
	end := bytes.IndexByte(name, 0)
	if end < 0 {
		end = len(name)
	}
	return m, string(name[:end]), nil
}
