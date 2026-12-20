package deploytest

import (
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

// openTerminal makes a pseudo terminal: the test's end of it, and the name of the end a command gets as its terminal.
func openTerminal() (*os.File, string, error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, "", err
	}
	var unlock int32 // 0 unlocks the other end
	var number uint32
	for request, arg := range map[uintptr]unsafe.Pointer{syscall.TIOCSPTLCK: unsafe.Pointer(&unlock), syscall.TIOCGPTN: unsafe.Pointer(&number)} {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), request, uintptr(arg)); errno != 0 {
			_ = m.Close()
			return nil, "", errno
		}
	}
	return m, "/dev/pts/" + strconv.Itoa(int(number)), nil
}
