//go:build !windows

package inuse

import "path/filepath"

func realPath(root string) (string, error) { return filepath.EvalSymlinks(root) }
