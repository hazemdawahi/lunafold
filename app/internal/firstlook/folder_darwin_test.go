//go:build darwin

package firstlook

import (
	"os/exec"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/diskimage"
)

// What is on another disk, one that is mounted in a project folder, counts only for one who is there or names it.
func TestAnotherDisk(t *testing.T) {
	if testing.Short() {
		t.Skip("mounts a disk image")
	}
	w := newWorld(t, "darwin")
	w.make("RS ~/dev/app", "D ~/dev/disk")
	image, on := w.path("/disk.sparseimage"), w.path("~/dev/disk")
	hdiutil := func(args ...string) error { return exec.Command("/usr/bin/hdiutil", args...).Run() }
	if err := hdiutil("create", "-quiet", "-size", "40m", "-type", "SPARSE", "-fs", "APFS", "-volname", "LFLOOK", image); err != nil {
		t.Skipf("no disk images here: %v", err)
	}
	if err := hdiutil("attach", "-quiet", "-nobrowse", "-noautoopen", "-owners", "on", "-mountpoint", on, image); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := diskimage.LetGo(on, func() error { return hdiutil("detach", "-quiet", "-force", on) }); err != nil {
			t.Error(err)
		}
	})
	w.make("RS ~/dev/disk/x", "RS ~/dev/disk/y")
	for _, c := range []struct{ cwd, folder, want string }{
		{"~", "", "refused ~ home, most_used ~/dev/app 1 ~/dev/app, usual_name ~/dev 1 ~/dev/app, new ~/my-workspace 0 -"},
		{"~/dev/disk/x", "", "around ~/dev 2 ~/dev/app, repository ~/dev/disk/x 1 -, most_used ~/dev/app 1 ~/dev/app, new ~/my-workspace 0 -"},
		{"~", "~/dev/disk", "named ~/dev/disk 2 -"},
	} {
		w.o.Cwd, w.o.Folder = w.path(c.cwd), ""
		if c.folder != "" {
			w.o.Folder = w.path(c.folder)
		}
		if got := w.answer(w.look()); got != c.want {
			t.Errorf("in %s %s: %s, want %s", c.cwd, c.folder, got, c.want)
		}
	}
}
