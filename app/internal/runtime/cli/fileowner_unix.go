//go:build !windows

package cli

import (
	"os"
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ownerOf is who owns a file that is not root's; nil for one of root's.
func ownerOf(st os.FileInfo) *contract.FileOwner {
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && sys.Uid != 0 {
		return &contract.FileOwner{UID: int(sys.Uid), GID: int(sys.Gid)}
	}
	return nil
}
