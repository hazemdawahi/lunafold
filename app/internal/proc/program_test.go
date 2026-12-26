package proc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// Many programs are written and run at once, while others start all the time: each one runs.
func TestAWrittenProgramRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a script needs a program that runs it there")
	}
	dir := t.TempDir()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var others, writers sync.WaitGroup
	for range 4 {
		others.Go(func() {
			for ctx.Err() == nil {
				_ = exec.Command("true").Run()
			}
		})
	}
	for w := range 4 {
		writers.Go(func() {
			for i := range 60 {
				file := filepath.Join(dir, fmt.Sprintf("%d-%d", w, i))
				if err := WriteProgram(func() error { return os.WriteFile(file, []byte("#!/bin/sh\nexit 0\n"), 0o700) }); err != nil {
					t.Error(err)
				}
				if out, err := exec.Command(file).CombinedOutput(); err != nil {
					t.Errorf("%v %s", err, out)
				}
			}
		})
	}
	writers.Wait()
	stop()
	others.Wait()
}
