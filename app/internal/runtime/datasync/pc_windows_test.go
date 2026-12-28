package datasync

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// saves is a program that saves a file of 5 MiB ten times a second for two minutes, each time by putting a new one in its place.
// It counts the saves that Windows refused.
func saves(t *testing.T, file string) (all, refused int) {
	b := []byte(noise(1, 5*mib))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Error(err)
		return 0, 0
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); <-tick.C {
		b[all%len(b)]++
		if err := os.WriteFile(file+".tmp", b, 0o644); err != nil {
			t.Error(err)
			return all, refused
		}
		if all++; os.Rename(file+".tmp", file) != nil {
			refused++
		}
	}
	return all, refused
}

// No save of a program fails in a folder that git ignores: neither without a command nor while one runs, whatever looks come.
func TestWindowsSavesWhereGitIgnores(t *testing.T) {
	for _, state := range []string{"", JobRuns} {
		t.Run("state "+state, func(t *testing.T) {
			k := newPCPair(t)
			k.ran(func() { k.pc.writeAt("runs/last.pt", noise(1, 5*mib), time.Now()) })
			k.want(k.pc, "")
			k.job(state, time.Now())
			k.looks()
			ctx, stop := context.WithCancel(t.Context())
			var all, refused, alone, others int
			var programs, looks sync.WaitGroup
			programs.Go(func() { all, refused = saves(t, k.pc.path("runs/last.pt")) })
			programs.Go(func() { alone, others = saves(t, filepath.Join(t.TempDir(), "last.pt")) }) // where Lunafold has no part
			looks.Go(func() {
				for ctx.Err() == nil {
					k.pc.loop.Changed(spaceID, []string{"runs/last.pt"})
					k.pc.loop.Scanned(spaceID)
					k.time.Advance(time.Second)
					time.Sleep(20 * time.Millisecond)
				}
			})
			programs.Wait()
			stop()
			looks.Wait()
			t.Logf("%d of %d saves were refused, and %d of %d in a folder without Lunafold", refused, all, others, alone)
			if refused > 0 && others == 0 {
				t.Error("a training would have died")
			}
		})
	}
}

// The same with the command of Windows, on its own disk.
func TestWindowsACommandMovesAFolder(t *testing.T) {
	movesFolders(t, func(from, to string) error { return exec.Command("cmd.exe", "/d", "/c", "move", from, to).Run() })
}

// The same as Windows does it, with its times.
func TestWindowsAFileWrittenThroughAMap(t *testing.T) {
	times := func(file string) (written, changed int64, err error) { // in 100 nanoseconds
		f, err := os.Open(file)
		if err != nil {
			return 0, 0, err
		}
		defer f.Close()
		var info struct {
			Created, Accessed, Written, Changed int64
			Attributes, _                       uint32
		}
		err = windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileBasicInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
		return info.Written, info.Changed, err
	}
	writesUnseen(t, func(file, text string) (moved bool, err error) {
		written, changed, err := times(file)
		if err != nil {
			return false, err
		}
		f, err := os.OpenFile(file, os.O_RDWR, 0)
		if err != nil {
			return false, err
		}
		m, err := windows.CreateFileMapping(windows.Handle(f.Fd()), nil, windows.PAGE_READWRITE, 0, 0, nil)
		if err != nil {
			return false, errors.Join(err, f.Close())
		}
		view, err := windows.MapViewOfFile(m, windows.FILE_MAP_WRITE, 0, 0, 0)
		if err == nil {
			copy(unsafe.Slice(*(**byte)(unsafe.Pointer(&view)), len(text)), text)
			err = windows.UnmapViewOfFile(view)
		}
		if err = errors.Join(err, windows.CloseHandle(m), f.Close()); err != nil {
			return false, err
		}
		for _, wait := range []time.Duration{0, 10 * time.Second} {
			time.Sleep(wait)
			w, c, err := times(file)
			if err != nil {
				return false, err
			}
			moved = w != written
			t.Logf("STATUS a file written through a map, %v after its program closed it: the time of its last write moved %v, that of its last change %v",
				wait, 100*time.Duration(w-written), 100*time.Duration(c-changed))
		}
		return moved, nil
	})
}
