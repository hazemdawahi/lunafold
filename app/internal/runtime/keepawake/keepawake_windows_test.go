package keepawake

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/windows"
)

// power says where the power comes from in the place of Windows: a server in a data centre knows nothing of a battery.
func power(t *testing.T) (set func(mains bool)) {
	t.Helper()
	var line atomic.Int32
	set = func(mains bool) {
		line.Store(0)
		if mains {
			line.Store(255) // a PC without a battery can say that it does not know
		}
	}
	set(true)
	acLine = func() byte { return byte(line.Load()) }
	t.Cleanup(func() { acLine = askLine })
	return set
}

// holders is the power request that this process has now.
func holders(*testing.T) []string {
	mu.Lock()
	defer mu.Unlock()
	if last == nil || last.h == 0 {
		return nil
	}
	return []string{fmt.Sprint(last.h)}
}

// kill ends what holds as a sleep does after which Windows gives no new request.
func kill(*testing.T) {
	asked(func() (windows.Handle, error) { return 0, errors.New("not now") })
	Woke()
	asked(askRequest)
}

func without(t *testing.T) {
	asked(func() (windows.Handle, error) { return 0, errors.New("not here") })
	t.Cleanup(func() { asked(askRequest) })
}

func asked(how func() (windows.Handle, error)) {
	mu.Lock()
	defer mu.Unlock()
	ask = how
}

// Windows ends a request when a person puts the PC to sleep. After the wake there is another one, and the last user ends it.
func TestWindowsAsksAgainAfterAWake(t *testing.T) {
	power(t)
	Woke() // nothing holds
	if got := holders(t); len(got) != 0 {
		t.Fatalf("a wake holds: %v", got)
	}
	end, over := hold(t)
	waitFor(t, "the request", func() bool { return len(holders(t)) == 1 })
	for range 2 {
		was := holders(t)
		Woke()
		if is := holders(t); len(is) != 1 || is[0] == was[0] || !Holds(t.Context()) {
			t.Fatalf("after the wake %v, before it %v", is, was)
		}
	}
	end()
	<-over
	if left := holders(t); len(left) != 0 {
		t.Fatalf("%v still holds", left)
	}
}

// Windows itself names the request, with the reason. Only an administrator may ask.
func TestWindowsNamesTheRequest(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	named := func() bool {
		t.Helper()
		out, err := exec.Command(filepath.Join(system, "powercfg.exe"), "/requests").CombinedOutput()
		if err != nil {
			t.Skipf("powercfg does not say it: %v %s", err, out)
		}
		return strings.Contains(string(out), reason)
	}
	if named() {
		t.Fatal("it is named before anything holds")
	}
	power(t)
	end, over := hold(t)
	waitFor(t, "the request", func() bool { return len(holders(t)) == 1 })
	if !named() {
		t.Error("powercfg does not name the request")
	}
	Woke()
	if !named() {
		t.Error("powercfg does not name the request after a wake")
	}
	end()
	<-over
	if named() {
		t.Error("powercfg names it still")
	}
}

func TestWindowsSaysWhereThePowerComesFrom(t *testing.T) {
	if line := askLine(); line != 0 && line != 1 && line != 255 {
		t.Errorf("Windows says %d", line)
	}
}
