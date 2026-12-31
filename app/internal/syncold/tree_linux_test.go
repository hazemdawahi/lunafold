//go:build linux

package sync

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// loopDisk is a small disk in a file, mounted at on.
type loopDisk struct {
	t              *testing.T
	fs, image, dev string
	on             string
}

func newLoopDisk(t *testing.T, fs string) *loopDisk {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root: run the test binary in a privileged Linux container with the tools for xfs, ext4 and btrfs")
	}
	if err := errors.Join(exec.Command("mkfs."+fs, "-V").Run(), exec.Command("losetup", "-f").Run()); err != nil {
		t.Skipf("no small disks here: %v", err)
	}
	dir := t.TempDir()
	d := &loopDisk{t: t, fs: fs, image: filepath.Join(dir, "disk.img"), on: filepath.Join(dir, "disk")}
	d.sh(`truncate -s 400M "$0" && mkfs.` + fs + ` -q "$0"`)
	if err := os.Mkdir(d.on, 0o755); err != nil {
		t.Fatal(err)
	}
	d.attach()
	t.Cleanup(d.detach)
	return d
}

// sh runs a line of shell with the image as $0.
func (d *loopDisk) sh(line string) string {
	d.t.Helper()
	out, err := exec.Command("sh", "-c", line, d.image).CombinedOutput()
	if err != nil {
		d.t.Fatalf("%s: %v %s", line, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (d *loopDisk) attach() {
	d.t.Helper()
	d.dev = d.sh(`losetup -f --show "$0"`)
	if err := unix.Mount(d.dev, d.on, d.fs, 0, ""); err != nil {
		d.t.Fatalf("mounting %s: %v", d.dev, err)
	}
}

func (d *loopDisk) detach() {
	if err := unix.Unmount(d.on, 0); err != nil {
		d.t.Errorf("unmounting %s: %v", d.on, err)
	}
	d.sh("losetup -d " + d.dev)
}

// comeBack takes the disk away and brings it back under another number, as when two drives of a server change places at a restart.
func (d *loopDisk) comeBack() {
	d.t.Helper()
	was := d.dev
	for again := true; again; again = d.dev == was {
		d.detach()
		other := d.sh(`f=$(mktemp "$0.XXXXXX") && truncate -s 1M "$f" && losetup -f --show "$f"`) // keeps the first free number
		d.t.Cleanup(func() { d.sh("losetup -d " + other) })
		d.attach()
	}
}

// The story on real disks of a server, whose records are on another one. The file system id of XFS is the number of its disk.
func TestSyncAfterARestartOfTheServer(t *testing.T) {
	for _, fs := range []string{"xfs", "ext4", "btrfs"} {
		t.Run(fs, func(t *testing.T) {
			disk := newLoopDisk(t, fs)
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			a.stop()
			a.root = filepath.Join(disk.on, "dev")
			a.mkdir("")
			a.start()
			restartStory(t, c, a, disk.comeBack)
		})
	}
}

// A disk that is mounted inside the workspace, and a volume of a container, which lies on the workspace's own disk.
func TestSyncADriveInsideTheFolderIsAway(t *testing.T) {
	t.Run("a disk", func(t *testing.T) {
		disk := newLoopDisk(t, "ext4")
		disk.detach()
		driveInsideStory(t, func(on string) {
			disk.on = on
			if err := os.MkdirAll(on, 0o755); err != nil {
				t.Fatal(err)
			}
			disk.attach()
		}, disk.detach)
	})
	for name, onDemand := range map[string]bool{"a volume": false, "a volume that the system mounts when somebody looks": true} {
		t.Run(name, func(t *testing.T) {
			if os.Geteuid() != 0 {
				t.Skip("needs root")
			}
			volume, on := t.TempDir(), ""
			unmount := func() {
				if err := unix.Unmount(on, 0); err != nil {
					t.Error(err)
				}
			}
			driveInsideStory(t, func(at string) {
				if err := os.MkdirAll(at, 0o755); err != nil {
					t.Fatal(err)
				}
				if on == "" {
					if on = at; onDemand {
						autofs(t, on)
					}
					t.Cleanup(unmount)
				}
				if err := unix.Mount(volume, on, "", unix.MS_BIND, ""); err != nil {
					t.Fatal(err)
				}
			}, unmount)
		})
	}
}

// autofs puts the kernel's place holder for a disk on a folder. The test is its daemon, so it looks without waiting for a disk.
func autofs(t *testing.T, on string) {
	t.Helper()
	asks, ask, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	opts := fmt.Sprintf("fd=%d,pgrp=%d,minproto=5,maxproto=5,direct", ask.Fd(), unix.Getpgrp())
	if err := unix.Mount("none", on, "autofs", 0, opts); err != nil {
		t.Skipf("no autofs here: %v", err)
	}
	t.Cleanup(func() {
		if err := errors.Join(unix.Unmount(on, 0), asks.Close(), ask.Close()); err != nil {
			t.Error(err)
		}
	})
}

// A disk that is damaged, or was just pulled, lists a file and says nothing more about it. Nobody deleted that file.
func TestSyncAFileThatTheDiskCannotShow(t *testing.T) {
	disk := newLoopDisk(t, "ext4")
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.stop()
	a.root = filepath.Join(disk.on, "dev")
	a.write("a.txt", "a")
	a.write("sub/b.txt", "b")
	a.start()
	a.flush()
	a.stop()
	disk.detach()
	disk.sh(`debugfs -w -R "clri /dev/sub/b.txt" "$0"`)
	disk.attach()
	sent := len(a.st.requests())
	a.start()
	if _, err := a.s.Flush(testCtx(t), testNS); err == nil {
		t.Error("a scan that could not see a file found nothing wrong")
	}
	if n := countDeletes(a.st.requests()[sent:]); n != 0 {
		t.Errorf("%d deletes sent for a file that the disk still lists", n)
	}
	c.mustEntry("sub/b.txt")
}

// A folder in a container's own layer, with the records in a volume on the same disk, as Docker has both. A kernel before 6.6
// says the disk's file system id for such a folder, a newer one only with uuid=null. The same container is the same folder after
// a restart of the server, and one that was made anew is not.
func TestSyncInAContainersLayer(t *testing.T) {
	disk := newLoopDisk(t, "xfs")
	merged := filepath.Join(t.TempDir(), "merged")
	mount := func(layer string) {
		t.Helper()
		opts := "lowerdir=" + disk.on + "/image"
		for opt, dir := range map[string]string{"upperdir": layer, "workdir": layer + ".work"} {
			opts += "," + opt + "=" + filepath.Join(disk.on, dir)
			if err := os.MkdirAll(filepath.Join(disk.on, dir), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		err := unix.Mount("overlay", merged, "overlay", 0, opts+",uuid=null")
		if errors.Is(err, unix.EINVAL) {
			err = unix.Mount("overlay", merged, "overlay", 0, opts)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	unmount := func() { _ = unix.Unmount(merged, 0) }
	if err := errors.Join(os.Mkdir(merged, 0o755), os.Mkdir(filepath.Join(disk.on, "image"), 0o755)); err != nil {
		t.Fatal(err)
	}
	mount("container")
	t.Cleanup(unmount)
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.stop()
	a.root, a.stateDir = filepath.Join(merged, "work", "dev"), filepath.Join(disk.on, "volume")
	a.mkdir("")
	a.start()
	restartStory(t, c, a, func() {
		unmount()
		disk.comeBack()
		mount("container")
	})
	a.start()
	anotherFolder(t, c, a, func() {
		unmount()
		disk.comeBack()
		mount("made-anew")
		a.mkdir("")
	})
}

// A snapshot in the place of the folder has its inode number and its birth time, and lacks what came since.
func TestSyncASnapshotAtThePlaceOfTheFolder(t *testing.T) {
	disk := newLoopDisk(t, "btrfs")
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.stop()
	disk.sh("btrfs subvolume create " + disk.on + "/home")
	a.root = filepath.Join(disk.on, "home", "dev")
	a.mkdir("")
	disk.sh("btrfs subvolume snapshot " + disk.on + "/home " + disk.on + "/snapshot")
	a.start()
	anotherFolder(t, c, a, func() {
		if err := errors.Join(os.Rename(disk.on+"/home", disk.on+"/broken"), os.Rename(disk.on+"/snapshot", disk.on+"/home")); err != nil {
			t.Fatal(err)
		}
	})
}

// A disk with its own id, the same folder and less in it: an older copy of the whole disk, and the disk itself when it was pulled, or
// lost its power, a moment after Lunafold sent what Linux had only in memory. Lunafold's records are on another disk or on this one.
func TestSyncADiskThatWentBack(t *testing.T) {
	for _, fs := range []string{"xfs", "ext4", "btrfs"} {
		for number, attach := range map[string]func(d *loopDisk){"the same number": (*loopDisk).attach, "another number": func(d *loopDisk) {
			d.attach()
			d.comeBack()
		}} {
			t.Run(fs+", "+number, func(t *testing.T) {
				disk := newLoopDisk(t, fs)
				comeBack := func(image string) {
					disk.detach()
					disk.sh(`mv "$0.` + image + `" "$0"`)
					attach(disk)
				}
				pulled := func() {
					disk.sh(`cp "$0" "$0.pulled"`)
					comeBack("pulled")
				}
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop)
				writeAll := func(more func()) { // unmounting the disk writes all that is in memory
					a.stop()
					more()
					disk.detach()
					disk.attach()
					a.start()
				}
				a.stop()
				a.root = filepath.Join(disk.on, "dev")
				a.write("a.txt", "a")
				a.start()
				a.flush()
				writeAll(func() {})
				t.Log("an older copy of it")
				disk.sh(`cp "$0" "$0.older"`)
				anotherFolder(t, c, a, func() { comeBack("older") })
				t.Log("pulled")
				writeAll(func() {})
				anotherFolder(t, c, a, pulled)
				t.Log("without its power, with the records on it")
				writeAll(func() {
					own := filepath.Join(disk.on, "lunafold")
					if err := os.CopyFS(own, os.DirFS(a.stateDir)); err != nil {
						t.Fatal(err)
					}
					a.stateDir = own
				})
				anotherFolder(t, c, a, pulled)
			})
		}
	}
}
