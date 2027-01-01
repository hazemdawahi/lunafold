package yes

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// systemProgram is the full path of a program of Windows itself. The system says where, no variable.
func systemProgram(name string) (string, error) {
	dir, err := windows.GetSystemDirectory()
	return filepath.Join(dir, name), err
}
