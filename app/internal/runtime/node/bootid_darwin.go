package node

import (
	"strings"

	"golang.org/x/sys/unix"
)

// kernelBootID is the kernel's id of this boot session, a random UUID.
func kernelBootID() string {
	id, err := unix.Sysctl("kern.bootsessionuuid")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(id)
}
