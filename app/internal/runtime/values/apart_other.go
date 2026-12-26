//go:build !darwin && !windows

package values

import (
	"context"
	"os"
)

func managed(context.Context) bool { return false }

func shared(context.Context) bool {
	group, _ := os.ReadFile("/etc/group")
	passwd, _ := os.ReadFile("/etc/passwd")
	return linuxAdmins(string(group), string(passwd), os.Getuid())
}
