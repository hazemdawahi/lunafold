//go:build unix

package keephere

import (
	"io/fs"
	"os"
	"syscall"
)

// giveTo gives a file of the mark to the owner of the folder dir when Lunafold runs as root, as on a server: his programs copy
// that folder, build from it and delete it.
func giveTo(in *os.Root, name string, dir fs.FileInfo) error {
	st, ok := dir.Sys().(*syscall.Stat_t)
	if !ok || os.Geteuid() != 0 {
		return nil
	}
	return in.Lchown(name, int(st.Uid), int(st.Gid))
}
