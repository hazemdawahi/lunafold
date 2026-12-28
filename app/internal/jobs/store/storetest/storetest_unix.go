//go:build !windows

package storetest

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

// stops gives the end of a job that somebody stops.
func stops(_, _ string) <-chan contract.JobEnd {
	signals, ends := make(chan os.Signal, 1), make(chan contract.JobEnd)
	for s := range jobs.StopSignals {
		signal.Notify(signals, s)
	}
	go func() {
		s := <-signals
		n, code := int64(syscall.SIGTERM), int64(128+syscall.SIGTERM)
		ends <- contract.JobEnd{Signal: &n, ExitCode: &code, StoppedBy: jobs.StopSignals[s]}
	}()
	return ends
}
