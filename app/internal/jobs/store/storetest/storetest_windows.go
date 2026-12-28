package storetest

import (
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

// stops gives the end of a job that somebody stops: here a keeper looks for that itself.
func stops(dir, id string) <-chan contract.JobEnd {
	ends := make(chan contract.JobEnd)
	go func() {
		for ; ; time.Sleep(50 * time.Millisecond) {
			f, err := jobs.Open(dir, id)
			if err != nil { // it has no name yet
				continue
			}
			s := f.StopAsked()
			f.Close()
			if s != nil {
				code := int64(1)
				ends <- contract.JobEnd{ExitCode: &code, StoppedBy: s.By}
				return
			}
		}
	}()
	return ends
}
