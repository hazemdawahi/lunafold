//go:build linux

package hostfacts

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// wake asks the kernel for a card's Wake-on-LAN setting, as ethtool does. The kernel answers only with NET_ADMIN,
// because its answer can hold the card's wake password, which is not looked at here.
func wake(ifname string) contract.WakeSetting {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return contract.WakeUnknown
	}
	defer unix.Close(fd)
	wol := struct { // struct ethtool_wolinfo
		cmd, supported, armed uint32
		password              [6]byte
	}{cmd: unix.ETHTOOL_GWOL}
	req := struct { // struct ifreq
		name [unix.IFNAMSIZ]byte
		data unsafe.Pointer
		_    [24 - unsafe.Sizeof(uintptr(0))]byte
	}{data: unsafe.Pointer(&wol)}
	copy(req.name[:unix.IFNAMSIZ-1], ifname)
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.SIOCETHTOOL, uintptr(unsafe.Pointer(&req)))
	runtime.KeepAlive(&wol)
	switch {
	case errno == unix.EOPNOTSUPP, errno == 0 && wol.supported&unix.WAKE_MAGIC == 0:
		return contract.WakeNo // a driver that has no such setting cannot arm the card
	case errno != 0:
		return contract.WakeUnknown
	case wol.armed&unix.WAKE_MAGIC == 0:
		return contract.WakeOff
	}
	return contract.WakeOn
}
