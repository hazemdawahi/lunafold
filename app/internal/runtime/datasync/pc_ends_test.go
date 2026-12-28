package datasync

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// What a PC says once a command has ended (data.md §5.2): all of its results, and nothing else.

// takes has a command do work, and waits until the router knows all of it.
func (k *pcPair) takes(work func()) {
	k.t.Helper()
	k.ran(work)
	k.want(k.pc, "")
}

func (k *pcPair) remove(d *device, rel string) {
	k.t.Helper()
	if err := os.Remove(d.path(rel)); err != nil {
		k.t.Fatal(err)
	}
}

// A command that moves a folder changes the time of the folder, and of no file in it.
func TestAFolderThatACommandMoves(t *testing.T) { movesFolders(t, os.Rename) }

func movesFolders(t *testing.T, move func(from, to string) error) {
	k := newPCPair(t)
	k.both("runs/exp1/model.pt", map[string]string{"runs/exp1/model.pt": noise(1, 2*mib)})
	k.both("runs", many("runs/exp1", 30))
	moves := func(from, to string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(k.pc.path(to)), 0o755), move(k.pc.path(from), k.pc.path(to))); err != nil {
			t.Fatal(err)
		}
	}
	both := func(what string, files map[string]string) {
		t.Helper()
		for _, d := range []*device{k.pc, k.mac} {
			k.until(what+", on "+d.name(), func() bool {
				for path, text := range files {
					if d.read(path) != text {
						return false
					}
				}
				return true
			})
		}
	}

	k.takes(func() { moves("runs/exp1", "models/exp1") })
	k.tells("move models", "move models/exp1/model.pt")
	both("in another folder", map[string]string{"models/exp1/model.pt": noise(1, 2*mib), "models/exp1/0007.txt": "example 7", "runs/exp1/model.pt": "", "runs/exp1/0007.txt": ""})

	k.takes(func() { moves("models/exp1", "models/exp2") })
	k.tells("move models/exp2/model.pt", "put models")
	k.bring("models", k.pc, k.mac)
	both("with another name", map[string]string{"models/exp2/model.pt": noise(1, 2*mib), "models/exp2/0007.txt": "example 7", "models/exp1/model.pt": "", "models/exp1/0007.txt": ""})

	k.takes(func() {
		moves("models/exp2", "models/old")
		k.pc.writeAt("models/exp2/model.pt", noise(2, 2*mib), time.Now())
	})
	k.tells("put models", "put models/exp2/model.pt", "put models/old/model.pt")
	k.bring("models/exp2/model.pt", k.pc, k.mac)
	k.bring("models/old/model.pt", k.pc, k.mac)
	both("the old one is kept", map[string]string{"models/exp2/model.pt": noise(2, 2*mib), "models/old/model.pt": noise(1, 2*mib)})
	if n := k.pc.reads["models/exp1/model.pt"] + k.pc.reads["models/exp2/model.pt"] + k.pc.reads["models/old/model.pt"]; n != 1 {
		t.Errorf("the PC read a model %d times, and only one is new", n)
	}
}

// What a command writes through a memory mapping moves no time on Windows, as numpy.memmap does it in a file that is there. No look
// sees it before something moves the time, and until then no version of another computer takes the place of it.
func TestAWriteThatMovesNoTime(t *testing.T) {
	writesUnseen(t, func(file, text string) (moved bool, err error) {
		before, err := os.Stat(file)
		if err != nil {
			return false, err
		}
		return false, errors.Join(os.WriteFile(file, []byte(text), 0o644), os.Chtimes(file, before.ModTime(), before.ModTime()))
	})
}

func writesUnseen(t *testing.T, write func(file, text string) (moved bool, err error)) {
	const name = "runs/embeddings.npy"
	k := newPCPair(t)
	k.both(name, map[string]string{name: noise(1, 2*mib)})
	writes := func(text string) {
		t.Helper()
		moved, err := false, error(nil)
		k.takes(func() { moved, err = write(k.pc.path(name), text) })
		if err != nil {
			t.Fatal(err)
		}
		if moved {
			k.tells("put " + name)
		} else {
			k.tells()
		}
	}
	writes(noise(2, 2*mib))
	k.takes(func() {
		if err := os.Chtimes(k.pc.path(name), time.Now(), time.Now()); err != nil {
			t.Fatal(err)
		}
	})
	k.tells("put " + name)
	k.bring(name, k.pc, k.mac)
	if k.mac.read(name) != noise(2, 2*mib) {
		t.Error("what the command wrote is not on the other computer")
	}

	writes(noise(3, 2*mib))
	k.mac.write(name, noise(4, 2*mib))
	k.knows(k.mac)
	k.bring(name, k.mac, k.pc)
	if all := slices.Collect(maps.Values(k.pc.texts())); k.pc.read(name) != noise(4, 2*mib) || !slices.Contains(all, noise(3, 2*mib)) {
		t.Errorf("the newer version, and what the command wrote, are not both among %d files", len(all))
	}
}

// What is gone in the first look after a command was deleted by it. What goes later the person removed, on this PC alone.
func TestWhatThePersonRemovesAfterACommand(t *testing.T) {
	k := newPCPair(t)
	for i, path := range []string{"runs/a.pt", "runs/b.pt", "runs/c.pt", "data/d.bin"} {
		k.both(path, map[string]string{path: noise(uint64(i), 2*mib)})
	}
	k.takes(func() { k.remove(k.pc, "runs/a.pt") })
	k.tells("delete runs/a.pt")

	k.remove(k.pc, "runs/b.pt")
	k.remove(k.pc, "data/d.bin")
	k.looks("runs/b.pt", "data")
	k.rests()
	k.looks()
	k.pc.end()
	k.pc.up()
	k.pc.online()
	k.want(k.pc, "")
	k.tells()
	k.job(JobWaits, time.Time{})
	k.want(k.pc, "")
	k.tells()
	for path, holds := range map[string]bool{"runs/b.pt": false, "data/d.bin": false, "runs/c.pt": true} {
		if k.holds(k.pc, path) != holds {
			t.Errorf("a start waits, and the router counts a copy of %s here: %v", path, !holds)
		}
	}

	k.takes(func() { k.remove(k.pc, "runs/c.pt") })
	k.tells("delete runs/c.pt")
	k.until("the other computer knows it", func() bool { return k.mac.read("runs/a.pt")+k.mac.read("runs/c.pt") == "" })
	if k.mac.read("runs/b.pt") != noise(1, 2*mib) || k.mac.read("data/d.bin") != noise(3, 2*mib) {
		t.Error("the other computer lost what the person removed on the PC")
	}
}

// A program can hold a result for a while after the command, as a virus scanner does. Until it is said, the answer to the job's
// proof has it with the time when it was written: before the end.
func TestAResultThatAProgramHolds(t *testing.T) {
	k := newPCPair(t)
	holds := func(paths ...string) { k.pc.mu.Lock(); defer k.pc.mu.Unlock(); k.pc.held = paths }
	holds("runs/held.pt")
	var ended int64
	k.ran(func() {
		k.pc.writeAt("runs/held.pt", noise(1, 2*mib), time.Now())
		k.pc.writeAt("runs/free.pt", noise(2, 2*mib), time.Now())
		time.Sleep(20 * time.Millisecond)
		ended = time.Now().UnixMilli()
	})
	for range 3 {
		names, files := k.pair.said(k.pc, "")
		if !slices.Equal(names, []string{"runs/held.pt"}) || files[0].ChangedAt > ended {
			t.Fatalf("not said yet: %+v, the end was at %d", files, ended)
		}
		k.rests()
	}
	k.tells("put runs/free.pt")
	holds()
	k.want(k.pc, "")
	k.tells("put runs/held.pt")
}

// The training has ended, and while the PC looks for its results the agent runs a short command there. What nobody may ask for in
// that moment is in no list of the look: nobody hears that all is said before it is.
func TestAShortCommandWhileThePCLooks(t *testing.T) {
	k := newPCPair(t)
	k.pc.end()
	var armed, short, ran atomic.Bool
	jobs := k.pc.jobs
	k.pc.jobs = func() []JobSpan {
		out := jobs()
		if len(out) > 0 && short.CompareAndSwap(true, false) { // it runs for one question
			ran.Store(true)
			out[0].State = JobRuns
		}
		return out
	}
	lfsync.TraceOpens(func(_, rel string) {
		if rel == "runs" && armed.CompareAndSwap(true, false) {
			short.Store(true)
		}
	})
	k.pc.up()
	k.pc.online()
	k.ran(func() {
		k.pc.writeAt("runs/a/new.pt", noise(1, 2*mib), time.Now())
		k.pc.writeAt("runs/b/new.pt", noise(2, 2*mib), time.Now())
		k.looks()
		armed.Store(true)
	})
	k.until("the PC can say it", func() bool {
		_, err := k.pc.loop.Said(t.Context(), spaceID, "")
		if err != nil && !contract.IsCode(err, contract.CodeUnavailable) {
			t.Error(err)
		}
		return err == nil
	})
	if k.tells("put runs/a/new.pt", "put runs/b/new.pt"); !ran.Load() {
		t.Error("the short command did not run")
	}
}

// The disk of a PC knows no executable bit. A file keeps the one that it came with, also when a command writes it anew.
func TestThePCKeepsTheExecutableBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("neither of the two computers of this test could have one there")
	}
	k := newPCPair(t)
	for i, path := range []string{"data/tool.bin", "runs/tool.bin"} {
		k.mac.write(path, noise(uint64(i), 2*mib))
		if err := os.Chmod(k.mac.path(path), 0o755); err != nil {
			t.Fatal(err)
		}
		k.knows(k.mac)
		k.bring(path, k.mac, k.pc)
		if err := os.Chmod(k.pc.path(path), 0o644); err != nil { // so Windows says it
			t.Fatal(err)
		}
	}
	k.told()
	k.job(JobWaits, time.Time{})
	k.rests()
	k.want(k.pc, "")
	k.tells()
	k.takes(func() { k.pc.writeAt("runs/tool.bin", noise(3, 2*mib), time.Now()) })
	k.tells("put runs/tool.bin")
	k.bring("runs/tool.bin", k.pc, k.mac)
	if st, err := os.Stat(k.mac.path("runs/tool.bin")); err != nil || st.Mode()&0o100 == 0 || k.mac.read("runs/tool.bin") != noise(3, 2*mib) {
		t.Errorf("the other computer has %v, %v", st, err)
	}
}
