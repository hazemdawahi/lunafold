package diskimage

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// mount mounts a small disk. there says whether its image is attached.
func mount(t *testing.T) (on string, there func() bool) {
	t.Helper()
	if testing.Short() {
		t.Skip("mounts a disk image")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file, on := filepath.Join(dir, "disk.sparseimage"), filepath.Join(dir, "disk")
	if err := os.Mkdir(on, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Run("create", "-size", "20m", "-type", "SPARSE", "-fs", "APFS", "-volname", "LFTEST", file); err != nil {
		t.Skip("no disk images here:", err)
	}
	if err := Run("attach", "-nobrowse", "-noautoopen", "-mountpoint", on, file); err != nil {
		t.Skip("no disk images here:", err)
	}
	there = func() bool {
		for _, i := range attached(info()) {
			if i.file == file {
				return true
			}
		}
		return false
	}
	if !there() {
		t.Fatalf("hdiutil does not name the image: %s", info())
	}
	return on, there
}

// The system takes the disk out of its folder and says that it is busy: the image is still attached then, and it goes too.
func TestLetGoOfAnImageThatLeftItsFolder(t *testing.T) {
	on, there := mount(t)
	busy := 0
	if err := LetGo(on, func() error {
		if busy++; busy < 3 { // it still holds the disk
			return errors.New("resource busy")
		}
		return errors.Join(exec.Command("/sbin/umount", "-f", on).Run(), errors.New("could not eject it: resource busy"))
	}); err != nil || busy != 3 || there() {
		t.Errorf("%d times asked: %v; the image is still attached: %v", busy, err, there())
	}
}

// A system that never lets go of such an image does not make the test red that is done with the disk. One that is still in its folder does.
func TestLetGoOfAnImageThatTheSystemKeeps(t *testing.T) {
	on, there := mount(t)
	long, real := patience, eject
	t.Cleanup(func() { patience, eject = long, real })
	patience, eject = time.Second, func(string) error { return errors.New("resource busy") }
	busy := errors.New("could not eject it: resource busy")
	if err := LetGo(on, func() error { return busy }); !errors.Is(err, busy) || !there() {
		t.Errorf("with the disk in its folder: %v", err)
	}
	if err := LetGo(on, func() error { return errors.Join(exec.Command("/sbin/umount", "-f", on).Run(), busy) }); err != nil || !there() {
		t.Errorf("with the disk out of its folder: %v", err)
	}
	for _, i := range attached(info()) {
		if strings.HasPrefix(on, filepath.Dir(i.file)) {
			if err := real(i.devices[0]); err != nil {
				t.Log(err)
			}
		}
	}
}
