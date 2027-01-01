//go:build !windows

package yes

import "errors"

func systemProgram(string) (string, error) { return "", errors.ErrUnsupported }
