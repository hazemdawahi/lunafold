//go:build darwin

package sync

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/diskimage"
)

// macDisk is a small disk of its own, mounted at on while it is there.
type macDisk struct {
	t         *testing.T
	image, on string
	there     bool
}

func newMacDisk(t *testing.T) *macDisk {
	t.Helper()
	return newMacDiskOf(t, "APFS")
}

func newMacDiskOf(t *testing.T, fs string) *macDisk {
	t.Helper()
	if testing.Short() {
		t.Skip("mounts disk images")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &macDisk{t: t, image: filepath.Join(dir, "disk.sparseimage")}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(time.Second) { // a busy Mac says "Resource busy" now and then
		if _, err = hdiutil("create", "-ov", "-size", "60m", "-type", "SPARSE", "-fs", fs, "-volname", "LFTEST", d.image); err == nil {
			break
		} else if time.Now().After(end) {
			t.Skipf("no disk images here: %v", err)
		}
	}
	t.Cleanup(d.detach)
	d.attach(filepath.Join(dir, "disk"))
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		try := filepath.Join(d.on, "try")
		if err = errors.Join(os.Mkdir(try, 0o755), os.Remove(try)); err == nil {
			return d
		} else if time.Now().After(end) {
			t.Skipf("this Mac shows a disk of the kind %s and does not let us write to it: %v", fs, err)
		}
	}
}

func hdiutil(args ...string) (out string, err error) {
	b, err := exec.Command("/usr/bin/hdiutil", args...).Output()
	if err != nil {
		var said *exec.ExitError
		_ = errors.As(err, &said)
		err = fmt.Errorf("hdiutil %s: %w", strings.Join(args, " "), err)
		if said != nil {
			err = fmt.Errorf("%w (%s)", err, strings.TrimSpace(string(said.Stderr)))
		}
	}
	return string(b), err
}

func (d *macDisk) attach(on string) {
	d.t.Helper()
	err := os.MkdirAll(on, 0o755)
	if err == nil {
		_, err = hdiutil("attach", "-nobrowse", "-noautoopen", "-owners", "on", "-mountpoint", on, d.image)
	}
	if err != nil {
		d.t.Fatal(err)
	}
	d.on, d.there = on, true
}

func (d *macDisk) detach() {
	if !d.there {
		return
	}
	d.there = false
	if err := diskimage.LetGo(d.on, func() error { _, err := hdiutil("detach", "-force", d.on); return err }); err != nil {
		d.t.Error(err)
	}
}

// number is the one that macOS gave the disk.
func (d *macDisk) number() int32 {
	d.t.Helper()
	var st unix.Stat_t
	if err := unix.Stat(d.on, &st); err != nil {
		d.t.Fatal(err)
	}
	return st.Dev
}

// comeBack takes the disk away and brings it back under another number than was, as a restart of the Mac does.
func (d *macDisk) comeBack(was int32) {
	d.t.Helper()
	for again := true; again; again = d.number() == was {
		d.detach()
		other := filepath.Join(d.t.TempDir(), "other") // takes the first free number, and keeps it
		if err := os.WriteFile(other, make([]byte, 1<<20), 0o600); err != nil {
			d.t.Fatal(err)
		}
		out, err := hdiutil("attach", "-nomount", "-imagekey", "diskimage-class=CRawDiskImage", other)
		if err != nil {
			d.t.Fatal(err)
		}
		d.t.Cleanup(func() { _, _ = hdiutil("detach", "-force", strings.TrimSpace(out)) })
		d.attach(d.on)
	}
	d.t.Logf("the number of the disk was %x and is %x", was, d.number())
}

// The story on a real disk, with Lunafold's records on it as on the Mac's own, or on another one as with an external drive.
func TestSyncAfterARestartOfTheMac(t *testing.T) {
	disk := newMacDisk(t)
	for _, story := range []struct {
		name       string
		own, older bool
	}{
		{"its own disk", true, false},
		{"its own disk, with the update to this version", true, true},
		{"an external drive", false, false},
	} {
		t.Log(story.name)
		c := newCluster(t)
		a := c.device("Alpha", contract.DeviceLaptop)
		a.stop()
		if a.root = filepath.Join(disk.on, story.name, "dev"); story.own {
			a.stateDir = filepath.Join(disk.on, story.name, ".lunafold")
		}
		a.mkdir("")
		a.start()
		restartStory(t, c, a, func() {
			if story.older {
				a.editRecords(before710)
			}
			disk.comeBack(disk.number())
		})
	}
}

// What is at the place of a drive when the drive is not: an ordinary folder, or another drive with the same name. The top
// folders of the two drives have the same inode number, and the same birth, as a copy that keeps the times leaves it. Only the
// id of the volume tells them apart, also when the other drive got the number of the first one.
func TestSyncAnotherDriveAtTheSamePlace(t *testing.T) {
	first, second := newMacDisk(t), newMacDisk(t)
	at := time.Unix(1700000000, 0)
	if err := errors.Join(os.Chtimes(first.on, at, at), os.Chtimes(second.on, at, at)); err != nil {
		t.Fatal(err)
	}
	second.detach()
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.stop()
	a.root = first.on
	a.start()
	t.Log("an ordinary folder")
	anotherFolder(t, c, a, first.detach)
	t.Log("the drive again")
	anotherFolder(t, c, a, func() { first.attach(a.root) })
	for _, swap := range []struct {
		name               string
		out, in            *macDisk
		otherNumber, older bool
	}{
		{"another drive with the same number", first, second, false, false},
		{"another drive with another number", second, first, true, false},
		{"another drive with another number, with the update to this version", first, second, true, true},
	} {
		t.Log(swap.name)
		anotherFolder(t, c, a, func() {
			was := swap.out.number()
			swap.out.detach()
			if swap.in.attach(a.root); swap.otherNumber && swap.in.number() == was {
				swap.in.comeBack(was)
			}
			t.Logf("the number of the disk was %x and is %x", was, swap.in.number())
			a.editRecords(func(id *treeID, recs map[string]*record) {
				fs, err := openRoot(a.root, false)
				if err != nil {
					t.Fatal(err)
				}
				defer fs.Close()
				if now, err := fs.identity(); err != nil || now.Ino != id.Ino || now.Birth != id.Birth || now.Volume == id.Volume {
					t.Errorf("the folder %+v does not look like the recorded one %+v (%v)", now, id, err)
				}
				if swap.older {
					before710(id, recs)
				}
			})
		})
	}
}

// A drive with its own id, the same folder and less in it: an older copy of the whole drive, and the drive itself when it is
// pulled before macOS wrote what Lunafold sent. The image is what it has on it then.
func TestSyncADriveThatWentBack(t *testing.T) {
	for _, number := range []string{"the same number", "another number"} {
		t.Run(number, func(t *testing.T) {
			disk := newMacDisk(t)
			copied := func() (image string) {
				image = filepath.Join(t.TempDir(), "copy.sparseimage")
				if out, err := exec.Command("cp", "-c", disk.image, image).CombinedOutput(); err != nil {
					t.Fatal(err, string(out))
				}
				return image
			}
			comeBack := func(image string) {
				was := disk.number()
				disk.detach()
				if err := os.Rename(image, disk.image); err != nil {
					t.Fatal(err)
				}
				if disk.attach(disk.on); number == "another number" && disk.number() == was {
					disk.comeBack(was)
				}
			}
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			a.stop()
			a.root = filepath.Join(disk.on, "dev")
			a.write("a.txt", "a")
			a.start()
			a.flush()
			a.stop()
			disk.detach()
			older := copied()
			disk.attach(disk.on)
			a.start()
			t.Log("an older copy of it")
			anotherFolder(t, c, a, func() { comeBack(older) })
			a.stop()
			disk.detach()
			disk.attach(disk.on)
			a.start()
			t.Log("pulled")
			written := copied() // while it is mounted, and before the next text: macOS writes that when it likes
			anotherFolder(t, c, a, func() { comeBack(written) })
		})
	}
}

func TestSyncADriveInsideTheFolderIsAway(t *testing.T) {
	disk := newMacDisk(t)
	disk.detach()
	driveInsideStory(t, disk.attach, disk.detach)
}

// exFAT has no rename that never replaces. The text that somebody wrote here is kept beside the one from another computer all the same.
func TestSyncAConflictCopyOnExFAT(t *testing.T) {
	disk := newMacDiskOf(t, "ExFAT")
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	a.stop()
	a.root = filepath.Join(disk.on, "dev")
	a.write("notes.txt", "of last week")
	a.start()
	a.flush()
	b.apply()
	a.stop()
	a.write("notes.txt", "written here")
	b.write("notes.txt", "written there")
	b.flush()
	a.start()
	a.flush()
	a.mustRead("notes.txt", "written there")
	copies := a.conflictCopies("", "notes.txt")
	if len(copies) != 1 {
		t.Fatalf("copies of the text from here: %v", copies)
	}
	a.mustRead(copies[0], "written here")
	c.mustEntry(copies[0])
}
