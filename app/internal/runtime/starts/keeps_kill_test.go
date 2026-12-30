//go:build !windows

package starts

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// keepsEnv is the folder of a world for a device whose command keeps its files.
const keepsEnv = "STARTS_KEEPS"

// readsTwice reads the two files when it begins, and once more when the file go is there.
const readsTwice = `cat a.txt b.txt >> "$STARTS"; while [ ! -e "$STARTS.go" ]; do sleep 0.02; done; cat a.txt b.txt >> "$STARTS"; echo >> "$STARTS"`

func both(text string) map[string]string {
	return map[string]string{"search-model/a.txt": text, "search-model/b.txt": text}
}

// keepsDevice runs the command. Once it reads, another computer changes both files in one commit, and the command goes on when some
// rounds went by. The device is ready when the start is over and it has what the hub has.
func keepsDevice() bool {
	if os.Getenv(keepsEnv) == "" {
		return false
	}
	w := worldIn(inProcess{}, os.Getenv(keepsEnv))
	p, kill, seen := w.plays(), os.Getenv(killEnv), map[string]int{}
	at := func(step string) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if seen[step]++; fmt.Sprint(step, " ", seen[step]) == kill {
			fmt.Println("killed at", kill)
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
	}
	w.o.At, p.half = func(_, step string) { at(step) }, func() { at("half") }
	w.begin()
	m := w.msg()
	m.JobID, m.Command = theStart, readsTwice
	if _, err := w.s.Handle(context.Background(), m); err != nil {
		inProcess{}.Fatal(err)
	}
	for end, rounds := time.Now().Add(time.Minute), 0; ; time.Sleep(20 * time.Millisecond) {
		p.aRound()
		read, _ := os.ReadFile(w.log)
		n, newest := w.note(theStart), p.newest()["search-model/a.txt"]
		switch {
		case time.Now().After(end):
			inProcess{}.Fatal("not over after a minute", n.State, n.Text, n.EndSeq, string(read))
		case len(read) > 0 && newest != "2":
			p.elsewhere(both("2"))
		case len(read) == 2 && n.State == started:
			if rounds++; rounds == 5 {
				at("waited")
				must(w.t, os.WriteFile(w.log+".go", nil, 0o600))
			}
		case (n.State == ended || n.EndSeq != 0) && p.has("search-model/a.txt") == newest && p.has("search-model/b.txt") == newest:
			b, _ := json.Marshal(map[string]any{"state": n.State, "why": n.Why, "held": len(w.s.Held(space)), "newest": newest})
			fmt.Println(string(b))
			w.end()
			return true
		}
	}
}

// A device that is killed at any point, from the moment in which it asks the file sync to keep the files to the end of the round
// that lets the changes in: the command read both files as they were when it began, whole ones, and at the end the device has what
// the others have.
func TestKilledWhileACommandKeepsItsFiles(t *testing.T) {
	places := []string{"half 1", "half 2", "hold 1", "held 1", launching + " 1", started + " 1", "waited 1", "half 3", "half 4"}
	for n := range 9 {
		places = append(places, fmt.Sprint("noted ", n+1))
	}
	for _, place := range places {
		t.Run(place, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			defer w.cleanJobs()
			w.plays().elsewhere(both("1"))
			run := func(env ...string) string {
				c := exec.Command(os.Args[0])
				c.Env = append(append(os.Environ(), keepsEnv+"="+w.root, "GORACE=atexit_sleep_ms=0"), env...)
				b, _ := c.CombinedOutput()
				return strings.TrimSpace(string(b))
			}
			first := run(killEnv + "=" + place)
			if first != "killed at "+place && !strings.HasPrefix(place, "noted ") {
				t.Errorf("nothing was killed: %s", first)
			}
			last := run()
			var end struct {
				State, Why, Newest string
				Held               int
			}
			if err := json.Unmarshal([]byte(last), &end); err != nil {
				t.Fatalf("the second one says %q (the first: %q)", last, first)
			}
			b, _ := os.ReadFile(w.log)
			switch read := string(b); {
			case read == "" && end.State == ended && end.Why == unknown: // it was cut off before it began
			case read != "1111\n" || end.State != started || end.Newest != "2":
				t.Errorf("the command read %q, and the device says %s", read, last)
			}
			for _, name := range []string{"a.txt", "b.txt"} {
				if b, _ := os.ReadFile(filepath.Join(w.space, "search-model", name)); string(b) != end.Newest {
					t.Errorf("%s has %q at the end, the others have %q", name, b, end.Newest)
				}
			}
			if end.Held != 0 {
				t.Error("the folder stands still for ever")
			}
		})
	}
}
