//go:build !windows

package main

import (
	"errors"
	"io"
	"os/exec"

	"github.com/creack/pty"
)

func terminal(argv []string, in io.Reader, out io.Writer) (int, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return 0, err
	}
	go func() {
		_, _ = io.Copy(f, in)
		_ = f.Close()
	}()
	_, _ = io.Copy(out, f) // ends with the program, or with the window
	var ended *exec.ExitError
	if err := cmd.Wait(); err != nil && !errors.As(err, &ended) {
		return 0, err
	}
	return cmd.ProcessState.ExitCode(), nil
}
