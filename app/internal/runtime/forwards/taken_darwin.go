package forwards

import (
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// checkEvery is how often a forward looks whether a program of this computer took its port.
var checkEvery = ms(contract.ForwardPortCheckMs)

// taken tells whether a program of this computer listens on port on every address. macOS lets a bind of 127.0.0.1 or ::1
// succeed beside it, in either order, and then gives the forward its connections. A bind of the unspecified addresses
// finds it; it is given back at once and never listens. Our own listeners on loopback do not disturb it.
func taken(port int) bool {
	return inUse(syscall.AF_INET, &syscall.SockaddrInet4{Port: port}) || inUse(syscall.AF_INET6, &syscall.SockaddrInet6{Port: port})
}

func inUse(family int, any syscall.Sockaddr) bool {
	syscall.ForkLock.RLock()
	fd, err := syscall.Socket(family, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return false
	}
	defer syscall.Close(fd)
	_ = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
	return syscall.Bind(fd, any) == syscall.EADDRINUSE
}
