package diskimage

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The system takes the disk out of its folder and says that it is busy: the image is still attached then, and it goes too.
func TestLetGoOfAnImageThatLeftItsFolder(t *testing.T) {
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
	there := func() bool {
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
