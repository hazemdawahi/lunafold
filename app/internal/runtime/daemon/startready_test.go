//go:build darwin || linux

package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// jobs.md §13.4 and §13.7: a command that another computer starts in a project waits for its install, which comes first then,
// and finds the programs that Lunafold made ready for it.
func TestAStartOnAComputerThatGetsProjectsReady(t *testing.T) {
	w := newReadyWorld(t)
	w.project("blog", 1, shop(""))
	w.project("shop", 24*(contract.ComputerProjectDays+1), shop("")) // nobody used it for long
	w.project("words", 1, map[string]string{"notes.txt": "x"})
	w.proof("blog")
	w.proof("shop")
	w.hook(`echo x > "$W/begun"; until [ -e "$W/go" ]; do sleep 0.05; done`)
	d, _, _ := w.run(nil)
	o := d.forStarts()
	w.soon(w.begun)
	if err := o.Installed(t.Context(), w.spaceID, "words"); err != nil {
		t.Errorf("a project without packages: %v", err)
	}
	soon, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := o.Installed(soon, w.spaceID, "blog"); !errors.Is(err, context.DeadlineExceeded) || w.has("blog/node_modules") {
		t.Errorf("during an install: %v", err)
	}
	w.change(func() { w.projects[1].Here-- }) // a file that is newer than the start is on its way
	done := make(chan error, 1)
	go func() { done <- o.Installed(t.Context(), w.spaceID, "shop/web") }()
	w.soon(func() bool {
		d.ready.mu.Lock()
		defer d.ready.mu.Unlock()
		return len(d.ready.seen) == 2 && d.ready.seen[0].path == "shop"
	})
	select {
	case err := <-done:
		t.Fatalf("it did not wait for the lane: %v", err)
	default:
	}
	w.m.File(filepath.Join(w.m.Dir, "go"), 0o644, "")
	if err := <-done; err != nil || !w.has("shop/node_modules/odd") || w.has("words/node_modules") {
		t.Errorf("after its install: %v, %s", err, w.memory())
	}
	if order := w.installs(); !slices.Equal(order, []string{"blog", "shop"}) {
		t.Errorf("order %q", order)
	}

	w.file("shop/.venv/pyvenv.cfg", "x")
	w.m.File(w.folder("shop/.venv/bin/python"), 0o755, "#!/bin/sh\n")
	dirs := o.Tools(w.folder("shop/web"))
	if len(dirs) != 2 || !strings.HasSuffix(dirs[0], "/shop/.venv/bin") || !strings.HasPrefix(dirs[1], w.paths.Root) || !isThere(filepath.Join(dirs[1], "node")) {
		t.Errorf("programs of shop: %q", dirs)
	}
	w.setting(false)
	if dirs := o.Tools(w.folder("shop/web")); len(dirs) != 1 || !strings.HasSuffix(dirs[0], "/shop/.venv/bin") {
		t.Errorf("switched off, programs of shop: %q", dirs)
	}
	if dirs := o.Tools(w.folder("words")); len(dirs) != 0 {
		t.Errorf("programs of words: %q", dirs)
	}
	if err := os.RemoveAll(w.folder("shop/node_modules")); err != nil {
		t.Fatal(err)
	}
	if err := o.Installed(t.Context(), w.spaceID, "shop"); err != nil {
		t.Errorf("switched off: %v", err)
	}
}

// Without the network no install begins, and a command that waits here already does not wait for one.
func TestAStartWithoutTheNetwork(t *testing.T) {
	w := newReadyWorld(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	w.hook(`echo x > "$W/begun"; sleep 60`)
	d, _, _ := w.run(nil)
	w.soon(w.begun)
	if !d.ready.installsFor(w.spaceID, "shop") {
		t.Fatal("an install that runs")
	}
	w.setting(false)
	d.ready.wake()
	w.soon(func() bool {
		d.ready.mu.Lock()
		defer d.ready.mu.Unlock()
		return d.ready.making == ""
	})
	w.setting(true)
	if d.Node.Engine.Sleep(contract.ContinuationSleep, "system_sleep", time.Second); d.ready.installsFor(w.spaceID, "shop") {
		t.Error("it waits for an install that cannot begin")
	}
}

// Who looks after a computer, by the same answer as for values.
func TestWhetherAComputerIsSomebodyElses(t *testing.T) {
	d := &Daemon{}
	if d.forStarts().Apart != nil {
		t.Error("nobody can tell, and it is asked")
	}
	for says, want := range map[contract.ValuesApart]bool{"": false, contract.ValuesManaged: true, contract.ValuesShared: true} {
		d.opts.Apart = func(context.Context) contract.ValuesApart { return says }
		if got := d.forStarts().Apart(t.Context()); got != want {
			t.Errorf("%q: %v", says, got)
		}
	}
}
