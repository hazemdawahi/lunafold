package hosthelper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The three files hold the container's name, the contract's numbers and the host's rule (power.md §6.2), and the units
// name the files where the installer puts them.
func TestFile(t *testing.T) {
	for kind, lines := range map[string][]string{
		"script": {
			"name=lunafold-machine\n", "allow_poweroff=yes\n", "allow_restart=no\n",
			fmt.Sprintf(`[ "$age" -le %d ]`, contract.HostAnswerMs/1000-2),
			fmt.Sprintf("$((%d - 1)) \\\n    cpu_load ", contract.HostBusyLoadHundredths),
			fmt.Sprintf(`numbers "$use" %d gpu_use `, contract.HostBusyGpuPercent),
			fmt.Sprintf(`2> /dev/null)" %d gpu_use `, contract.HostBusyGpuPercent),
		},
		"path": {"PathExists=/var/lib/lunafold/lunafold-machine/control/request\n", "WantedBy=paths.target\n"},
		"service": {"ExecStart=/usr/local/sbin/lunafold-host-lunafold-machine\n", "StartLimitIntervalSec=0\n",
			fmt.Sprintf("TimeoutSec=%d\n", contract.HostAnswerMs/1000)},
	} {
		text, err := File(kind, "lunafold-machine", "yes", false)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range lines {
			if !strings.Contains(text, line) {
				t.Errorf("%s lacks %q", kind, line)
			}
		}
		if left := regexp.MustCompile(`@[A-Z_]+@`).FindString(text); left != "" {
			t.Errorf("%s: %s is not filled in", kind, left)
		}
	}
	for _, rule := range []string{"no", "yes", "wakes:enp5s0"} {
		if text, err := File("script", "box", rule, true); err != nil || strings.Count(text, "\nallow_poweroff=") != 1 || !strings.Contains(text, "\nallow_poweroff="+rule+"\nallow_restart=yes\n") {
			t.Errorf("the rule %s: %v", rule, err)
		}
	}
	// Even with both times cut to whole seconds, the helper gives up on a request before the runner does.
	if (maxAgeS+1)*1000 >= contract.HostAnswerMs || maxAgeS < 1 {
		t.Errorf("a request lives %d s, the runner waits %d ms", maxAgeS, contract.HostAnswerMs)
	}
}

func TestFileRefuses(t *testing.T) {
	for _, name := range []string{"", "-x", "_x", "a b", "a/b", "../a", "a.b", "a'b", `a"b`, "a$b", "a@b", "a%b", "A", "a\n", "a\nb", "é"} {
		if text, err := File("script", name, "yes", true); err == nil || text != "" {
			t.Errorf("the name %q was taken", name)
		}
	}
	for _, rule := range []string{"", "YES", "yes\n", "wakes", "wakes:", "wakes:a b", "wakes:$(id)", "wakes:-h", "wakes:eth0;id", "wakes:../x"} {
		if text, err := File("script", "box", rule, true); err == nil || text != "" {
			t.Errorf("the rule %q was taken", rule)
		}
	}
	if text, err := File("timer", "box", "yes", true); err == nil || text != "" {
		t.Error("an unknown piece was printed")
	}
}

// fakeHelper takes each request out of dir, as the script does, and writes what answer makes of its id; "" leaves it
// unanswered. stop ends it.
func fakeHelper(t *testing.T, dir string, answer func(id string) string) (stop func()) {
	t.Helper()
	line := regexp.MustCompile(`^(?:check|poweroff|restart) [0-9]+ ([A-Za-z0-9_-]{1,40}) (?:idle|any)\n$`)
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			taken := filepath.Join(dir, "..", "taken")
			if os.Rename(filepath.Join(dir, "request"), taken) == nil {
				raw, _ := os.ReadFile(taken)
				if m := line.FindSubmatch(raw); m == nil {
					t.Errorf("a request that is not whole: %q", raw)
				} else if text := answer(string(m[1])); text != "" {
					put(t, dir, text)
				}
			}
			select {
			case <-quit:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	return func() { close(quit); <-done }
}

// put moves an answer into dir, as the script does.
func put(t *testing.T, dir, text string) {
	fresh := filepath.Join(dir, "..", "fresh")
	if err := os.WriteFile(fresh, []byte(text), 0o600); err != nil {
		t.Error(err)
	} else if err := os.Rename(fresh, filepath.Join(dir, "result")); err != nil {
		t.Error(err)
	}
}

func controlFolder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "control")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func absent(t *testing.T, dir, name string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
		t.Errorf("the %s is still there: %v", name, err)
	}
}

// Only the answer to its own id counts, also when an older one lies there, and it is cleared away.
func TestAskTakesItsOwnAnswer(t *testing.T) {
	dir := controlFolder(t)
	synctest.Test(t, func(t *testing.T) {
		put(t, dir, "off an-older-request\n")
		stop := fakeHelper(t, dir, func(id string) string {
			put(t, dir, "idle another-request\n")
			time.Sleep(3 * time.Second)
			return "busy " + id + " login_session cpu_load\n"
		})
		defer stop()
		a, err := Ask(t.Context(), dir, "check", "idle")
		if err != nil || a.Word != "busy" || strings.Join(a.Reasons, " ") != "login_session cpu_load" {
			t.Errorf("answer %+v, %v", a, err)
		}
		absent(t, dir, "result")
	})
}

// No folder: Ask says so at once. A folder where nobody looks: it says so after hostAnswerMs. Whenever it gives up, it
// takes the request back, so nothing can act on it later. An answer that comes just in time still counts.
func TestAskWithoutAnAnswer(t *testing.T) {
	const wait = contract.HostAnswerMs * time.Millisecond
	dir := controlFolder(t)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		if _, err := Ask(t.Context(), filepath.Join(dir, "absent"), "check", "idle"); !errors.Is(err, ErrNoHelper) || time.Since(start) != 0 {
			t.Errorf("no folder: %v after %s", err, time.Since(start))
		}
		if _, err := Ask(t.Context(), dir, "poweroff", "any"); !errors.Is(err, ErrNoHelper) || time.Since(start) != wait {
			t.Errorf("nobody there: %v after %s", err, time.Since(start))
		}
		absent(t, dir, "request")

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := Ask(ctx, dir, "poweroff", "any"); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrNoHelper) {
			t.Errorf("a caller that gave up: %v", err)
		}
		absent(t, dir, "request")

		stop := fakeHelper(t, dir, func(id string) string {
			time.Sleep(wait - 5*time.Millisecond)
			return "off " + id + "\n"
		})
		defer stop()
		if a, err := Ask(t.Context(), dir, "poweroff", "any"); err != nil || a.Word != "off" || len(a.Reasons) != 0 {
			t.Errorf("an answer just in time: %+v, %v", a, err)
		}
	})
}

// A Stop that is taken back when the helper has the request already: the host may be going down, so Ask waits for the
// answer all the same, and says that there was none only after hostAnswerMs.
func TestAskGivenUpTooLate(t *testing.T) {
	dir := controlFolder(t)
	synctest.Test(t, func(t *testing.T) {
		for want, wait := range map[string]time.Duration{"off": 2 * time.Second, "": contract.HostAnswerMs * time.Millisecond} {
			ctx, cancel := context.WithCancel(t.Context())
			stop := fakeHelper(t, dir, func(id string) string {
				cancel()
				time.Sleep(2 * time.Second)
				if want == "" {
					return ""
				}
				return want + " " + id + "\n"
			})
			start := time.Now()
			a, err := Ask(ctx, dir, "poweroff", "any")
			took := time.Since(start) // the helper and Ask look for the other's file every few milliseconds
			if a.Word != want || (want == "") != errors.Is(err, ErrNoHelper) || took < wait || took > wait+100*time.Millisecond {
				t.Errorf("answer %+v, %v after %s; want %q after %s", a, err, took, want, wait)
			}
			stop()
		}
	})
}

// Two parts of the runner that ask at once wait for each other, so no request replaces another. One that gives up while
// it waits has asked nothing.
func TestAskOneAtATime(t *testing.T) {
	dir := controlFolder(t)
	seen := 0
	stop := fakeHelper(t, dir, func(id string) string { seen++; return "idle " + id + "\n" })
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if a, err := Ask(t.Context(), dir, "check", "idle"); err != nil || a.Word != "idle" {
				t.Errorf("answer %+v, %v", a, err)
			}
		})
	}
	wg.Wait()
	stop()
	if seen != 8 {
		t.Errorf("the helper saw %d requests, want 8", seen)
	}

	asking <- struct{}{}
	defer func() { <-asking }()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Ask(ctx, dir, "check", "idle"); !errors.Is(err, context.Canceled) {
		t.Errorf("a caller that gave up while it waited: %v", err)
	}
	absent(t, dir, "request")
}
