//go:build !windows

package secrets

import (
	"fmt"
	"os"
	"syscall"
)

const keychainName = "the Keychain"

// checkPrivate refuses dir and file unless each is the owner's, not a link, and opens for no one
// else.
func checkPrivate(dir, file string) error {
	for _, p := range []string{dir, file} {
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		why, rights := "", false
		sys, _ := st.Sys().(*syscall.Stat_t)
		switch {
		case st.Mode()&os.ModeSymlink != 0:
			why = "is a symbolic link"
		case (p == dir) != st.IsDir() || p == file && !st.Mode().IsRegular():
			why = "is not a regular file and folder"
		case sys == nil || int(sys.Uid) != os.Getuid():
			why = "belongs to another user"
		case st.Mode().Perm()&0o077 != 0:
			why, rights = fmt.Sprintf("can be opened by other users (mode %04o)", st.Mode().Perm()), true
		}
		if why != "" {
			return &ExposedError{Path: p, Why: why, Rights: rights}
		}
	}
	return nil
}
