package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The clock of the lane e2e/lanes/clock.test.ts. No release has it: the lane adds this file to the program with
// `go build -overlay`. The device's clock is the computer's, moved by the milliseconds in the file clock-offset-ms of
// its home folder, which is read at every look. As when somebody sets a clock, only the wall time moves; the
// monotonic reading, which durations use, stays. A program that is started without a home, as the helper of a server's
// jobs is, keeps the computer's clock: the lane starts commands only while the two are the same.
func init() {
	now := time.Now()
	if m := moved(now, time.Hour); m.Sub(now) != 0 || m.Round(0).Sub(now.Round(0)) != time.Hour {
		panic("clock lane: this Go keeps a time in another way; moved needs a change")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	contract.SystemClock = &movedClock{Clock: contract.SystemClock, file: filepath.Join(home, "clock-offset-ms")}
}

type movedClock struct {
	contract.Clock
	file string
	last atomic.Int64
}

func (c *movedClock) Now() time.Time {
	b, err := os.ReadFile(c.file)
	if err != nil {
		return time.Now()
	}
	ms, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		ms = c.last.Load() // read while it was being written
	}
	if c.last.Swap(ms) != ms {
		fmt.Fprintf(os.Stderr, `{"level":"INFO","msg":"clock lane: the clock moved","offsetMs":%d}`+"\n", ms)
	}
	return moved(time.Now(), time.Duration(ms)*time.Millisecond)
}

// moved is t with its wall time moved by d and its monotonic reading as it was.
func moved(t time.Time, d time.Duration) time.Time {
	type parts struct { // the fields of time.Time
		wall uint64
		ext  int64
		loc  *time.Location
	}
	u := t.Add(d)
	(*parts)(unsafe.Pointer(&u)).ext = (*parts)(unsafe.Pointer(&t)).ext
	return u
}
