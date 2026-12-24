package node

import (
	"os"
	"strings"
)

// kernelBootID is the random UUID that the kernel made once at this boot (random(4)).
func kernelBootID() string {
	id, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(id))
}
