package homebrew

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type sized struct {
	at    time.Time
	bytes int64
}

var sizes sync.Map // of sized, by path

// size is what the files at the paths take, in whole megabytes. It counts a folder again only when its own time changed: a
// version of a tool stays as it was installed.
func size(ctx context.Context, paths ...string) *int64 {
	var all int64
	for _, path := range paths {
		st, err := os.Stat(path)
		if err != nil {
			continue
		}
		if old, ok := sizes.Load(path); ok && old.(sized).at.Equal(st.ModTime()) {
			all += old.(sized).bytes
			continue
		}
		var one int64
		_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if in, err := d.Info(); err == nil {
					one += in.Size()
				}
			}
			return ctx.Err() // what cannot be read is not counted
		})
		if ctx.Err() != nil {
			return nil
		}
		sizes.Store(path, sized{st.ModTime(), one})
		all += one
	}
	const megabyte = 1_000_000
	all = (all + megabyte - 1) / megabyte * megabyte
	return &all
}

// folders are the names of the folders in dir, sorted, without links and hidden ones.
func folders(dir string) (names []string) {
	list, _ := os.ReadDir(dir)
	for _, e := range list {
		if e.IsDir() && e.Name()[0] != '.' {
			names = append(names, e.Name())
		}
	}
	return names
}

func isFolder(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}
