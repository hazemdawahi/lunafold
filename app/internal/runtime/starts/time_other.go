//go:build !darwin && !linux

package starts

import "os"

// timesOf are when a file was written; this system does not say when the disk last changed it.
func timesOf(path string) (written, changed int64, err error) {
	st, err := os.Lstat(path)
	if err != nil {
		return 0, 0, err
	}
	at := st.ModTime().UnixMilli()
	return at, at, nil
}
