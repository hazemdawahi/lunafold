package main

import (
	"errors"
	"io"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

func terminal(argv []string, in io.Reader, out io.Writer) (int, error) {
	dir, err := os.Getwd()
	if err != nil {
		return 0, err
	}
	con, err := proc.StartConsole(argv, dir, os.Environ(), cols, rows)
	if err != nil {
		return 0, err
	}
	go func() {
		_, _ = io.Copy(con, in)
		_ = con.Close()
	}()
	read := make(chan struct{})
	go func() {
		_, _ = io.Copy(out, con)
		close(read)
	}()
	code, err := con.Wait()
	if !errors.Is(err, proc.ErrStillOpen) { // else nothing may ever end it
		<-read
	}
	return code, err
}
