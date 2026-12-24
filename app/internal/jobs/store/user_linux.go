package store

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// become makes this process, which root has started, one of the user o for good, in no other group. The system then lets no
// other program of that user look into its memory, its environment or its open files, where the runner's secrets are
// (proc(5), PR_SET_DUMPABLE of prctl(2)). A program that was started as that user would be open to all of them.
func become(o contract.FileOwner) error {
	return errors.Join(syscall.Setgroups(nil), syscall.Setresgid(o.GID, o.GID, o.GID), syscall.Setresuid(o.UID, o.UID, o.UID),
		unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0)) // the system does it too, unless fs.suid_dumpable is 1
}
