//go:build darwin || linux

package sync

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"
)

func zzDisks(t *testing.T) {
	real := diskFree
	diskFree = func(l *localFS) (int64, error) {
		if free, ok := stormDisks.Load(l.root); ok && free.(*atomic.Int64).Load() >= 0 {
			return free.(*atomic.Int64).Load(), nil
		}
		return real(l)
	}
	t.Cleanup(func() { diskFree = real })
}

var zzStep = regexp.MustCompile(`^\s*\d+ (Ada|Bob|srv) (.{8,}?) ("(?:[^"\\]|\\.)*") ("(?:[^"\\]|\\.)*") #(\d+)`)

func TestZZKept(t *testing.T) {
	files, _ := filepath.Glob(os.Getenv("KEPT"))
	times, _ := strconv.Atoi(os.Getenv("TIMES"))
	if len(files) == 0 {
		t.Skip()
	}
	zzDisks(t)
	sem := make(chan struct{}, 6)
	var wg gosync.WaitGroup
	var reds atomic.Int64
	for _, f := range files {
		data, _ := os.ReadFile(f)
		seed, _ := strconv.ParseUint(regexp.MustCompile(`LUNAFOLD_TEST_SEED=(\d+)`).FindStringSubmatch(string(data))[1], 10, 64)
		var steps []act
		for _, line := range strings.Split(string(data), "\n") {
			if m := zzStep.FindStringSubmatch(line); m != nil {
				a := act{who: map[string]int{"Ada": 0, "Bob": 1, "srv": 2}[m[1]], what: strings.TrimSpace(m[2])}
				a.a, _ = strconv.Unquote(m[3])
				a.b, _ = strconv.Unquote(m[4])
				a.n, _ = strconv.Atoi(m[5])
				steps = append(steps, a)
			}
		}
		if len(steps) == 0 {
			t.Fatal(f)
		}
		for range times {
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if w := serverStorm(t, seed, stormHow{whole: true}, steps); len(w.wrong) > 0 {
					reds.Add(1)
					fmt.Printf("KEPT RED %s %d: %s\n", filepath.Base(f), seed, strings.Join(w.wrong, " | "))
					if zzPrint != nil {
						zzPrint(w)
					}
				}
			}()
		}
	}
	wg.Wait()
	fmt.Printf("RESULT kept: %d stories x %d, %d runs red\n", len(files), times, reds.Load())
}

func TestZZSeeds(t *testing.T) {
	list := strings.Fields(os.Getenv("SEEDS"))
	times, _ := strconv.Atoi(os.Getenv("TIMES"))
	if len(list) == 0 {
		t.Skip()
	}
	zzDisks(t)
	var wg gosync.WaitGroup
	for _, x := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			seed, _ := strconv.ParseUint(x, 10, 64)
			for range times {
				w := serverStorm(t, seed, stormHow{whole: true}, nil)
				fmt.Printf("SEED %d: %d wrong %s\n", seed, len(w.wrong), strings.Join(w.wrong, " | "))
			}
		}()
	}
	wg.Wait()
}

// Many seeds; every red one is printed, the first few with their shortest steps.
func TestZZRandom(t *testing.T) {
	first, err := strconv.ParseUint(os.Getenv("FIRST"), 10, 64)
	if err != nil {
		t.Skip()
	}
	long, _ := time.ParseDuration(os.Getenv("LONG"))
	show, _ := strconv.Atoi(os.Getenv("SHOW"))
	zzDisks(t)
	end := time.Now().Add(long)
	var next, done, red atomic.Int64
	var wg gosync.WaitGroup
	for worker := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(end) {
				seed := first + uint64(next.Add(1)-1)
				w := serverStorm(t, seed, stormHow{whole: true, computer: worker == 3}, nil)
				done.Add(1)
				if len(w.wrong) == 0 {
					continue
				}
				n := red.Add(1)
				out := fmt.Sprintf("RED %d %+v: %s\n", seed, w.how, strings.Join(w.wrong, " | "))
				if int(n) <= show {
					steps, wrong := shortest(t, seed, w)
					out += fmt.Sprintf("SHORT %d: %s\n%s", seed, strings.Join(wrong, " | "), stepList(steps))
				}
				fmt.Print(out)
			}
		}()
	}
	wg.Wait()
	fmt.Printf("RESULT random from %d: %d stories, %d red\n", first, done.Load(), red.Load())
}

// zzPrint says how a red story went, when the log is built in.
var zzPrint func(w *world)
