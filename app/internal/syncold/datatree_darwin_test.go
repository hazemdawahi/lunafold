//go:build darwin

package sync

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/diskimage"
)

// data.md §4.3: macOS gives a disk another number after a restart, or when a drive comes back. It is the same tree all the same,
// and another drive in its place is not. What was on a disk inside the space is not gone while that disk is away.
func TestDataTreeOnADrive(t *testing.T) {
	if testing.Short() {
		t.Skip("mounts disk images")
	}
	d := newDataSpace(t)
	images := t.TempDir()
	hdiutil := func(args ...string) error {
		return exec.Command("/usr/bin/hdiutil", append(args[:1:1], append([]string{"-quiet"}, args[1:]...)...)...).Run()
	}
	attach := func(image, on string) (detach func()) {
		t.Helper()
		if err := os.MkdirAll(on, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := hdiutil("attach", "-nobrowse", "-noautoopen", "-mountpoint", on, filepath.Join(images, image)); err != nil {
			t.Fatalf("attaching %s: %v", image, err)
		}
		mounted := true
		detach = func() {
			if mounted {
				mounted = false
				if err := diskimage.LetGo(on, func() error { return hdiutil("detach", "-force", on) }); err != nil {
					t.Errorf("detaching %s: %v", image, err)
				}
			}
		}
		t.Cleanup(detach)
		return detach
	}
	for _, image := range []string{"a.sparseimage", "b.sparseimage"} {
		if err := hdiutil("create", "-size", "40m", "-type", "SPARSE", "-fs", "APFS", "-volname", "LFTEST", filepath.Join(images, image)); err != nil {
			t.Skipf("no disk images here: %v", err)
		}
	}
	drive := filepath.Join(filepath.Dir(d.root), "drive")
	tree := func() (identity string, number uint64) {
		t.Helper()
		o := d.o
		o.Root = drive
		tree, err := OpenDataTree(o)
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Close()
		id, err := tree.Identity()
		if err != nil {
			t.Fatal(err)
		}
		return id, tree.dev
	}

	away := attach("a.sparseimage", drive)
	was, first := tree()
	away()
	other := attach("b.sparseimage", filepath.Join(filepath.Dir(d.root), "other")) // it takes the number
	back := attach("a.sparseimage", drive)
	now, second := tree()
	if now != was {
		t.Errorf("the drive that came back is another tree: %s, was %s", now, was)
	}
	if t.Logf("its number was %x and is %x", first, second); first == second {
		t.Log("so this run does not show the difference")
	}
	back()
	other()
	inPlace := attach("b.sparseimage", drive)
	if another, _ := tree(); another == was {
		t.Errorf("another drive is the same tree: %s", another)
	}
	inPlace()

	d.file("data/before.bin", 2*mib)
	away = attach("a.sparseimage", d.path("data"))
	d.file("data/train.bin", 2*mib)
	d.file("here.bin", 2*mib)
	in, err := OpenDataTree(d.o)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	stats := map[string]contract.DataStat{}
	if err := in.Walk(context.Background(), func(string) bool { return false }, func(e DataEntry) error { stats[e.Path] = e.Stat; return nil }); err != nil {
		t.Fatal(err)
	}
	if !stats["data/train.bin"].Mounted || stats["here.bin"].Mounted || len(stats) != 2 {
		t.Errorf("the walk found %+v", stats)
	}
	away()
	if gone, err := in.Gone("data/train.bin", stats["data/train.bin"]); gone || err == nil {
		t.Errorf("a file on a disk that is away: gone %v, %v", gone, err)
	}
}
