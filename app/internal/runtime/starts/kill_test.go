//go:build !windows

package starts

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/keeper"
)

// deviceEnv is the folder of a world for a device in a process of its own, and killEnv where it kills itself: "data 1" is the
// first time that it comes to the step data.
const (
	deviceEnv = "STARTS_DEVICE"
	killEnv   = "STARTS_KILL_AT"
	// resultsEnv has the start name its results, and the device waits until they went.
	resultsEnv = "STARTS_RESULTS"
)

const theStart = "job_01m9zkt2v4c8w6n1x5r9d3f7hb"

// inProcess is testing.TB for a world in the process of a device.
type inProcess struct{ testing.TB }

func (inProcess) Helper()        {}
func (inProcess) Fatal(a ...any) { fmt.Println("fatal:", a); os.Exit(3) }

// device asks its starts for one start, as the caller does again after a cut line, and says what became of it.
func device() bool {
	if os.Getenv(deviceEnv) == "" {
		return false
	}
	w := worldIn(inProcess{}, os.Getenv(deviceEnv))
	seen, kill := map[string]int{}, os.Getenv(killEnv)
	w.o.At = func(_, step string) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if seen[step]++; fmt.Sprint(step, " ", seen[step]) == kill {
			fmt.Println("killed at", kill)
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
	}
	if os.Getenv(resultsEnv) != "" {
		w.send = func([]string, contract.ResultsEnd) (contract.SentResults, error) {
			return contract.SentResults{Named: []string{"search-model/outputs/"}, Files: 1, Bytes: 4, Seq: 11}, nil
		}
	}
	w.begin()
	m := w.msg()
	m.JobID = theStart
	if os.Getenv(resultsEnv) != "" {
		m.Results = []string{"search-model/outputs"}
	}
	r, err := w.handle(m)
	if err != nil {
		inProcess{}.Fatal(err)
	}
	for r.State == contract.JobStartWaits {
		time.Sleep(20 * time.Millisecond)
		r, _ = w.handle(m)
	}
	end := w.note(theStart)
	for os.Getenv(resultsEnv) != "" && end.EndSeq == 0 {
		time.Sleep(20 * time.Millisecond)
		end = w.note(theStart)
	}
	b, _ := json.Marshal(map[string]any{"state": r.State, "why": end.Why, "commandKept": end.Command != ""})
	fmt.Println(string(b))
	w.end()
	return true
}

func beganHere() bool { return false }

// noNoteIsWritten keeps the note of a start as it is until writes is called.
func noNoteIsWritten(w *world, _ string) (writes func()) {
	must(w.t, os.Chmod(w.notes, 0o500))
	return func() { must(w.t, os.Chmod(w.notes, 0o700)) }
}

// aLine is a command that writes its line, and beginsAt a lunafold-sh that writes one and says that a command began.
const aLine = `echo ran >> "$STARTS"`

const moves = "echo 1 > result.txt; mv moved.txt new.txt"

func beginsAt(ctx context.Context, log string) *exec.Cmd {
	return exec.CommandContext(ctx, "/bin/sh", "-c", "cat > /dev/null; echo x >> \"$0\"; echo "+keeper.Began, log)
}

// A device that is killed at any step, and asked again with the same id, starts the command once, or never and does not say that
// it runs. Only "unknown" may stand for a command that ran.
func TestKilledAtEachStep(t *testing.T) {
	places := []string{files + " 1", env + " 1", setup + " 1", data + " 1", "last 1", launching + " 1", started + " 1"}
	const notes = 10
	for n := range notes {
		places = append(places, fmt.Sprint("noted ", n+1))
	}
	var written atomic.Int64
	t.Run("kills", func(t *testing.T) {
		for _, place := range places {
			t.Run(place, func(t *testing.T) {
				t.Parallel()
				w := newWorld(t)
				defer w.cleanJobs()
				run := func(env ...string) string {
					c := exec.Command(os.Args[0])
					c.Env = append(append(os.Environ(), deviceEnv+"="+w.root, "GORACE=atexit_sleep_ms=0"), env...)
					b, _ := c.CombinedOutput()
					return strings.TrimSpace(string(b))
				}
				first := run(killEnv + "=" + place)
				noted := strings.HasPrefix(place, "noted ")
				if killed := first == "killed at "+place; killed && noted {
					written.Add(1)
				} else if !killed && !noted {
					t.Errorf("nothing was killed: %s", first)
				}
				last := run()
				var end struct {
					State       contract.JobStartState
					Why         string
					CommandKept bool
				}
				if err := json.Unmarshal([]byte(last), &end); err != nil {
					t.Fatalf("the second one says %q (the first: %q)", last, first)
				}
				b, _ := os.ReadFile(w.log)
				lines := strings.Count(string(b), "\n")
				for i := 0; i < 100 && end.State == contract.JobStartRuns && lines == 0; i++ { // it began, and writes its line in a moment
					time.Sleep(20 * time.Millisecond)
					b, _ = os.ReadFile(w.log)
					lines = strings.Count(string(b), "\n")
				}
				switch {
				case lines > 1:
					t.Errorf("%s: the command ran %d times", first, lines)
				case end.State == contract.JobStartRuns && lines != 1:
					t.Errorf("%s: it says that it runs, and nothing ran", first)
				case end.State != contract.JobStartRuns && lines != 0 && end.Why != unknown:
					t.Errorf("%s: it ran, and the answer is %s", first, last)
				case end.CommandKept:
					t.Errorf("%s: the note keeps the command", first)
				}
			})
		}
	})
	if n := written.Load(); n < 5 || n == notes { // the yes, some of the steps, launching and started
		t.Errorf("%d kills after a write of the note: change the number of places", n)
	}
}
